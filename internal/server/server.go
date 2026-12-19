package server

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Fatpandac/AnyCast/internal/config"
	"github.com/Fatpandac/AnyCast/internal/database"
	"github.com/Fatpandac/AnyCast/internal/downloader"
)

type app struct {
	ctx        context.Context
	db         *sql.DB
	writes     sync.Mutex
	challenges map[string]challenge
	active     sync.Map
	workers    sync.WaitGroup
	tools      downloader.Client
	updates    updateState
	stop       context.CancelFunc
	restart    atomic.Bool
}

func newApp(ctx context.Context, db *sql.DB) *app {
	return &app{ctx: ctx, db: db, challenges: map[string]challenge{}}
}

// Run serves the installation in the current working directory until shutdown.
func Run() error {
	c, err := config.Load()
	if err != nil {
		return err
	}
	// Bind before touching queue state: the previous service may still be running.
	ln, err := net.Listen("tcp", net.JoinHostPort(c.Server.Host, strconv.Itoa(c.Server.Port)))
	if err != nil {
		return err
	}
	defer ln.Close()
	// On macOS flock on database.db itself conflicts with SQLite's own locks.
	lock, err := os.OpenFile(".anycast.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("数据库已由其他实例使用: %w", err)
	}
	db, err := database.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	if err = os.MkdirAll("logs", 0700); err != nil {
		return err
	}
	log.SetOutput(io.MultiWriter(os.Stderr, runtimeLog{}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a := newApp(ctx, db)
	a.stop = stop
	for _, p := range c.Podcasts {
		if err = database.SyncPodcast(db, p); err != nil {
			return err
		}
	}
	if _, err = db.Exec(`UPDATE inbox_item SET status='queued' WHERE status='downloading'`); err != nil {
		return err
	}
	srv := &http.Server{Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	log.Printf("AnyCast Go 启动，监听 %s", ln.Addr())
	a.workers.Go(a.inboxLoop)
	a.workers.Go(a.scheduler)
	a.workers.Go(a.updateLoop)
	select {
	case err = <-done:
		stop()
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	// A restart must not be blocked by long media streams; exec closes them.
	if e := srv.Shutdown(shutdown); e != nil && !a.restart.Load() {
		return e
	}
	a.workers.Wait()
	if a.restart.Load() {
		return ErrRestart
	}
	return err
}
