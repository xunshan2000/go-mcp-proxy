package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func fixture(label string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: label, Version: "1"}, &mcp.ServerOptions{SupportedProtocolVersions: []string{"2025-11-25", "2024-11-05"}})
	s.AddTool(&mcp.Tool{Name: "identify", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: label + ":" + string(r.Params.Arguments)}}}, nil
	})
	s.AddPrompt(&mcp.Prompt{Name: "identify"}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: label}}}}, nil
	})
	s.AddResource(&mcp.Resource{Name: "notes", URI: "file:///notes"}, func(_ context.Context, r *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: r.Params.URI, Text: label}}}, nil
	})
	s.AddResourceTemplate(&mcp.ResourceTemplate{Name: "item", URITemplate: "https://data.example/{id}"}, func(_ context.Context, r *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: r.Params.URI, Text: label}}}, nil
	})
	return s
}

func TestStdioFixture(t *testing.T) {
	if os.Getenv("GO_MCP_PROXY_TEST_CHILD") != "1" {
		return
	}
	if err := fixture("stdio").Run(t.Context(), &mcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestGatewayReloadExistingSession(t *testing.T) {
	remote := fixture("http")
	remoteHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return remote }, nil)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			t.Error("HTTP backend must not get a standalone SSE request")
			w.WriteHeader(http.StatusOK)
			return
		}
		remoteHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(up.Close)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	cfg := config{Listen: l.Addr().String(), Token: strings.Repeat("x", 48), AdminToken: randomToken(), Servers: map[string]upstream{
		"alpha": {Type: "http", URL: up.URL, DisableStandaloneSSE: true},
	}}
	file := filepath.Join(t.TempDir(), "gateway.json")
	write := func() {
		data, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	ctx, cancel := context.WithCancel(t.Context())
	g := newGateway(slog.New(slog.NewTextHandler(io.Discard, nil)))
	done := make(chan error, 1)
	go func() { err := serveListener(ctx, g, l, file, cfg); g.close(); done <- err }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	changed := make(chan struct{}, 1)
	session, err := mcp.NewClient(identity, &mcp.ClientOptions{ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
		select {
		case changed <- struct{}{}:
		default:
		}
	}}).Connect(ctx, localUpstream(cfg).transport(ctx), &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	list := func(want ...string) {
		t.Helper()
		deadline, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		for {
			var names []string
			for tool, err := range session.Tools(deadline, nil) {
				if err != nil {
					t.Fatal(err)
				}
				names = append(names, tool.Name)
			}
			if slices.Equal(names, want) {
				return
			}
			select {
			case <-deadline.Done():
				t.Fatalf("tools: got %v, want %v", names, want)
			case <-changed:
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	list("alpha__identify")
	for len(changed) > 0 {
		<-changed
	}
	cfg.Servers["beta"] = upstream{Type: "stdio", Command: os.Args[0], Args: []string{"-test.run=^TestStdioFixture$"}, Env: map[string]string{"GO_MCP_PROXY_TEST_CHILD": "1"}}
	write()
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no tools/list_changed on hot-add")
	}
	list("alpha__identify", "beta__identify")
	for name, want := range map[string]string{"alpha__identify": "http", "beta__identify": "stdio"} {
		r, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]int{"n": 12}})
		if err != nil || r.Content[0].(*mcp.TextContent).Text != want+`:{"n":12}` {
			t.Fatalf("%s: response %v, error %v", name, r, err)
		}
	}
	for _, uri := range []string{"file:///notes", "https://data.example/42"} {
		published := resourcePrefix("beta") + uri
		r, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: published})
		if err != nil || r.Contents[0].URI != published || r.Contents[0].Text != "stdio" {
			t.Fatalf("read %s: response %v, error %v", uri, r, err)
		}
	}
	prompt, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "alpha__identify"})
	if err != nil || prompt.Messages[0].Content.(*mcp.TextContent).Text != "http" {
		t.Fatalf("prompt: response %v, error %v", prompt, err)
	}
	setDisabled := func(disabled bool) {
		t.Helper()
		body, err := json.Marshal(map[string]bool{"disabled": disabled})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPatch, "http://"+cfg.Listen+"/api/upstreams/beta", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("set disabled=%v: %s", disabled, resp.Status)
		}
		current, err := readConfig(file)
		if err != nil || current.Servers["beta"].Disabled != disabled || current.Servers["beta"].Env["GO_MCP_PROXY_TEST_CHILD"] != "1" {
			t.Fatalf("failed to persist beta state or preserve its configuration: %v", err)
		}
	}
	setDisabled(true)
	list("alpha__identify")
	if ready, unavailable := g.status(); !slices.Equal(ready, []string{"alpha"}) || len(unavailable) != 0 {
		t.Fatalf("disabled service affected health: %v %v", ready, unavailable)
	}
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "beta__identify"}); err == nil {
		t.Fatal("disabled tool still callable")
	}
	setDisabled(false)
	list("alpha__identify", "beta__identify")
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "beta__identify"}); err != nil {
		t.Fatalf("re-enabled tool unavailable: %v", err)
	}
	if err := os.WriteFile(file, []byte(`{"listen":`), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-time.After(1100 * time.Millisecond):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	list("alpha__identify", "beta__identify")
	delete(cfg.Servers, "alpha")
	write()
	list("beta__identify")
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "alpha__identify"}); err == nil {
		t.Fatal("removed tool still callable")
	}
}

func TestLoopbackAndAuth(t *testing.T) {
	token := strings.Repeat("t", 48)
	h := newHTTPAccess(token).authorize(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), false)
	for _, tc := range []struct {
		host, origin, auth string
		want               int
	}{
		{"127.0.0.1:9090", "", "", 401},
		{"localhost", "", "Bearer incorrect", 401},
		{"localhost", "", "Bearer " + token + "x", 401},
		{"outside.example", "", "Bearer " + token, 403},
		{"127.0.0.1", "https://outside.example", "Bearer " + token, 403},
		{"[::1]:9090", "", "Bearer " + token, 204},
		{"localhost", "", "bearer " + token, 204},
	} {
		r := httptest.NewRequest("POST", "http://"+tc.host+"/mcp", nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.auth != "" {
			r.Header.Set("Authorization", tc.auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("host=%s origin=%s: got %d, want %d", tc.host, tc.origin, w.Code, tc.want)
		}
	}
	for _, addr := range []string{"0.0.0.0:9090", "[::]:9090", "localhost:9090", "127.0.0.1:0"} {
		data, err := json.Marshal(config{Listen: addr, Token: token, Servers: map[string]upstream{}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = decodeConfig(data); err == nil {
			t.Errorf("accepted invalid listener %s", addr)
		}
	}
}
