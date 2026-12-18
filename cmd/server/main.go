package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/johanguse/go-backend-boilerplate/internal/config"
	"github.com/johanguse/go-backend-boilerplate/internal/db"
	"github.com/johanguse/go-backend-boilerplate/internal/handlers"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/server"
	"github.com/johanguse/go-backend-boilerplate/internal/services"
)

func main() {
	migrateOnly := flag.Bool("migrate-only", false, "Run database migrations and exit")
	flag.Parse()

	cfg := config.Load()
	setupLogger(cfg.IsProduction())

	ctx := context.Background()
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("database connection failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	if cfg.AutoMigrate || *migrateOnly {
		if err := db.Migrate(ctx, pool); err != nil {
			slog.Error("database migration failed", "err", err)
			os.Exit(1)
		}
		slog.Info("database migrations applied")
		if *migrateOnly {
			return
		}
	}

	storageSvc, err := services.NewStorageService(ctx, cfg.R2EndpointURL, cfg.R2AccessKeyID, cfg.R2SecretAccessKey, cfg.R2BucketName, cfg.R2PublicURL)
	if err != nil {
		slog.Warn("object storage init failed; uploads disabled", "err", err)
	}

	deps := &handlers.Deps{
		Cfg:  cfg,
		Pool: pool,
		Auth: &middleware.AuthMiddleware{
			JWTSecret:  cfg.JWTSecret,
			CookieName: cfg.SessionCookieName,
			LoadUser:   handlers.LoadUserByID(pool),
		},
		Turnstile: middleware.NewTurnstileVerifier(cfg.TurnstileSiteKey, cfg.TurnstileSecretKey),
		Email: services.NewEmailService(services.SMTPConfig{
			Host:     cfg.SMTPHost,
			Port:     cfg.SMTPPort,
			Username: cfg.SMTPUsername,
			Password: cfg.SMTPPassword,
		}, cfg.EmailFrom, cfg.EmailFromName, cfg.FrontendURL),
		Activity: &services.ActivityService{Pool: pool},
		Storage:  storageSvc,
		AI:       services.NewAIService(cfg.AIAPIKey, cfg.AIBaseURL, cfg.AIModel, cfg.AIMaxTokens),
	}

	router := server.New(cfg, deps)
	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("server listening", "port", cfg.Port, "env", cfg.Environment, "docs", "/docs", "mcp", cfg.MCPEnabled)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-stop:
		slog.Info("shutting down gracefully", "signal", sig.String())
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}

func setupLogger(prod bool) {
	if prod {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
		return
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})))
}
