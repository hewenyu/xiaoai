package webui

import (
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const wantCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; font-src 'self' data:; connect-src 'self' http://localhost:* http://127.0.0.1:*"

var wasmBody = []byte("\x00asm\x01\x00\x00\x00")

func virtualAdmin() fstest.MapFS {
	return fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>virtual</title>")},
		"app.wasm":   {Data: wasmBody},
	}
}

func serve(t *testing.T, h http.Handler, method, target string) (*http.Response, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	res := rec.Result()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("读取 %s %s 的响应体: %v", method, target, err)
	}
	return res, string(body)
}

func TestAdminWithoutTrailingSlashRedirects(t *testing.T) {
	h := HandlerFS(virtualAdmin())

	for target, want := range map[string]string{
		"/admin":       "/admin/",
		"/admin?tab=k": "/admin/?tab=k",
	} {
		res, _ := serve(t, h, http.MethodGet, target)
		if res.StatusCode != http.StatusTemporaryRedirect {
			t.Errorf("GET %s 状态码 = %d，期望 307", target, res.StatusCode)
		}
		if got := res.Header.Get("Location"); got != want {
			t.Errorf("GET %s Location = %q，期望 %q", target, got, want)
		}
	}
}

func TestEmbeddedIndexIsServed(t *testing.T) {
	res, body := serve(t, Handler(), http.MethodGet, "/admin/")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Errorf("Content-Type = %q，期望 text/html", got)
	}
	if got := res.Header.Get("Content-Security-Policy"); got != wantCSP {
		t.Errorf("Content-Security-Policy = %q，期望 %q", got, wantCSP)
	}
	if !strings.Contains(body, "or-arbiter admin console") {
		t.Errorf("响应体缺少 %q：%s", "or-arbiter admin console", body)
	}
}

// 宿主机的 mime.types 可以把 .wasm 映射成别的类型（mime 包在 Unix 上会读取它）。
func overrideHostWasmType(t *testing.T, hostType string) {
	t.Helper()
	original := mime.TypeByExtension(".wasm")
	if err := mime.AddExtensionType(".wasm", hostType); err != nil {
		t.Fatalf("覆盖 .wasm 的 MIME 类型: %v", err)
	}
	t.Cleanup(func() {
		if err := mime.AddExtensionType(".wasm", original); err != nil {
			t.Errorf("还原 .wasm 的 MIME 类型: %v", err)
		}
	})
}

func TestWasmIsServedAsApplicationWasm(t *testing.T) {
	overrideHostWasmType(t, "application/octet-stream")

	res, body := serve(t, HandlerFS(virtualAdmin()), http.MethodGet, "/admin/app.wasm")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); got != "application/wasm" {
		t.Errorf("Content-Type = %q，期望 application/wasm", got)
	}
	if got := res.Header.Get("Content-Security-Policy"); got != wantCSP {
		t.Errorf("Content-Security-Policy = %q，期望 %q", got, wantCSP)
	}
	if body != string(wasmBody) {
		t.Errorf("响应体 = %q，期望 %q", body, wasmBody)
	}
}

func TestHeadReturnsHeadersWithoutBody(t *testing.T) {
	overrideHostWasmType(t, "application/octet-stream")
	h := HandlerFS(virtualAdmin())

	for _, tc := range []struct {
		target      string
		status      int
		location    string
		csp         string
		contentType string
	}{
		{target: "/admin", status: http.StatusTemporaryRedirect, location: "/admin/"},
		{target: "/admin/", status: http.StatusOK, csp: wantCSP, contentType: "text/html"},
		{target: "/admin/app.wasm", status: http.StatusOK, csp: wantCSP, contentType: "application/wasm"},
	} {
		res, body := serve(t, h, http.MethodHead, tc.target)
		if res.StatusCode != tc.status {
			t.Errorf("HEAD %s 状态码 = %d，期望 %d", tc.target, res.StatusCode, tc.status)
		}
		if got := res.Header.Get("Location"); got != tc.location {
			t.Errorf("HEAD %s Location = %q，期望 %q", tc.target, got, tc.location)
		}
		if got := res.Header.Get("Content-Security-Policy"); got != tc.csp {
			t.Errorf("HEAD %s Content-Security-Policy = %q，期望 %q", tc.target, got, tc.csp)
		}
		if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, tc.contentType) {
			t.Errorf("HEAD %s Content-Type = %q，期望 %q", tc.target, got, tc.contentType)
		}
		if body != "" {
			t.Errorf("HEAD %s 响应体 = %q，期望为空", tc.target, body)
		}
	}
}

func TestMissingFileReturns404(t *testing.T) {
	h := HandlerFS(virtualAdmin())

	for _, target := range []string{"/admin/missing.js", "/admin/missing.wasm"} {
		res, _ := serve(t, h, http.MethodGet, target)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s 状态码 = %d，期望 404", target, res.StatusCode)
		}
		if got := res.Header.Get("Content-Type"); got == "application/wasm" {
			t.Errorf("GET %s 的 404 响应带 Content-Type: application/wasm", target)
		}
	}
}

func TestWriteMethodsAreRejected(t *testing.T) {
	h := HandlerFS(virtualAdmin())

	for _, target := range []string{"/admin", "/admin/", "/admin/app.wasm"} {
		res, _ := serve(t, h, http.MethodPost, target)
		if res.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST %s 状态码 = %d，期望 405", target, res.StatusCode)
		}
		if got := res.Header.Get("Allow"); got != "GET, HEAD" {
			t.Errorf("POST %s Allow = %q，期望 %q", target, got, "GET, HEAD")
		}
	}
}
