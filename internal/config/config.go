package config

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"strings"
)

const (
	EnvListenAddr     = "LISTEN_ADDR"
	EnvDBPath         = "DB_PATH"
	EnvInternalAPIKey = "INTERNAL_API_KEY"
	EnvAdminPassword  = "ADMIN_PASSWORD"

	DefaultListenAddr = ":8090"
	DefaultDBPath     = "./arbiter.db"

	bearerScheme = "Bearer "
)

type Config struct {
	ListenAddr     string
	DBPath         string
	InternalAPIKey string
	AdminPassword  string
}

func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		ListenAddr:     valueOr(getenv(EnvListenAddr), DefaultListenAddr),
		DBPath:         valueOr(getenv(EnvDBPath), DefaultDBPath),
		InternalAPIKey: getenv(EnvInternalAPIKey),
		AdminPassword:  getenv(EnvAdminPassword),
	}
	for _, required := range []struct{ name, value string }{
		{EnvInternalAPIKey, cfg.InternalAPIKey},
		{EnvAdminPassword, cfg.AdminPassword},
	} {
		if strings.TrimSpace(required.value) == "" {
			return Config{}, fmt.Errorf("环境变量 %s 必填，不能为空或只含空白", required.name)
		}
	}
	return cfg, nil
}

func valueOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func ConstantTimeEqual(got, want string) bool {
	if got == "" || want == "" {
		return false
	}
	gotSum := sha256.Sum256([]byte(got))
	wantSum := sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(gotSum[:], wantSum[:]) == 1
}

func BearerToken(header string) (string, bool) {
	if len(header) < len(bearerScheme) || !strings.EqualFold(header[:len(bearerScheme)], bearerScheme) {
		return "", false
	}
	token := strings.TrimSpace(header[len(bearerScheme):])
	return token, token != ""
}

func BearerHeader(token string) string { return bearerScheme + token }
