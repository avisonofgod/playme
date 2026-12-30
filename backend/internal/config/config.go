package config

import (
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	ListenAddr   string
	RedisAddr    string
	FrontendDir  string
	AllowOrigins []string
	StateDir     string
	DownloadDir  string
}

func Load() Config {
	c := Config{
		ListenAddr:  env("IAVI_LISTEN_ADDR", "127.0.0.1:8080"),
		RedisAddr:   env("IAVI_REDIS_ADDR", "127.0.0.1:6379"),
		FrontendDir: frontendDir(),
		StateDir:    env("STATE_DIRECTORY", "/var/lib/playme"),
		DownloadDir: env("IAVI_DOWNLOAD_DIR", "/var/lib/playme/downloads"),
	}
	raw := env("IAVI_ALLOW_ORIGIN", "http://127.0.0.1:5173,tauri://localhost")
	for _, o := range strings.Split(raw, ",") {
		o = strings.TrimSpace(o)
		if o != "" {
			c.AllowOrigins = append(c.AllowOrigins, o)
		}
	}
	return c
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// frontendDir resuelve el estatico respecto al PROPIO ejecutable
// (dist/bin/playme-daemon -> dist/frontend): un solo origen canonico en
// repo/dist, sin depender del directorio desde el que se lance ni de copias
// manuales. IAVI_FRONTEND_DIR lo sobrescribe (tests, desarrollo). Fallback
// a ./dist/frontend relativo al cwd para `go run` en el repo.
func frontendDir() string {
	if v := os.Getenv("IAVI_FRONTEND_DIR"); v != "" {
		return v
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), "..", "frontend")
		if _, err := os.Stat(filepath.Join(cand, "index.html")); err == nil {
			return cand
		}
	}
	return "./dist/frontend"
}
