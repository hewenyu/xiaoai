package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, h http.Handler, target string) (*http.Response, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	res := rec.Result()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("读取 GET %s 的响应体: %v", target, err)
	}
	return res, string(body)
}

func TestHealthz(t *testing.T) {
	res, body := get(t, newMux(), "/healthz")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q，期望 application/json", got)
	}
	if body != `{"status":"ok"}` {
		t.Errorf("响应体 = %q，期望 %q", body, `{"status":"ok"}`)
	}
}

func TestHealthzRejectsPost(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/healthz", nil))

	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /healthz 状态码 = %d，期望 405", rec.Code)
	}
}

func TestAdminConsoleIsMounted(t *testing.T) {
	mux := newMux()

	res, _ := get(t, mux, "/admin")
	if res.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("GET /admin 状态码 = %d，期望 307", res.StatusCode)
	}
	if got := res.Header.Get("Location"); got != "/admin/" {
		t.Errorf("GET /admin Location = %q，期望 /admin/", got)
	}

	res, body := get(t, mux, "/admin/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/ 状态码 = %d，期望 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Errorf("GET /admin/ Content-Type = %q，期望 text/html", got)
	}
	if !strings.Contains(body, "or-arbiter admin console") {
		t.Errorf("GET /admin/ 响应体缺少 %q：%s", "or-arbiter admin console", body)
	}
}

func TestUnknownPathReturns404(t *testing.T) {
	res, _ := get(t, newMux(), "/")

	if res.StatusCode != http.StatusNotFound {
		t.Errorf("GET / 状态码 = %d，期望 404", res.StatusCode)
	}
}

func TestListenAddr(t *testing.T) {
	t.Setenv(listenAddrEnv, "")
	if got := listenAddr(); got != ":8090" {
		t.Errorf("未设置 %s 时监听地址 = %q，期望 :8090", listenAddrEnv, got)
	}

	t.Setenv(listenAddrEnv, "127.0.0.1:9000")
	if got := listenAddr(); got != "127.0.0.1:9000" {
		t.Errorf("监听地址 = %q，期望 127.0.0.1:9000", got)
	}
}

func TestServeShutsDownWhenContextIsCancelled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln) }()

	res, err := http.Get("http://" + ln.Addr().String() + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz 状态码 = %d，期望 200", res.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve 返回 %v，期望 nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 取消 5 秒后 serve 仍未返回")
	}

	if _, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second); err == nil {
		t.Error("serve 返回后监听端口仍可连接")
	}
}
