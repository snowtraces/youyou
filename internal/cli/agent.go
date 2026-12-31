package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/snowtraces/youyou/internal/app"
	"github.com/snowtraces/youyou/internal/gateway"
)

func loadGatewayToken(dataDir string) (token, source string, err error) {
	if env := strings.TrimSpace(os.Getenv("YOUYOU_AGENT_TOKEN")); env != "" {
		if len(env) < 16 {
			return "", "", errors.New("YOUYOU_AGENT_TOKEN must be at least 16 characters")
		}
		return env, "environment", nil
	}
	tokenPath := filepath.Join(dataDir, "agent.token")
	if raw, readErr := os.ReadFile(tokenPath); readErr == nil {
		token = strings.TrimSpace(string(raw))
		if len(token) >= 16 {
			return token, tokenPath, nil
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token = hex.EncodeToString(raw)
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		return "", "", err
	}
	return token, tokenPath, nil
}

// RunAgent starts the complete Core with the authenticated HTTP + WebSocket
// Gateway and blocks until the context is cancelled or the server fails. It is
// selected with `YOUYOU.exe agent`; no Wails window is created.
func RunAgent(parent context.Context) error {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	dataDir, err := app.DefaultDataDir()
	if err != nil {
		return fmt.Errorf("resolve data directory: %w", err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	token, tokenSource, err := loadGatewayToken(dataDir)
	if err != nil {
		return fmt.Errorf("load gateway token: %w", err)
	}
	core, err := app.New(app.Config{DataDir: dataDir, Logger: logger})
	if err != nil {
		return fmt.Errorf("initialise core: %w", err)
	}
	ctx, stopSignals := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	stopCore := func() error {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return core.Stop(stopCtx)
	}
	if err := core.Start(ctx); err != nil {
		_ = stopCore()
		return fmt.Errorf("start core: %w", err)
	}
	handler, err := gateway.New(core, token, logger)
	if err != nil {
		_ = stopCore()
		return fmt.Errorf("create gateway: %w", err)
	}
	addr := strings.TrimSpace(os.Getenv("YOUYOU_AGENT_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8787"
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		_ = stopCore()
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	logger.Info("YOUYOU agent runtime listening",
		"addr", "http://"+listener.Addr().String(), "data_dir", dataDir,
		"token_source", tokenSource, "gateway_auth", "bearer", "mode", "agent")
	if tokenSource == "environment" {
		logger.Info("gateway token supplied by YOUYOU_AGENT_TOKEN; read it from the configured environment")
	} else if strings.HasSuffix(tokenSource, "agent.token") {
		logger.Info("gateway token file", "path", tokenSource, "note", "use Authorization: Bearer <token>")
	}
	serveErr := server.Serve(listener)
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		_ = stopCore()
		return fmt.Errorf("gateway serve: %w", serveErr)
	}
	if err := stopCore(); err != nil {
		return fmt.Errorf("stop core: %w", err)
	}
	return nil
}
