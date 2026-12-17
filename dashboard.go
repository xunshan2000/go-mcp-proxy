package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

//go:embed web
var web embed.FS

func localDashboardRequest(r *http.Request, listen string) bool {
	if r.Host != listen || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		r.Header.Get("X-Gateway-Dashboard") != "1" || r.Header.Get("Authorization") != "" {
		return false
	}
	for name := range r.Header {
		if name == "Forwarded" || name == "Via" || name == "X-Real-Ip" || strings.HasPrefix(name, "X-Forwarded-") {
			return false
		}
	}
	client, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !client.Addr().IsLoopback() {
		return false
	}
	server, err := netip.ParseAddrPort(listen)
	return err == nil && server.Addr().IsLoopback() && localDashboardOwner(client, server)
}

type serverStatus struct {
	Name         string `json:"name"`
	Transport    string `json:"transport"`
	Disabled     bool   `json:"disabled"`
	Ready        bool   `json:"ready"`
	Tools        int    `json:"tools"`
	ToolsChanged int64  `json:"toolsChanged,omitzero"`
}

type toolInfo struct {
	Server      string `json:"server"`
	Name        string `json:"name"`
	CallName    string `json:"callName"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description"`
}

func (g *gateway) toolInventory() []toolInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	tools := []toolInfo{}
	for _, server := range slices.Sorted(maps.Keys(g.workers)) {
		published := g.workers[server].published.tools
		for _, name := range slices.Sorted(maps.Keys(published)) {
			t := published[name]
			title := t.Title
			if title == "" && t.Annotations != nil {
				title = t.Annotations.Title
			}
			tools = append(tools, toolInfo{
				Server: server, Name: name, CallName: publicName(server, name),
				Title: title, Description: t.Description,
			})
		}
	}
	return tools
}

func (g *gateway) inventory() []serverStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	rows := make([]serverStatus, 0, len(g.workers)+len(g.disabled))
	for name, w := range g.workers {
		rows = append(rows, serverStatus{Name: name, Transport: w.spec.Type, Ready: w.ready, Tools: len(w.published.tools), ToolsChanged: w.toolsChanged})
	}
	for name, transport := range g.disabled {
		rows = append(rows, serverStatus{Name: name, Transport: transport, Disabled: true})
	}
	slices.SortFunc(rows, func(a, b serverStatus) int { return strings.Compare(a.Name, b.Name) })
	return rows
}

func dashboard(life context.Context, g *gateway, path string, cfg config, access *httpAccess) http.Handler {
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
	admin := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if cfg.AdminToken == "" {
				http.Error(w, "管理未启用", http.StatusForbidden)
				return
			}
			if !matchesBearer(r, cfg.AdminToken) && !localDashboardRequest(r, cfg.Listen) {
				w.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(w, "管理令牌不正确", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET /api/tools", admin(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(g.toolInventory())
	}))
	mux.HandleFunc("POST /api/tools/refresh", admin(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Server *string `json:"server"`
		}
		if !decodeBody(w, r, &input) || input.Server == nil || (*input.Server != "" && !upstreamName.MatchString(*input.Server)) {
			http.Error(w, "请选择有效的上游服务", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		count, failed := g.refreshCatalogs(ctx, *input.Server)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Tools  []toolInfo `json:"tools"`
			Count  int        `json:"count"`
			Failed []string   `json:"failed"`
		}{g.toolInventory(), count, failed})
	}))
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
		g.configMu.Lock()
		defer g.configMu.Unlock()
		current, ok := readCurrent(w)
		if !ok {
			return
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			if r.Method == http.MethodPut {
				var change struct {
					Current string `json:"current"`
					Token   string `json:"token"`
				}
				if !decodeBody(w, r, &change) || !urlSafeToken.MatchString(change.Token) ||
					change.Token == current.AdminToken || change.Token == current.Token {
					http.Error(w, "新令牌无效，请重新生成", http.StatusBadRequest)
					return
				}
				if change.Current != current.Token {
					http.Error(w, "当前令牌已更改，请重新查看后再更新", http.StatusConflict)
					return
				}
				current.Token = change.Token
			} else {
				current.Token = randomToken()
			}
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
	mux.HandleFunc("PUT /api/token", tokenAction)
	mux.HandleFunc("POST /api/token", tokenAction)
	mutate := admin(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !upstreamName.MatchString(name) || len(name) > 48 {
			http.Error(w, "服务名称格式不正确", http.StatusBadRequest)
			return
		}
		g.configMu.Lock()
		defer g.configMu.Unlock()
		current, ok := readCurrent(w)
		if !ok {
			return
		}
		s, exists := current.Servers[name]
		switch r.Method {
		case http.MethodDelete, http.MethodPatch:
			if !exists {
				http.NotFound(w, r)
				return
			}
			if r.Method == http.MethodDelete {
				delete(current.Servers, name)
				break
			}
			var patch struct {
				Disabled *bool `json:"disabled"`
			}
			if !decodeBody(w, r, &patch) || patch.Disabled == nil {
				http.Error(w, "请指定有效的启停状态", http.StatusBadRequest)
				return
			}
			s.Disabled = *patch.Disabled
			current.Servers[name] = s
		case http.MethodPost:
			if exists {
				http.Error(w, "服务名称已存在", http.StatusConflict)
				return
			}
			if !decodeBody(w, r, &s) {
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
			return
		}
		g.reconcile(life, current.Servers)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/upstreams/{name}", mutate)
	mux.HandleFunc("PATCH /api/upstreams/{name}", mutate)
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

func decodeBody(w http.ResponseWriter, r *http.Request, dest any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	return d.Decode(dest) == nil && errors.Is(d.Decode(new(any)), io.EOF)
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
