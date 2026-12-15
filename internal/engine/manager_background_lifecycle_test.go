package engine

import (
	"sync"
	"testing"
	"time"
)

// TestManagerBackgroundIsolation verifies instance-owned status tasks close independently. TestManagerBackgroundIsolation 验证实例自有状态任务独立关闭。
func TestManagerBackgroundIsolation(t *testing.T) {
	first := newTestManagerWithRuntime(t, &managerLifecycleTestPool{}, &managerLifecycleTestLogger{})
	second := newTestManagerWithRuntime(t, &managerLifecycleTestPool{}, &managerLifecycleTestLogger{})
	t.Cleanup(first.CloseManager)
	t.Cleanup(second.CloseManager)

	// Start long-lived tasks without relying on ticker timing. 启动长期任务，避免依赖定时器触发时序。
	first.StartRenewPoolStatusLogger(time.Hour)
	second.StartRenewPoolStatusLogger(time.Hour)
	firstBackground, secondBackground := first.background, second.background
	if firstBackground == nil || secondBackground == nil || firstBackground == secondBackground {
		t.Fatal("managers must own distinct background state")
	}
	first.StartRenewPoolStatusLogger(time.Hour)
	if first.background != firstBackground {
		t.Fatal("repeated startup replaced background state")
	}

	// Closing one instance must preserve the other instance's worker. 关闭一个实例时保留另一实例的任务。
	first.CloseManager()
	select {
	case <-firstBackground.closeCh:
	default:
		t.Fatal("closed manager background was not stopped")
	}
	select {
	case <-secondBackground.closeCh:
		t.Fatal("closing one manager stopped another manager")
	default:
	}
	if first.background != nil || second.background != secondBackground {
		t.Fatal("background ownership changed unexpectedly")
	}

	// Closed managers cannot recreate their background tasks. 已关闭的管理器拒绝重建后台任务。
	first.StartRenewPoolStatusLogger(time.Hour)
	if first.background != nil {
		t.Fatal("closed manager recreated background state")
	}
}

// statusProbePool interrupts the first sample and pauses the next one during shutdown. statusProbePool 让首次采样异常，并在关闭时暂停下一次采样。
type statusProbePool struct {
	managerLifecycleTestPool
	calls   int
	entered chan struct{}
	release chan struct{}
}

func (p *statusProbePool) Stats() (int, int, float64) {
	p.calls++
	switch p.calls {
	case 1:
		panic("stats unavailable")
	case 2:
		close(p.entered)
		<-p.release
	}
	return 1, 2, 0.5
}

// TestManagerStatusShutdownDrainsSample checks early stop signaling and resource ownership during a blocked sample. TestManagerStatusShutdownDrainsSample 检查采样阻塞时及时发出停止信号并保留依赖。
func TestManagerStatusShutdownDrainsSample(t *testing.T) {
	pool := &statusProbePool{entered: make(chan struct{}), release: make(chan struct{})}
	logger := &managerLifecycleTestLogger{}
	m := newTestManagerWithRuntime(t, pool, logger)
	t.Cleanup(m.CloseManager)
	release := sync.OnceFunc(func() { close(pool.release) })
	t.Cleanup(release)
	m.StartRenewPoolStatusLogger(time.Millisecond)
	background := m.background
	select {
	case <-pool.entered:
	case <-time.After(time.Second):
		t.Fatal("status logging did not resume after a Stats panic")
	}

	BeginClose(m)
	BeginClose(m)
	select {
	case <-background.closeCh:
	default:
		t.Fatal("BeginClose did not signal the status worker")
	}
	done := make(chan struct{})
	go func() { m.CloseManager(); close(done) }()
	waitForManagerTest(t, time.Second, func() bool {
		m.asyncMu.Lock()
		defer m.asyncMu.Unlock()
		return m.background == nil
	})
	if pool.stopCount() != 0 || logger.closeCount() != 0 {
		t.Fatal("closed resources during a status sample")
	}
	release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish after the sample returned")
	}
	if pool.calls != 2 || pool.stopCount() != 1 || logger.closeCount() != 1 {
		t.Fatalf("samples=%d pool stops=%d logger closes=%d", pool.calls, pool.stopCount(), logger.closeCount())
	}
}

// statusPanicLogger fails both a sample and the diagnostic for that sample. statusPanicLogger 让状态日志及其异常诊断同时失败。
type statusPanicLogger struct {
	managerLifecycleTestLogger
	first sync.Once
}

func (l *statusPanicLogger) Infof(format string, args ...any) {
	l.first.Do(func() { panic("status unavailable") })
	l.managerLifecycleTestLogger.Infof(format, args...)
}

func (*statusPanicLogger) Errorf(string, ...any) { panic("diagnostic unavailable") }

// TestManagerStatusLoggerResumesAfterPanic checks a faulty logger cannot stop future samples. TestManagerStatusLoggerResumesAfterPanic 检查日志器异常不影响后续采样。
func TestManagerStatusLoggerResumesAfterPanic(t *testing.T) {
	logger := &statusPanicLogger{}
	m := newTestManagerWithRuntime(t, &managerLifecycleTestPool{}, logger)
	t.Cleanup(m.CloseManager)
	m.StartRenewPoolStatusLogger(time.Millisecond)
	waitForManagerTest(t, time.Second, func() bool { return logger.infofCount() > 0 })
}
