package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"syncode/internal/config"
	"syncode/internal/crypto"
	"syncode/internal/db"
	"syncode/internal/gitops"
	"syncode/internal/syncengine"
	"syncode/internal/web"
)

var version = "dev"

func main() {
	if os.Getenv("SYNCODE_ASKPASS") == "1" {
		os.Exit(gitops.Askpass(os.Args))
	}
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Println("syncode " + version)
		return
	}

	handler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
	slog.SetDefault(slog.New(handler))

	if err := run(); err != nil {
		slog.Error("syncode berhenti", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	enc, err := crypto.NewEncrypter(cfg.SecretKey)
	if err != nil {
		return err
	}
	store, err := db.Open(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("membuka database: %w", err)
	}
	defer store.Close()

	if n, err := store.MarkStaleJobsFailed(); err != nil {
		return fmt.Errorf("menandai job lama: %w", err)
	} else if n > 0 {
		slog.Warn("job yang tertinggal saat restart ditandai gagal", "count", n)
	}
	_ = store.DeleteExpiredSessions()

	hasAdmin, err := store.HasAdmin()
	if err != nil {
		return fmt.Errorf("memeriksa admin: %w", err)
	}
	setupState, setupToken, err := web.NewSetupState(!hasAdmin)
	if err != nil {
		return err
	}
	if setupToken != "" {
		slog.Warn("SETUP TOKEN sekali pakai dibuat; buka /setup dan masukkan token ini", "setup_token", setupToken)
	}

	engine := syncengine.New(store, enc, cfg.DataDir)
	manager := syncengine.NewManager(engine)
	defer manager.Close()

	webServer, err := web.NewServer(store, enc, engine, manager, setupState)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go manager.RunScheduler(ctx)

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           webServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       90 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("syncode berjalan", "addr", cfg.Addr, "data_dir", cfg.DataDir, "version", version)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		slog.Info("menghentikan server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
