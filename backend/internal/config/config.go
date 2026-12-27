package config

import (
	"os"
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
		FrontendDir: env("IAVI_FRONTEND_DIR", "./dist/frontend"),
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
