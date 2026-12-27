package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	err := run(os.Args[1:])
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "dyn-proxy-go:", err)
		os.Exit(1)
	}
}

// run starts the service and blocks until it fails or is told to shut down.
func run(args []string) error {
	config, err := parseConfig(args)
	if err != nil {
		return err
	}
	if config.HealthCheck {
		return checkHealth(config)
	}

	proxyServer, err := NewProxyServer(config)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serverErr := make(chan error, 1)
	go func() { serverErr <- proxyServer.Start() }()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
	}

	proxyServer.logger.Info("Received shutdown signal, initiating graceful shutdown")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := proxyServer.Stop(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown failed: %w", err)
	}
	proxyServer.logger.Info("Shutdown completed")
	return nil
}

// checkHealth probes the instance on this machine. The container image has no
// shell or curl, so the Docker health check runs the binary itself.
func checkHealth(config *Config) error {
	scheme := "http"
	if config.EnableTLS {
		scheme = "https"
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		// Loopback only: the certificate is not issued for 127.0.0.1.
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
	resp, err := client.Get(fmt.Sprintf("%s://127.0.0.1:%d/health", scheme, config.ListenPort))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned %s", resp.Status)
	}
	return nil
}
