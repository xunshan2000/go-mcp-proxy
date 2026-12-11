package main

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

//go:embed web
var web embed.FS

type serverStatus struct {
	Name      string `json:"name"`
	Transport string `json:"transport"`
	Ready     bool   `json:"ready"`
	Tools     int    `json:"tools"`
}

func (g *gateway) inventory() []serverStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	rows := make([]serverStatus, 0, len(g.workers))
	for name, w := range g.workers {
		rows = append(rows, serverStatus{name, w.spec.Type, w.ready, len(w.published.tools)})
	}
	slices.SortFunc(rows, func(a, b serverStatus) int { return strings.Compare(a.Name, b.Name) })
	return rows
}

func dashboard(g *gateway, path string, cfg config, access *httpAccess) http.Handler {
	assets, _ := fs.Sub(web, "web")
	static := http.FileServerFS(assets)
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", static)
	mux.Handle("GET /app.css", static)
	mux.Handle("GET /app.js", static)
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Endpoint string         `json:"endpoint"`
			Version  string         `json:"version"`
			Servers  []serverStatus `json:"servers"`
			Editable bool           `json:"editable"`
		}{"http://" + cfg.Listen + "/mcp", gatewayVersion, g.inventory(), cfg.AdminToken != ""})
	})
	var mu sync.Mutex
	admin := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if cfg.AdminToken == "" {
				http.Error(w, "管理未启用", http.StatusForbidden)
				return
			}
			if !matchesBearer(r, cfg.AdminToken) {
				w.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(w, "管理令牌不正确", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	readCurrent := func(w http.ResponseWriter) (config, bool) {
		current, err := readConfig(path)
		if err != nil || current.Listen != cfg.Listen || current.Token != access.current.Load().value || current.AdminToken != cfg.AdminToken {
			http.Error(w, "当前配置不可编辑：请检查配置文件，或重启网关", http.StatusConflict)
			return config{}, false
		}
		return current, true
	}
	save := func(w http.ResponseWriter, current config) bool {
		if err := saveConfig(path, current); err != nil {
			g.logger.Error("writing gateway config", "error", err)
			http.Error(w, "保存配置失败", http.StatusInternalServerError)
			return false
		}
		return true
	}
	tokenAction := admin(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		current, ok := readCurrent(w)
		if !ok {
			return
		}
		if r.Method == http.MethodPost {
			current.Token = randomToken()
			if !save(w, current) {
				return
			}
			access.replace(current.Token)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Token string `json:"token"`
		}{current.Token})
	})
	mux.HandleFunc("GET /api/token", tokenAction)
	mux.HandleFunc("POST /api/token", tokenAction)
	mutate := admin(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !upstreamName.MatchString(name) || len(name) > 48 {
			http.Error(w, "服务名称格式不正确", http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		current, ok := readCurrent(w)
		if !ok {
			return
		}
		if r.Method == http.MethodDelete {
			if _, ok := current.Servers[name]; !ok {
				http.NotFound(w, r)
				return
			}
			delete(current.Servers, name)
		} else {
			if _, ok := current.Servers[name]; ok {
				http.Error(w, "服务名称已存在", http.StatusConflict)
				return
			}
			var s upstream
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			d.DisallowUnknownFields()
			if err := d.Decode(&s); err != nil || !errors.Is(d.Decode(new(any)), io.EOF) {
				http.Error(w, "服务配置不是有效的 JSON", http.StatusBadRequest)
				return
			}
			if err := s.validate(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			current.Servers[name] = s
		}
		if !save(w, current) {
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/upstreams/{name}", mutate)
	mux.HandleFunc("DELETE /api/upstreams/{name}", mutate)
	mountMCP(mux, g, access, cfg.AllowURLToken)
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if !loopbackHost(host) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		protected.ServeHTTP(w, r)
	})
}

func saveConfig(path string, c config) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".proxy-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	e := json.NewEncoder(f)
	e.SetIndent("", "  ")
	if err := errors.Join(e.Encode(c), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
