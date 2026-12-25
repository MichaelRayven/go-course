package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"google.golang.org/grpc"

	"github.com/MichaelRayven/go-course/internal/config"
	"github.com/MichaelRayven/go-course/internal/container"
)

func main() {
	if err := run(); err != nil {
		logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		logger.Error("trip service stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	appCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	c, err := container.New(appCtx, cfg)
	if err != nil {
		return fmt.Errorf("build container: %w", err)
	}

	grpcLis, err := net.Listen("tcp", cfg.GRPC.Addr)
	if err != nil {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancelClose()
		_ = c.Close(closeCtx)
		return fmt.Errorf("listen gRPC %s: %w", cfg.GRPC.Addr, err)
	}

	c.PositionsPool.Start(context.Background())
	c.Scanner.Start(context.Background())
	c.CommandsConsumer.Start(context.Background())

	serverErrors := make(chan error, 2)
	go func() {
		c.Logger.Info("HTTP server is listening", "address", cfg.HTTP.Addr)
		if serveErr := c.Server.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			serverErrors <- fmt.Errorf("serve HTTP: %w", serveErr)
		}
	}()
	go func() {
		c.Logger.Info("gRPC server is listening", "address", cfg.GRPC.Addr)
		if serveErr := c.GRPCServer.Serve(grpcLis); serveErr != nil {
			serverErrors <- fmt.Errorf("serve gRPC: %w", serveErr)
		}
	}()

	var runErr error
	select {
	case err := <-serverErrors:
		runErr = err
		c.Logger.Error("server failed, initiating shutdown", "error", err)
	case <-appCtx.Done():
		c.Logger.Info("initiating graceful shutdown")
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancelShutdown()

	stopServers(shutdownCtx, c.Server, c.GRPCServer, c.Logger)

	if err := c.Close(shutdownCtx); err != nil {
		c.Logger.Error("failed to close resources", "error", err)
		return errors.Join(runErr, fmt.Errorf("close resources: %w", err))
	}

	c.Logger.Info("shutdown complete")
	return runErr
}

func stopServers(ctx context.Context, httpSrv *http.Server, grpcSrv *grpc.Server, logger *slog.Logger) {
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := httpSrv.Shutdown(ctx); err != nil {
			logger.Error("HTTP server graceful shutdown timed out, forcing close", "error", err)
			_ = httpSrv.Close()
		} else {
			logger.Info("HTTP server stopped")
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		done := make(chan struct{})
		go func() {
			grpcSrv.GracefulStop()
			close(done)
		}()

		select {
		case <-done:
			logger.Info("gRPC server stopped")
		case <-ctx.Done():
			logger.Error("gRPC server graceful shutdown timed out, forcing stop")
			grpcSrv.Stop()
		}
	}()

	wg.Wait()
}
