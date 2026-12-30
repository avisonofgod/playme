package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"playme/internal/config"
	"playme/internal/httpapi"
	"playme/internal/mpv"
	"playme/internal/redisx"
	"playme/internal/workers"
)

var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		os.Exit(0)
	}

	cfg := config.Load()
	log.Printf("playme-daemon %s listen=%s redis=%s frontend=%s", version, cfg.ListenAddr, cfg.RedisAddr, cfg.FrontendDir)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()

	rdb, err := redisx.New(ctx, cfg.RedisAddr)
	if err != nil {
		log.Fatalf("redis: %v", err)
	}

	player := mpv.New(cfg.StateDir)
	if err := player.Start(ctx); err != nil {
		log.Printf("mpv start: %v", err)
	}

	wm := workers.NewManager(rdb, cfg, player)
	wm.Start(ctx)

	srv := httpapi.NewServer(cfg, rdb, player, wm)
	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("http listening on %s", cfg.ListenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		log.Printf("shutdown signal received")
	case err := <-errCh:
		log.Printf("http error: %v", err)
	}

	// primero se cierran los handlers de larga duracion (SSE /events): sin
	// esto Shutdown esperaba a la conexion del navegador agotando el timeout
	// entero y el daemon parecia ignorar SIGTERM.
	srv.Close()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutCancel()
	if err := httpSrv.Shutdown(shutCtx); err != nil {
		log.Printf("http shutdown: %v — forcing close", err)
		_ = httpSrv.Close()
	}
	wm.Stop()
	player.Shutdown()
	_ = rdb.Close()
	log.Printf("bye")
}
