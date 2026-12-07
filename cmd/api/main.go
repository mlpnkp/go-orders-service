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

	"github.com/jackc/pgx/v5/pgxpool"

	_ "example.com/order-service/docs"
	"example.com/order-service/internal/config"
	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
)

// @title        Order Service API
// @version      2.0
// @description  Backend service for orders: create orders, read one order or the list, change status and read status history. Data is stored in PostgreSQL. Prices are integers in minor currency units, for example kopecks. Every error uses the JSON body {"error","code"}. An unknown path returns 404 NOT_FOUND, an unsupported method returns 405 METHOD_NOT_ALLOWED with the Allow header.
// @BasePath     /
func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("service stopped with error", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("service stopped")
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := openDatabase(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer func() {
		pool.Close()
		logger.Info("database pool closed")
	}()

	repository := postgres.NewOrderRepository(pool, cfg.DBQueryTimeout)
	orderService := service.NewOrderService(repository, time.Now)
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler.NewRouter(orderService, logger),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return serve(ctx, stop, server, cfg.ShutdownTimeout, logger)
}

func openDatabase(ctx context.Context, cfg config.Config, logger *slog.Logger) (*pgxpool.Pool, error) {
	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	pool, err := postgres.Connect(connectCtx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	logger.Info("connected to database", slog.Int("max_conns", int(cfg.DBMaxConns)))

	applied, err := postgres.Migrate(connectCtx, pool)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	logger.Info("migrations applied", slog.Any("new", applied))
	return pool, nil
}

func serve(ctx context.Context, stop context.CancelFunc, server *http.Server, timeout time.Duration, logger *slog.Logger) error {
	serveErr := make(chan error, 1)
	go func() {
		logger.Info("starting HTTP server", slog.String("address", server.Addr))
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("listen on %q: %w", server.Addr, err)
	case <-ctx.Done():
		stop()
	}

	logger.Info("shutdown signal received, waiting for active requests", slog.String("timeout", timeout.String()))
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	logger.Info("HTTP server stopped")
	return nil
}
