package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], logger); err != nil {
		logger.Error("go-mcp-proxy", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, logger *slog.Logger) (runErr error) {
	if len(args) == 0 {
		return errors.New("usage: go-mcp-proxy serve|stdio|inspect|check-config [-config path]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	defaultConfig := filepath.Join(home, ".go-mcp-proxy", "config.json")
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	path := fs.String("config", defaultConfig, "gateway configuration file")
	logPath := fs.String("log-file", "", "append server logs to this file")
	tray := fs.Bool("tray", false, "show the Windows notification-area icon")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *tray && args[0] != "serve" {
		return errors.New("-tray is only available for serve")
	}
	if *logPath != "" {
		if args[0] != "serve" {
			return errors.New("-log-file is only available for serve")
		}
		f, err := os.OpenFile(*logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		logger = slog.New(slog.NewTextHandler(f, nil))
		defer func() {
			if runErr != nil {
				logger.Error("go-mcp-proxy", "error", runErr)
			}
			_ = f.Close()
		}()
	}
	cfg, err := readConfig(*path)
	if args[0] == "serve" && errors.Is(err, os.ErrNotExist) {
		cfg, err = initializeConfig(*path)
	}
	if err != nil {
		return err
	}
	g := newGateway(logger)
	defer g.close()
	switch args[0] {
	case "check-config":
		fmt.Printf("valid configuration: %d upstreams\n", len(cfg.Servers))
		return nil
	case "serve":
		return serve(ctx, g, *path, cfg, *tray)
	case "stdio":
		return stdio(ctx, g, cfg)
	case "inspect":
		return inspect(ctx, cfg)
	default:
		return errors.New("expected serve, stdio, inspect or check-config")
	}
}

func localUpstream(c config) upstream {
	return upstream{Type: "http", URL: "http://" + c.Listen + "/mcp", Headers: map[string]string{"Authorization": "Bearer " + c.Token}, CallTimeoutMS: 600_000}
}

func mountMCP(mux *http.ServeMux, g *gateway, access *httpAccess, allowURLToken bool) {
	endpoint := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return g.server }, &mcp.StreamableHTTPOptions{JSONResponse: true, SessionTimeout: time.Hour})
	mux.Handle("/mcp", access.authorize(endpoint, false))
	if allowURLToken {
		mux.Handle("/mcp/{token}", access.authorize(endpoint, true))
	}
	mux.Handle("GET /healthz", access.authorize(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ready, unavailable := g.status()
		w.Header().Set("Content-Type", "application/json")
		if len(unavailable) > 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(map[string][]string{"ready": ready, "unavailable": unavailable})
	}), false))
}

func serve(ctx context.Context, g *gateway, path string, cfg config, tray bool) error {
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	if tray {
		defer listener.Close()
		return withTray(ctx, "http://"+cfg.Listen+"/", g.logger, func(ctx context.Context) error {
			return serveListener(ctx, g, listener, path, cfg)
		})
	}
	return serveListener(ctx, g, listener, path, cfg)
}

func serveListener(ctx context.Context, g *gateway, listener net.Listener, path string, cfg config) error {
	defer listener.Close()
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	g.reconcile(life, cfg.Servers)
	access := newHTTPAccess(cfg.Token)
	srv := &http.Server{Handler: dashboard(g, path, cfg, access), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute, BaseContext: func(net.Listener) context.Context { return life }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	g.logger.Info("gateway listening", "address", cfg.Listen)
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	var lastError string
	for {
		select {
		case <-ctx.Done():
			_ = srv.Close()
			return nil
		case err := <-done:
			return err
		case <-ticks.C:
			next, err := readConfig(path)
			if err == nil && (next.Listen != cfg.Listen || next.Token != access.current.Load().value || next.AdminToken != cfg.AdminToken || next.AllowURLToken != cfg.AllowURLToken) {
				err = errors.New("listen or authentication changed outside the dashboard; restart required")
			}
			if err != nil {
				if err.Error() != lastError {
					g.logger.Warn("retaining last valid config", "error", err)
					lastError = err.Error()
				}
				continue
			}
			lastError = ""
			g.reconcile(life, next.Servers)
		}
	}
}

func stdio(ctx context.Context, g *gateway, cfg config) error {
	g.reconcile(ctx, map[string]upstream{"": localUpstream(cfg)})
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	ticks := time.NewTicker(50 * time.Millisecond)
	defer ticks.Stop()
	for {
		if ready, _ := g.status(); len(ready) > 0 {
			return g.server.Run(ctx, &mcp.StdioTransport{})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("gateway not reachable; run go-mcp-proxy serve")
		case <-ticks.C:
		}
	}
}

func inspect(ctx context.Context, cfg config) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := mcp.NewClient(identity, nil)
	session, err := client.Connect(ctx, localUpstream(cfg).transport(ctx), nil)
	if err != nil {
		return err
	}
	defer session.Close()
	counts := make(map[string]int)
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		name, _, _ := strings.Cut(t.Name, "__")
		counts[name]++
	}
	return json.NewEncoder(os.Stdout).Encode(counts)
}
