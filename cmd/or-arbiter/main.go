package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hewenyu/xiaoai/internal/admin"
	"github.com/hewenyu/xiaoai/internal/config"
	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/proxy"
	"github.com/hewenyu/xiaoai/internal/router"
	"github.com/hewenyu/xiaoai/internal/store"
	"github.com/hewenyu/xiaoai/internal/webui"
)

const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 15 * time.Second
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		log.Fatalf("or-arbiter: %v", err)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	a, err := newApp(ctx, cfg, openrouter.DefaultBaseURL, router.SystemClock())
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return errors.Join(err, a.close())
	}
	log.Printf("or-arbiter %s 监听 %s", version, ln.Addr())
	return errors.Join(serve(ctx, ln, a.handler), a.close())
}

type app struct {
	handler http.Handler
	router  *router.Router
	store   *store.Store
}

func newApp(ctx context.Context, cfg config.Config, openRouterBaseURL string, clock router.Clock) (*app, error) {
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("打开数据库: %w", err)
	}
	rt := router.New(st, openrouter.NewClient(openrouter.WithBaseURL(openRouterBaseURL)), router.WithClock(clock),
		router.WithRefreshErrorHandler(func(err error) { log.Printf("刷新路由表: %v", err) }))
	if err := rt.Start(ctx); err != nil {
		log.Printf("首次刷新路由表: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	proxy.New(rt, cfg.InternalAPIKey, proxy.WithBaseURL(openRouterBaseURL), proxy.WithClock(clock)).Register(mux)
	admin.New(st, rt, cfg.AdminPassword, admin.WithNow(clock.Now)).Register(mux)
	console := webui.Handler()
	mux.Handle("/admin", console)
	mux.Handle("/admin/", console)
	return &app{handler: mux, router: rt, store: st}, nil
}

func (a *app) close() error {
	a.router.Close()
	return a.store.Close()
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func newServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
	}
}

func serve(ctx context.Context, ln net.Listener, handler http.Handler) error {
	srv := newServer(handler)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
