package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"edge-runtime-demo/internal/config"
	"edge-runtime-demo/internal/router"
	"edge-runtime-demo/internal/runtime"
	"edge-runtime-demo/internal/server"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("runtime failed: %v", err)
	}
}

func run() error {
	configPath := flag.String("config", "./edge.yaml", "path to runtime config")
	flag.Parse()

	absConfigPath, err := filepath.Abs(*configPath)
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}

	cfg, err := config.Load(absConfigPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	rootDir := filepath.Dir(absConfigPath)
	bridgePath := filepath.Join(rootDir, "runtime", "bridge.ts")
	if _, err := os.Stat(bridgePath); err != nil {
		return fmt.Errorf("bridge script not found at %s: %w", bridgePath, err)
	}

	logger := log.New(os.Stdout, "", log.LstdFlags)

	runtimeManager, err := runtime.NewPoolManager(cfg, bridgePath, rootDir, logger)
	if err != nil {
		return fmt.Errorf("initialize runtime pool: %w", err)
	}
	defer runtimeManager.Close()

	router := router.New(cfg.Workers)
	handler := server.NewHandler(router, runtimeManager, logger)

	serverAddr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	httpServer := &http.Server{
		Addr:              serverAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errChan := make(chan error, 1)
	go func() {
		logger.Printf("component=runtime message=%q addr=%s", "edge runtime started", serverAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errChan <- err
		}
	}()

	signalChan := make(chan os.Signal, 1)
	signal.Notify(signalChan, os.Interrupt, syscall.SIGTERM)

	select {
	case sig := <-signalChan:
		logger.Printf("component=runtime message=%q signal=%s", "shutdown signal received", sig.String())
	case err := <-errChan:
		return fmt.Errorf("http server failed: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(ctx); err != nil {
		return fmt.Errorf("shutdown http server: %w", err)
	}

	return nil
}
