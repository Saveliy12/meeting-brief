package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"meetingapp/internal/api"
	"meetingapp/internal/llm"
	"meetingapp/web"
)

const (
	defaultPort       = 8080
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 75 * time.Second
	idleTimeout       = 60 * time.Second
	// shutdownTimeout покрывает 60-секундный бюджет анализа и запас на ответ.
	shutdownTimeout = 70 * time.Second

	rateLimitRequests = 10
	rateLimitWindow   = time.Minute
)

type config struct {
	port              int
	llmAPIKey         string
	llmProvider       string
	llmBaseURL        string
	llmModel          string
	trustedProxyCIDRs string
}

func main() {
	if err := run(); err != nil {
		slog.Error("server failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	client, err := llm.New(llm.Config{
		Provider: cfg.llmProvider,
		BaseURL:  cfg.llmBaseURL,
		APIKey:   cfg.llmAPIKey,
		Model:    cfg.llmModel,
	})
	if err != nil {
		return err
	}

	trustedProxies, err := api.ParseTrustedProxies(cfg.trustedProxyCIDRs)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return serve(ctx, cfg, llm.NewAnalyzer(client), trustedProxies)
}

func loadConfig() (config, error) {
	cfg := config{port: defaultPort}

	if raw := os.Getenv("PORT"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return config{}, errors.New("PORT must be an integer between 1 and 65535")
		}
		cfg.port = port
	}

	key := strings.TrimSpace(os.Getenv("LLM_API_KEY"))
	if key == "" {
		return config{}, errors.New("LLM_API_KEY is required")
	}
	cfg.llmAPIKey = key
	cfg.llmProvider = strings.TrimSpace(os.Getenv("LLM_PROVIDER"))
	cfg.llmBaseURL = strings.TrimSpace(os.Getenv("LLM_BASE_URL"))
	cfg.llmModel = strings.TrimSpace(os.Getenv("LLM_MODEL"))
	cfg.trustedProxyCIDRs = strings.TrimSpace(os.Getenv("TRUSTED_PROXY_CIDRS"))

	return cfg, nil
}

func serve(ctx context.Context, cfg config, analyzer api.Analyzer, trustedProxies []netip.Prefix) error {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(cfg.port))
	if err != nil {
		return fmt.Errorf("listen on port %d: %w", cfg.port, err)
	}

	srv := &http.Server{
		Handler:           newHandler(analyzer, trustedProxies),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	slog.Info("server started", "addr", ln.Addr().String())

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)

	case <-ctx.Done():
		slog.Info("server stopping")

		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Warn("graceful shutdown timed out, closing active connections")
			_ = srv.Close()
			<-serveErr
			return nil
		}
		if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve: %w", err)
		}

		slog.Info("server stopped")
		return nil
	}
}

func newHandler(analyzer api.Analyzer, trustedProxies []netip.Prefix) http.Handler {
	mux := http.NewServeMux()
	web.Register(mux)
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.Handle("/api/analyze", api.NewHandler(analyzer, rateLimitRequests, rateLimitWindow, trustedProxies))
	return mux
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("{\"status\":\"ok\"}\n"))
}
