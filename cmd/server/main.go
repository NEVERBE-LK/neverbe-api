package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"server/internal/config"
	"server/internal/database"
	"server/internal/router"
	"server/internal/storage"
)

func loadEnvFile() {
	if envFile := strings.TrimSpace(os.Getenv("ENV_FILE")); envFile != "" {
		_ = godotenv.Load(envFile)
		return
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") {
		_ = godotenv.Load(".env.production")
		return
	}
	if err := godotenv.Load(".env.testing"); err != nil {
		_ = godotenv.Load(".env")
	}
}

func main() {
	loadEnvFile()
	cfg := config.Load()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	if err := cfg.Validate(); err != nil {
		slog.Error("invalid production configuration; refusing to boot", "env", cfg.Env, "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var db *sql.DB
	if cfg.MySQLDSN != "" {
		var err error
		db, err = database.Connect(ctx, cfg)
		if err != nil {
			slog.Error("failed to connect to MySQL", "error", err)
			os.Exit(1)
		}
		defer db.Close()
		slog.Info("connected to MySQL")

		if err := database.EnsureOrderBlindIndexes(ctx, db, cfg.EncryptionKey); err != nil {
			slog.Error("failed to initialize order blind indexes", "error", err)
			os.Exit(1)
		}
	} else {
		slog.Warn("MYSQL_DSN not set; starting without database connection")
	}

	var r2 *storage.R2Client
	if cfg.HasR2() {
		var err error
		r2, err = storage.NewR2Client(ctx, cfg)
		if err != nil {
			slog.Error("failed to initialize Cloudflare R2 client", "error", err)
			os.Exit(1)
		}
		slog.Info("initialized Cloudflare R2 storage client", "bucket", cfg.R2BucketName, "prefix", cfg.R2KeyPrefix)
	} else {
		slog.Warn("R2 credentials not set; image upload client disabled")
	}

	srv := &http.Server{
		Addr:              cfg.BindAddr + ":" + cfg.Port,
		Handler:           router.New(cfg, db, r2),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		slog.Info("server listening", "addr", srv.Addr, "port", cfg.Port, "env", cfg.Env, "version", config.Version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down server")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown failed", "error", err)
	}
}
