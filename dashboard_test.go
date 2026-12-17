package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRefreshToolGrants(t *testing.T) {
	var grant atomic.Bool
	upstreamServer := fixture("dynamic")
	// Simulate a permission-filtered tools/list with no change notification.
	upstreamServer.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if list, ok := res.(*mcp.ListToolsResult); ok && err == nil && grant.Load() {
				tool := *list.Tools[0]
				tool.Name = "new_grant"
				list.Tools = []*mcp.Tool{&tool}
			}
			return res, err
		}
	})
	up := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return upstreamServer
	}, nil))
	defer up.Close()
	g := newGateway(slog.Default())
	defer g.close()
	cfg := config{Listen: "127.0.0.1:9090", AdminToken: randomToken(), Token: randomToken()}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	g.reconcile(ctx, map[string]upstream{"dynamic": {Type: "http", URL: up.URL, DisableStandaloneSSE: true}})
	for !g.inventory()[0].Ready {
		select {
		case <-ctx.Done():
			t.Fatal("upstream not ready")
		case <-time.After(10 * time.Millisecond):
		}
	}
	before := g.inventory()[0]
	h := dashboard(ctx, g, "", cfg, newHTTPAccess(cfg.Token))
	refresh := func(key, body string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "POST", "http://"+cfg.Listen+"/api/tools/refresh", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("refresh status %d, want %d", w.Code, want)
		}
		return w.Body.String()
	}
	grant.Store(true)
	const target = `{"server":"dynamic"}`
	refresh(cfg.Token, target, 401)
	refresh(cfg.AdminToken, `{}`, 400)
	refresh(cfg.AdminToken, `{"server":"missing"}`, 200)
	if g.toolInventory()[0].Name != "identify" {
		t.Fatal("unrelated refresh changed tools")
	}
	var result struct {
		Tools  []toolInfo
		Count  int
		Failed []string
	}
	if err := json.Unmarshal([]byte(refresh(cfg.AdminToken, target, 200)), &result); err != nil {
		t.Fatal(err)
	}
	if result.Count != 1 || len(result.Failed) != 0 || len(result.Tools) != 1 || result.Tools[0].Name != "new_grant" {
		t.Fatalf("refresh did not publish changed permissions: %+v", result)
	}
	after := g.inventory()[0]
	if before.ToolsChanged == after.ToolsChanged || before.Tools != after.Tools {
		t.Fatal("same-size replacement not reflected in status")
	}
	grant.Store(false)
	refresh(cfg.AdminToken, `{"server":""}`, 200)
	if g.toolInventory()[0].Name != "identify" {
		t.Fatal("refresh all did not remove revoked grant")
	}
}

func TestDashboardTools(t *testing.T) {
	cfg := config{Listen: "127.0.0.1:9090", AdminToken: randomToken(), Token: randomToken()}
	g := newGateway(slog.Default())
	g.workers["test-server"] = &worker{
		spec:  upstream{Headers: map[string]string{"Authorization": "private-header"}},
		ready: true,
		published: catalog{tools: map[string]*mcp.Tool{
			"search":    {Name: "search", Description: "Find documents", Title: "Search", InputSchema: map[string]string{"example": "private-input"}},
			"read.item": {Name: "read.item", Annotations: &mcp.ToolAnnotations{Title: "Read item"}},
		}},
	}
	g.disabled["paused"] = "stdio"
	h := dashboard(t.Context(), g, "", cfg, newHTTPAccess(cfg.Token))
	get := func(key string, want int) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "http://"+cfg.Listen+"/api/tools", nil)
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("tools: status %d, cache %q", w.Code, w.Header().Get("Cache-Control"))
		}
		return w.Body.String()
	}
	get(cfg.Token, 401)
	body := get(cfg.AdminToken, 200)
	if strings.Contains(body, "private-") {
		t.Fatal("tool list exposed configuration or schemas")
	}
	var tools []toolInfo
	if err := json.Unmarshal([]byte(body), &tools); err != nil || len(tools) != 2 {
		t.Fatalf("invalid catalog: %v", err)
	}
	if tools[0].CallName != publicName("test-server", "read.item") || tools[0].Title != "Read item" ||
		tools[1] != (toolInfo{Server: "test-server", Name: "search", CallName: "test_server__search", Title: "Search", Description: "Find documents"}) {
		t.Fatalf("unexpected catalog: %+v", tools)
	}
	g.workers["test-server"].published = catalog{}
	if strings.TrimSpace(get(cfg.AdminToken, 200)) != "[]" {
		t.Fatal("unpublished tools should disappear")
	}
}

func TestDashboardConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := config{Listen: "127.0.0.1:9090", Token: strings.Repeat("c", 48), AdminToken: strings.Repeat("a", 48), AllowURLToken: true, Servers: map[string]upstream{}}
	if err := saveConfig(path, c); err != nil {
		t.Fatal(err)
	}
	g := newGateway(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(g.close)
	h := dashboard(t.Context(), g, path, c, newHTTPAccess(c.Token))
	check := func(method, uri, origin, key, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:9090"+uri, strings.NewReader(body))
		if strings.HasPrefix(uri, "/mcp/") && method == http.MethodPost {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d (%s)", method, uri, w.Code, want, w.Body.String())
		}
		return w
	}
	check(http.MethodGet, "/", "", "", "", 200)
	check(http.MethodGet, "/app.js", "", "", "", 200)
	check(http.MethodGet, "/api/status", "https://another.example", "", "", 403)
	status := check(http.MethodGet, "/api/status", "", "", "", 200)
	if strings.Contains(status.Body.String(), c.Token) || strings.Contains(status.Body.String(), c.AdminToken) {
		t.Fatal("status exposed a token")
	}
	check(http.MethodPost, "/mcp", "", "", "", 401)
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"path-token-test","version":"1"}}}`
	check(http.MethodPost, "/mcp/not-the-token", "", "", initialize, 401)
	check(http.MethodPost, "/mcp/"+c.AdminToken, "", "", initialize, 401)
	check(http.MethodPost, "/mcp/"+c.Token+"?extra=1", "", "", initialize, 401)
	check(http.MethodPost, "/mcp/%63"+c.Token[1:], "", "", initialize, 401)
	check(http.MethodPost, "/mcp/"+c.Token, "", c.Token, initialize, 401)
	check(http.MethodPost, "/mcp/"+c.Token, "https://another.example", "", initialize, 403)
	if w := check(http.MethodPost, "/mcp/"+c.Token, "", "", initialize, 200); w.Header().Get("Cache-Control") != "no-store, no-transform" || !strings.Contains(w.Body.String(), `"serverInfo"`) {
		t.Fatal("path did not produce an uncacheable MCP initialize response")
	}
	disabled := c
	disabled.AllowURLToken = false
	w := httptest.NewRecorder()
	dashboard(t.Context(), g, path, disabled, newHTTPAccess(c.Token)).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9090/mcp/"+c.Token, nil))
	if w.Code != 404 {
		t.Fatalf("URL access was exposed without opt-in: status %d", w.Code)
	}
	check(http.MethodGet, "/healthz", "", c.AdminToken, "", 401)
	check(http.MethodGet, "/api/token", "", "", "", 401)
	check(http.MethodGet, "/api/token", "", c.Token, "", 401)
	check(http.MethodPost, "/api/token", "", c.Token, "", 401)
	check(http.MethodPost, "/api/token", "https://another.example", c.AdminToken, "", 403)
	readToken := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("credential response must not be cached")
		}
		var data struct{ Token string }
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal("invalid token response")
		}
		return data.Token
	}
	if readToken(check(http.MethodGet, "/api/token", "", c.AdminToken, "", 200)) != c.Token {
		t.Fatal("admin cannot read current credential")
	}
	body := `{"type":"http","disabled":true,"url":"https://example.test/mcp","headers":{"Authorization":"test-upstream-key"}}`
	check(http.MethodPost, "/api/upstreams/example", "", c.Token, body, 401)
	check(http.MethodPost, "/api/upstreams/example", "https://another.example", c.AdminToken, body, 403)
	check(http.MethodPost, "/api/upstreams/example", "http://127.0.0.1:9090", c.AdminToken, body, 204)
	check(http.MethodPost, "/api/upstreams/example", "", c.AdminToken, body, 409)
	check(http.MethodPatch, "/api/upstreams/example", "", c.Token, `{"disabled":false}`, 401)
	check(http.MethodPatch, "/api/upstreams/example", "https://another.example", c.AdminToken, `{"disabled":false}`, 403)
	check(http.MethodPatch, "/api/upstreams/missing", "", c.AdminToken, `{"disabled":false}`, 404)
	for _, invalid := range []string{`{}`, `null`, `{"disabled":null}`, `{"disabled":"false"}`, `{"disabled":false,"url":"https://other.example"}`, `{"disabled":false} {}`} {
		check(http.MethodPatch, "/api/upstreams/example", "", c.AdminToken, invalid, 400)
	}
	check(http.MethodPatch, "/api/upstreams/example", "", c.AdminToken, `{"disabled":true}`, 204)
	status = check(http.MethodGet, "/api/status", "", "", "", 200)
	var inventory struct{ Servers []serverStatus }
	if err := json.Unmarshal(status.Body.Bytes(), &inventory); err != nil || len(inventory.Servers) != 1 ||
		inventory.Servers[0] != (serverStatus{Name: "example", Transport: "http", Disabled: true}) {
		t.Fatal("disabled service missing or misreported")
	}
	if len(g.workers) != 0 {
		t.Fatal("disabled service started a worker")
	}
	if strings.Contains(status.Body.String(), "test-upstream-key") {
		t.Fatal("status exposed upstream credentials")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved config
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Servers["example"].Disabled || saved.Servers["example"].Headers["Authorization"] != "test-upstream-key" {
		t.Fatal("admin addition not persisted")
	}
	check(http.MethodGet, "/healthz", "", c.Token, "", 200)
	next := readToken(check(http.MethodPost, "/api/token", "http://127.0.0.1:9090", c.AdminToken, "", 200))
	if len(next) != 43 || next == c.Token || next == c.AdminToken {
		t.Fatal("rotation did not issue a fresh 256-bit credential")
	}
	check(http.MethodGet, "/healthz", "", c.Token, "", 401)
	check(http.MethodPost, "/mcp/"+c.Token, "", "", initialize, 401)
	check(http.MethodPost, "/mcp/"+next, "", "", initialize, 200)
	check(http.MethodPost, "/mcp", "", c.Token, "", 401)
	check(http.MethodGet, "/healthz", "", next, "", 200)
	check(http.MethodGet, "/api/token", "", next, "", 401)
	check(http.MethodGet, "/api/token/"+next, "", "", "", 404)
	if readToken(check(http.MethodGet, "/api/token", "", c.AdminToken, "", 200)) != next {
		t.Fatal("rotated credential was not persisted")
	}
	candidate := randomToken()
	change := `{"current":"` + next + `","token":"` + candidate + `"}`
	check(http.MethodPut, "/api/token", "", next, change, 401)
	check(http.MethodPut, "/api/token", "https://another.example", c.AdminToken, change, 403)
	check(http.MethodPut, "/api/token", "", c.AdminToken, `{}`, 400)
	check(http.MethodPut, "/api/token", "", c.AdminToken, `{"current":"`+next+`","token":"`+c.AdminToken+`"}`, 400)
	check(http.MethodPut, "/api/token", "", c.AdminToken, `{"current":"stale","token":"`+candidate+`"}`, 409)
	check(http.MethodGet, "/healthz", "", next, "", 200)
	if readToken(check(http.MethodPut, "/api/token", "", c.AdminToken, change, 200)) != candidate {
		t.Fatal("update did not apply the previewed token")
	}
	check(http.MethodGet, "/healthz", "", next, "", 401)
	check(http.MethodGet, "/healthz", "", candidate, "", 200)
	check(http.MethodDelete, "/api/upstreams/example", "", c.AdminToken, "", 204)
	if len(g.inventory()) != 0 {
		t.Fatal("deleted disabled service still present")
	}
	current, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(current.Servers) != 0 {
		t.Fatal("admin deletion not persisted")
	}
}

func TestLocalDashboardRejectsUntrustedClients(t *testing.T) {
	cfg := config{Listen: "127.0.0.1:19090", Token: randomToken(), AdminToken: randomToken()}
	g := newGateway(slog.Default())
	h := dashboard(t.Context(), g, "", cfg, newHTTPAccess(cfg.Token))
	for _, addr := range []string{"192.0.2.1:1234", "127.0.0.1:0"} {
		for _, header := range []string{"", "X-Forwarded-For", "Via", "Forwarded"} {
			req := httptest.NewRequest(http.MethodGet, "http://"+cfg.Listen+"/api/token", nil)
			req.RemoteAddr = addr
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set("X-Gateway-Dashboard", "1")
			if header != "" {
				req.Header.Set(header, "127.0.0.1")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("unverified client %s with %q: got %d", addr, header, w.Code)
			}
		}
	}
}
