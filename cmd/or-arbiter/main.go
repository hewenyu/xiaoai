package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hewenyu/xiaoai/internal/webui"
)

const (
	listenAddrEnv     = "LISTEN_ADDR"
	defaultListenAddr = ":8090"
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
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	ln, err := net.Listen("tcp", listenAddr())
	if err != nil {
		return err
	}
	log.Printf("or-arbiter %s 监听 %s", version, ln.Addr())
	return serve(ctx, ln)
}

func listenAddr() string {
	if addr := os.Getenv(listenAddrEnv); addr != "" {
		return addr
	}
	return defaultListenAddr
}

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	admin := webui.Handler()
	mux.Handle("/admin", admin)
	mux.Handle("/admin/", admin)
	return mux
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           newMux(),
		ReadHeaderTimeout: readHeaderTimeout,
	}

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
