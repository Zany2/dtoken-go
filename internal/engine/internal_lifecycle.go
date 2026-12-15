// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	adapter "github.com/Zany2/dtoken-go/contract"
)

// managerBackground stores lifecycle state for manager background tasks. managerBackground 存储管理器后台任务生命周期状态。
type managerBackground struct {
	closeCh chan struct{}  // closeCh signals shutdown under asyncMu. closeCh 在 asyncMu 保护下发出停止信号。
	wg      sync.WaitGroup // wg waits for an in-progress sample. wg 等待正在进行的采样结束。
}

// managerRuntime holds shutdown ownership and per-instance background work. managerRuntime 持有关闭所有权及实例级后台任务。
type managerRuntime struct {
	asyncMu    sync.Mutex         // asyncMu serializes async task admission and shutdown. asyncMu 串行化异步任务接收与关闭。
	asyncWG    sync.WaitGroup     // asyncWG waits for accepted async tasks. asyncWG 等待已接收的异步任务完成。
	closed     atomic.Bool        // closed reports whether manager shutdown has started. closed 标记 Manager 是否已开始关闭。
	closeOnce  sync.Once          // closeOnce releases manager resources once. closeOnce 确保资源只释放一次。
	ownership  ComponentOwnership // ownership records which runtime components are manager-owned. ownership 记录由 Manager 持有的运行时组件。
	background *managerBackground // background is guarded by asyncMu. background 由 asyncMu 保护。
}

// StartRenewPoolStatusLogger starts renew pool status logging. StartRenewPoolStatusLogger 启动续期池状态日志。
func (m *Manager) StartRenewPoolStatusLogger(interval time.Duration) {
	// Validate immutable preconditions 校验不可变启动条件。
	if m == nil || interval <= 0 {
		return
	}

	// Startup and shutdown share the same admission boundary. 启动和关闭共用同一接收边界。
	m.asyncMu.Lock()
	defer m.asyncMu.Unlock()
	if m.closed.Load() || m.background != nil || m.pool == nil || m.logger == nil {
		return
	}

	background := &managerBackground{closeCh: make(chan struct{})}
	m.background = background
	background.wg.Add(1)
	go func() {
		defer background.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-background.closeCh:
				return
			case <-ticker.C:
				// A tick and the shutdown signal may both be ready. 定时信号和关闭信号可能同时就绪。
				if m.closed.Load() {
					return
				}
				if failure := tryLifecycleStep(m.logPoolStatus); failure != nil {
					logAsyncError(m.logger, "manager.StartRenewPoolStatusLogger: status sample failed, panic=%v", failure)
				}
			}
		}
	}()
}

// logPoolStatus samples the pool while shutdown keeps both dependencies alive. logPoolStatus 采样期间关闭流程会保留池和日志器。
func (m *Manager) logPoolStatus() {
	running, capacity, usage := m.pool.Stats()
	m.logger.Infof(
		"manager.StartRenewPoolStatusLogger: renew pool status, capacity=%d, running=%d, usage=%.2f%%",
		capacity, running, usage*100,
	)
}

// BeginClose rejects new work and signals the status worker without waiting. Registry callers finish cleanup outside their lock. BeginClose 拒绝新任务并通知状态协程退出，不阻塞等待，注册表调用方在锁外完成清理。
func BeginClose(m *Manager) {
	if m == nil {
		return
	}

	// Serialize the shutdown boundary with task admission before any wait begins. 在开始等待前，将关闭边界与任务接收串行化。
	m.asyncMu.Lock()
	if !m.closed.Swap(true) && m.background != nil {
		close(m.background.closeCh)
	}
	m.asyncMu.Unlock()
}

// CloseManager rejects new business calls and async work, waits for accepted tasks and releases owned resources; drain requests first and call outside manager tasks and listeners to avoid self-deadlock. CloseManager 拒绝新业务调用和异步任务，等待已接收任务并释放自有资源；须先排空请求，并在 Manager 任务和监听器之外调用，避免等待自身。
func (m *Manager) CloseManager() {
	if m == nil {
		return
	}
	BeginClose(m)

	m.closeOnce.Do(func() {
		// Never wait under the admission lock: a custom Stats implementation may call GetPool. 自定义 Stats 可能调用 GetPool，等待时不能持有任务接收锁。
		m.asyncMu.Lock()
		background := m.background
		m.background = nil
		m.asyncMu.Unlock()
		if background != nil {
			background.wg.Wait()
		}

		// Wait for this manager's accepted tasks even when the pool is caller-owned. 即使协程池由调用方持有，也等待当前 Manager 已接收的任务。
		m.asyncWG.Wait()

		// Listeners may still use the pool, storage, and logger after event dispatch returns. 事件分发返回后，监听器仍可能使用协程池、存储和日志器。
		if m.eventManager != nil {
			m.eventManager.Wait()
		}

		// Detach before calling external code so GetPool never returns a pool being stopped. 调用外部组件前先解除引用，避免 GetPool 返回正在停止的池。
		m.asyncMu.Lock()
		pool := m.pool
		m.pool = nil
		m.asyncMu.Unlock()

		ReleaseComponents(m.ownership, pool, m.storage, m.logger)
	})
}

// ReleaseComponents releases owned adapters in dependency order for both shutdown and failed assembly. ReleaseComponents 在关闭或装配失败时按依赖顺序释放自有组件。
func ReleaseComponents(ownership ComponentOwnership, pool adapter.Pool, storage adapter.Storage, logger adapter.Log) {
	if pool != nil && ownership.Pool {
		if failure := tryLifecycleStep(pool.Stop); failure != nil {
			logAsyncError(logger, "manager.CloseManager: failed to stop pool, panic=%v", failure)
		}
	}
	if storageCloser, ok := storage.(interface{ Close() error }); ok && ownership.Storage {
		var err error
		if failure := tryLifecycleStep(func() { err = storageCloser.Close() }); failure != nil {
			logAsyncError(logger, "manager.CloseManager: failed to close storage, panic=%v", failure)
		} else if err != nil {
			logAsyncError(logger, "manager.CloseManager: failed to close storage, error=%v", err)
		}
	}
	if logControl, ok := logger.(adapter.LogControl); ok && ownership.Logger {
		if failure := tryLifecycleStep(logControl.Flush); failure != nil {
			logAsyncError(logger, "manager.CloseManager: failed to flush logger, panic=%v", failure)
		}
		// A partially closed logger cannot report its own failure safely. 不再通过可能已关闭的日志器报告其自身的关闭异常。
		tryLifecycleStep(logControl.Close)
	}
}

// tryLifecycleStep isolates one component call so later samples and cleanup steps can proceed. tryLifecycleStep 隔离单次组件调用异常，使后续采样和清理能够继续。
func tryLifecycleStep(step func()) (failure any) {
	defer func() { failure = recover() }()
	step()
	return nil
}

// logAsyncError isolates diagnostic failures during task execution and shutdown. logAsyncError 隔离任务执行和关闭期间的诊断异常。
func logAsyncError(logger adapter.Log, format string, args ...any) {
	if logger == nil {
		return
	}
	defer func() { _ = recover() }()
	logger.Errorf(format, args...)
}

// submitAsync tracks accepted work and optionally runs a synchronous fallback after pool rejection. submitAsync 跟踪已接收任务，并可在池拒绝后同步执行回退任务。
func (m *Manager) submitAsync(name string, task func(), fallback ...func()) bool {
	// Register the task unless manager shutdown has started. Manager 开始关闭后不再接收新任务。
	m.asyncMu.Lock()
	if m.closed.Load() {
		m.asyncMu.Unlock()
		return false
	}
	m.asyncWG.Add(1)
	pool := m.pool
	m.asyncMu.Unlock()

	// Track task completion independently from pool ownership. 独立于协程池所有权跟踪任务完成状态。
	run := func(work func()) {
		defer m.asyncWG.Done()

		// Contain component panics in both pool execution and synchronous fallback. 协程池与同步回退均隔离组件 panic。
		defer func() {
			if recovered := recover(); recovered != nil {
				logAsyncError(m.logger, "manager.submitAsync: task panic recovered, task=%s, panic=%v", name, recovered)
			}
		}()
		work()
	}

	if pool != nil {
		// A pool may panic after queuing work. Only the worker or the fallback can own the completion count. 池可能入队后才发生异常，工作线程和回退路径只能由一方结算任务。
		var claimed atomic.Bool
		err := func() (err error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					err = fmt.Errorf("pool submission panic: %v", recovered)
				}
			}()
			return pool.Submit(func() {
				if !claimed.Swap(true) {
					run(task)
				}
			})
		}()
		if err == nil || claimed.Swap(true) {
			return true
		}
		logAsyncError(m.logger, "manager.submitAsync: failed to submit async task, task=%s, error=%v", name, err)
	}
	// Bound overload by using the caller or declining optional work, never creating a goroutine. 过载时使用调用方执行或拒绝可选任务，不另建 goroutine。
	if len(fallback) > 0 && fallback[0] != nil {
		run(fallback[0])
		return true
	}
	m.asyncWG.Done()
	return false
}
