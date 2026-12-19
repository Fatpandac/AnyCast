package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type app struct {
	ctx        context.Context
	db         *sql.DB
	writes     sync.Mutex
	challenges map[string]challenge
	active     sync.Map
	workers    sync.WaitGroup
	tools      toolState
}

func newApp(ctx context.Context, db *sql.DB) *app {
	return &app{ctx: ctx, db: db, challenges: map[string]challenge{}}
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("请在 config.yaml 所在目录直接运行 anycast")
	}
	c, err := loadConfig()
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
	db, err := openDB()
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
	for _, p := range c.Podcasts {
		if err = syncPodcast(db, p); err != nil {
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
	select {
	case err = <-done:
		stop()
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if e := srv.Shutdown(shutdown); e != nil {
		return e
	}
	a.workers.Wait()
	return err
}
