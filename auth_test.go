package main

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestFirstLaunchCreatesDistinctCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway", "config.json")
	first, err := initializeConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{first.Token, first.AdminToken} {
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(raw) != 32 {
			t.Fatal("invalid generated credential")
		}
	}
	if first.Token == first.AdminToken || first.Listen != "127.0.0.1:19090" || first.AllowURLToken {
		t.Fatal("unsafe first launch defaults")
	}
	second, err := initializeConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if second.Token != first.Token || second.AdminToken != first.AdminToken {
		t.Fatal("an existing configuration was overwritten")
	}
}

func TestRotationCancelsAuthorizedStream(t *testing.T) {
	old, next := randomToken(), randomToken()
	access := newHTTPAccess(old)
	entered, disconnected := make(chan struct{}), make(chan struct{})
	h := access.authorize(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-t.Context().Done():
			return
		}
		close(disconnected)
	}), false)
	r := httptest.NewRequestWithContext(t.Context(), "GET", "http://127.0.0.1:19090/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+old)
	go h.ServeHTTP(httptest.NewRecorder(), r)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("original credential did not reach the stream")
	}
	access.replace(next)
	select {
	case <-disconnected:
	case <-time.After(time.Second):
		t.Fatal("rotating did not terminate the old stream")
	}
}
