package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Zany2/dtoken-go/contract"
	"github.com/Zany2/dtoken-go/sso"
	redisstore "github.com/Zany2/dtoken-go/storage/redis"
	"github.com/gin-gonic/gin"
)

func main() {
	role := flag.String("role", "", "center or client")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *role); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

// run owns shared storage until HTTP requests drain and component cleanup completes. run 持有共享存储，直到 HTTP 请求结束且组件清理完成。
func run(ctx context.Context, role string) error {
	cfg, err := loadConfig(role, os.Getenv)
	if err != nil {
		return err
	}
	var storage contract.Storage = sso.NewMemoryStorage()
	if cfg.redisURL != "" {
		adapter, err := redisstore.NewStorage(cfg.redisURL)
		if err != nil {
			return errors.New("SSO Redis initialization failed; check address, credentials and connectivity")
		}
		defer adapter.Close()
		storage = adapter
	}
	app, err := newApplication(cfg, storage, nil)
	if err != nil {
		return err
	}
	defer app.close()
	server := &http.Server{Addr: cfg.listen, Handler: app.handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	log.Printf("SSO %s listening on %s; public origin %s", cfg.role, cfg.listen, cfg.publicURL)
	return serve(ctx, server, &app.drain)
}

// requestDrain tracks Gin handlers until storage can be released. requestDrain 跟踪 Gin 处理器，确保退出后再释放存储。
type requestDrain struct {
	mu       sync.Mutex
	stopping bool
	active   sync.WaitGroup
}

// track excludes new requests once shutdown starts. track 停机开始后拒绝新请求。
func (d *requestDrain) track(c *gin.Context) {
	d.mu.Lock()
	if d.stopping {
		d.mu.Unlock()
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	d.active.Add(1)
	d.mu.Unlock()
	defer d.active.Done()
	c.Next()
}

// serve retains transport timeouts and waits for Gin handlers after connections close. serve 保留传输超时并在关闭连接后等待 Gin 处理器退出。
func serve(ctx context.Context, server *http.Server, drain *requestDrain) error {
	stopAdmission := func() { drain.mu.Lock(); drain.stopping = true; drain.mu.Unlock() }
	defer func() {
		stopAdmission()
		_ = server.Close()
		drain.active.Wait()
	}()

	result := make(chan error, 1)
	go func() { result <- server.ListenAndServe() }()
	select {
	case err := <-result:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		stopAdmission()
		deadline, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			_ = server.Close()
			<-result
			return errors.New("HTTP graceful shutdown timed out")
		}
		err := <-result
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
