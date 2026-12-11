package main

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
)

type tokenGeneration struct {
	value  string
	ctx    context.Context
	cancel context.CancelFunc
}

type httpAccess struct {
	current atomic.Pointer[tokenGeneration]
}

func newHTTPAccess(value string) *httpAccess {
	a := new(httpAccess)
	a.replace(value)
	return a
}

func (a *httpAccess) replace(value string) {
	ctx, cancel := context.WithCancel(context.Background())
	if previous := a.current.Swap(&tokenGeneration{value, ctx, cancel}); previous != nil {
		previous.cancel()
	}
}

func matchesBearer(r *http.Request, token string) bool {
	scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	return token != "" && ok && strings.EqualFold(scheme, "Bearer") && subtle.ConstantTimeCompare([]byte(value), []byte(token)) == 1
}

func (a *httpAccess) authorize(next http.Handler, byPath bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if !loopbackHost(host) || r.Header.Get("Origin") != "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		generation := a.current.Load()
		valid := matchesBearer(r, generation.value)
		if byPath {
			value := r.PathValue("token")
			w.Header().Set("Cache-Control", "no-store")
			valid = r.URL.RawPath == "" && r.URL.RawQuery == "" && !r.URL.ForceQuery &&
				r.URL.Path == "/mcp/"+value && len(r.Header.Values("Authorization")) == 0 &&
				generation.value != "" && subtle.ConstantTimeCompare([]byte(value), []byte(generation.value)) == 1
		}
		if !valid || generation.ctx.Err() != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		stop := context.AfterFunc(generation.ctx, cancel)
		defer cancel()
		defer stop()
		if byPath {
			// The MCP SDK and its diagnostics should never see the path credential.
			clean := r.Clone(ctx)
			clean.URL.Path = "/mcp"
			clean.RequestURI = "/mcp"
			clean.SetPathValue("token", "")
			next.ServeHTTP(&credentialResponse{ResponseWriter: w}, clean)
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type credentialResponse struct {
	http.ResponseWriter
	committed bool
}

func (w *credentialResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *credentialResponse) prepare() {
	if !w.committed {
		w.Header().Set("Cache-Control", "no-store, no-transform")
		w.committed = true
	}
}

func (w *credentialResponse) WriteHeader(code int) {
	w.prepare()
	w.ResponseWriter.WriteHeader(code)
}

func (w *credentialResponse) Write(p []byte) (int, error) {
	w.prepare()
	return w.ResponseWriter.Write(p)
}

func (w *credentialResponse) FlushError() error {
	w.prepare()
	return http.NewResponseController(w.ResponseWriter).Flush()
}
