package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDashboardConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := config{Listen: "127.0.0.1:9090", Token: strings.Repeat("c", 48), AdminToken: strings.Repeat("a", 48), AllowURLToken: true, Servers: map[string]upstream{}}
	if err := saveConfig(path, c); err != nil {
		t.Fatal(err)
	}
	g := newGateway(slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := dashboard(g, path, c, newHTTPAccess(c.Token))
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
	dashboard(g, path, disabled, newHTTPAccess(c.Token)).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9090/mcp/"+c.Token, nil))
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
	body := `{"type":"http","url":"https://example.test/mcp","headers":{"Authorization":"test-upstream-key"}}`
	check(http.MethodPost, "/api/upstreams/example", "", c.Token, body, 401)
	check(http.MethodPost, "/api/upstreams/example", "https://another.example", c.AdminToken, body, 403)
	check(http.MethodPost, "/api/upstreams/example", "http://127.0.0.1:9090", c.AdminToken, body, 204)
	check(http.MethodPost, "/api/upstreams/example", "", c.AdminToken, body, 409)
	status = check(http.MethodGet, "/api/status", "", "", "", 200)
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
	if saved.Servers["example"].Headers["Authorization"] != "test-upstream-key" {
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
	check(http.MethodDelete, "/api/upstreams/example", "", c.AdminToken, "", 204)
	current, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(current.Servers) != 0 {
		t.Fatal("admin deletion not persisted")
	}
}
