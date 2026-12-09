package config

import (
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestLoadAppliesDefaults(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		EnvInternalAPIKey: "internal-key",
		EnvAdminPassword:  "admin-pass",
	}))
	if err != nil {
		t.Fatalf("Load 返回错误: %v", err)
	}
	want := Config{
		ListenAddr:     ":8090",
		DBPath:         "./arbiter.db",
		InternalAPIKey: "internal-key",
		AdminPassword:  "admin-pass",
	}
	if cfg != want {
		t.Errorf("Load = %+v，期望 %+v", cfg, want)
	}
}

func TestLoadReadsEveryVariable(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		EnvListenAddr:     "127.0.0.1:9000",
		EnvDBPath:         "/var/lib/arbiter/data.db",
		EnvInternalAPIKey: " key with spaces ",
		EnvAdminPassword:  "p@ss",
	}))
	if err != nil {
		t.Fatalf("Load 返回错误: %v", err)
	}
	want := Config{
		ListenAddr:     "127.0.0.1:9000",
		DBPath:         "/var/lib/arbiter/data.db",
		InternalAPIKey: " key with spaces ",
		AdminPassword:  "p@ss",
	}
	if cfg != want {
		t.Errorf("Load = %+v，期望 %+v", cfg, want)
	}
}

func TestLoadRejectsMissingSecrets(t *testing.T) {
	cases := []struct {
		name    string
		values  map[string]string
		wantVar string
	}{
		{"缺 INTERNAL_API_KEY", map[string]string{EnvAdminPassword: "p"}, EnvInternalAPIKey},
		{"INTERNAL_API_KEY 只含空白", map[string]string{EnvInternalAPIKey: " \t\n", EnvAdminPassword: "p"}, EnvInternalAPIKey},
		{"缺 ADMIN_PASSWORD", map[string]string{EnvInternalAPIKey: "k"}, EnvAdminPassword},
		{"ADMIN_PASSWORD 只含空白", map[string]string{EnvInternalAPIKey: "k", EnvAdminPassword: "   "}, EnvAdminPassword},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(env(tc.values))
			if err == nil {
				t.Fatalf("Load 没有返回错误，得到 %+v", cfg)
			}
			if !strings.Contains(err.Error(), tc.wantVar) || !strings.Contains(err.Error(), "必填") {
				t.Errorf("错误 = %q，期望提到 %s 必填", err, tc.wantVar)
			}
			if cfg != (Config{}) {
				t.Errorf("出错时返回了非零配置 %+v", cfg)
			}
		})
	}
}

func TestConstantTimeEqual(t *testing.T) {
	cases := []struct {
		name      string
		got, want string
		equal     bool
	}{
		{"相等", "sk-internal-123", "sk-internal-123", true},
		{"等长不等", "sk-internal-123", "sk-internal-124", false},
		{"不等长，前缀相同", "sk-internal", "sk-internal-123", false},
		{"不等长，更长", "sk-internal-123-extra", "sk-internal-123", false},
		{"两侧都空", "", "", false},
		{"请求侧为空", "", "sk-internal-123", false},
		{"配置侧为空", "sk-internal-123", "", false},
		{"大小写不同", "SK-INTERNAL-123", "sk-internal-123", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ConstantTimeEqual(tc.got, tc.want); got != tc.equal {
				t.Errorf("ConstantTimeEqual(%q, %q) = %v，期望 %v", tc.got, tc.want, got, tc.equal)
			}
		})
	}
}

func TestBearerToken(t *testing.T) {
	cases := []struct {
		header string
		token  string
		ok     bool
	}{
		{"Bearer secret", "secret", true},
		{"bearer secret", "secret", true},
		{"BEARER secret", "secret", true},
		{"Bearer   padded  ", "padded", true},
		{"Bearer a b", "a b", true},
		{"Bearer ", "", false},
		{"Bearer    ", "", false},
		{"Bearer", "", false},
		{"Bearersecret", "", false},
		{"Basic secret", "", false},
		{"secret", "", false},
		{" Bearer secret", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.header, func(t *testing.T) {
			token, ok := BearerToken(tc.header)
			if token != tc.token || ok != tc.ok {
				t.Errorf("BearerToken(%q) = %q, %v，期望 %q, %v", tc.header, token, ok, tc.token, tc.ok)
			}
		})
	}
}

func TestBearerHeaderRoundTrips(t *testing.T) {
	header := BearerHeader("sk-or-123")
	if header != "Bearer sk-or-123" {
		t.Errorf("BearerHeader = %q，期望 %q", header, "Bearer sk-or-123")
	}
	if token, ok := BearerToken(header); !ok || token != "sk-or-123" {
		t.Errorf("BearerToken(BearerHeader(x)) = %q, %v", token, ok)
	}
}
