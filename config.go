package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type config struct {
	Listen        string              `json:"listen"`
	Token         string              `json:"token"`
	AdminToken    string              `json:"adminToken,omitempty"`
	AllowURLToken bool                `json:"allowURLToken,omitzero"`
	Servers       map[string]upstream `json:"mcpServers"`
}

type upstream struct {
	Type                 string            `json:"type"`
	Disabled             bool              `json:"disabled,omitzero"`
	Command              string            `json:"command,omitempty"`
	Args                 []string          `json:"args,omitempty"`
	Env                  map[string]string `json:"env,omitempty"`
	Cwd                  string            `json:"cwd,omitempty"`
	URL                  string            `json:"url,omitempty"`
	Headers              map[string]string `json:"headers,omitempty"`
	CallTimeoutMS        int               `json:"callTimeoutMs,omitzero"`
	StartupTimeoutMS     int               `json:"startupTimeoutMs,omitzero"`
	DisableStandaloneSSE bool              `json:"disableStandaloneSSE,omitzero"`
}

var upstreamName = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)
var urlSafeToken = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

func readConfig(path string) (config, error) {
	f, err := os.Open(path)
	if err != nil {
		return config{}, err
	}
	defer f.Close()
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return config{}, err
	}
	if len(raw) > limit {
		return config{}, errors.New("config exceeds 1 MiB")
	}
	return decodeConfig(raw)
}

func randomToken() string {
	var entropy [32]byte
	_, _ = rand.Read(entropy[:])
	return base64.RawURLEncoding.EncodeToString(entropy[:])
}

func initializeConfig(path string) (config, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return config{}, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return readConfig(path)
	}
	if err != nil {
		return config{}, err
	}
	c := config{Listen: "127.0.0.1:19090", Token: randomToken(), AdminToken: randomToken(), Servers: map[string]upstream{}}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := errors.Join(enc.Encode(c), f.Close()); err != nil {
		return config{}, errors.Join(err, os.Remove(path))
	}
	return c, nil
}

func decodeConfig(raw []byte) (config, error) {
	var c config
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, errors.New("invalid config JSON or unknown field")
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return c, errors.New("expected exactly one config object")
	}
	addr, err := netip.ParseAddrPort(c.Listen)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return c, errors.New("listen must be a numeric loopback IP and nonzero port")
	}
	if len(c.Token) < 32 || strings.ContainsAny(c.Token, " \t\r\n") {
		return c, errors.New("token must contain at least 32 characters and no whitespace")
	}
	if c.AllowURLToken && !urlSafeToken.MatchString(c.Token) {
		return c, errors.New("URL token requires 32 to 128 characters from A-Z, a-z, 0-9, hyphen and underscore")
	}
	if c.AdminToken != "" && (len(c.AdminToken) < 32 || c.AdminToken == c.Token || strings.ContainsAny(c.AdminToken, " \t\r\n")) {
		return c, errors.New("adminToken must be separate from the MCP token and contain at least 32 characters")
	}
	if c.Servers == nil {
		return c, errors.New("mcpServers must be an object")
	}
	for name, s := range c.Servers {
		if !upstreamName.MatchString(name) || len(name) > 48 {
			return c, fmt.Errorf("invalid upstream identifier %q", name)
		}
		if err := s.validate(); err != nil {
			return c, fmt.Errorf("upstream %s: %w", name, err)
		}
	}
	return c, nil
}

func (s upstream) validate() error {
	if s.CallTimeoutMS < 0 || s.CallTimeoutMS > 3_600_000 || s.StartupTimeoutMS < 0 || s.StartupTimeoutMS > 300_000 {
		return errors.New("timeout out of range")
	}
	if s.DisableStandaloneSSE && s.Type != "http" {
		return errors.New("disableStandaloneSSE is only valid for Streamable HTTP")
	}
	switch s.Type {
	case "stdio":
		if s.Command == "" || s.URL != "" || len(s.Headers) != 0 {
			return errors.New("stdio requires command and does not accept URL or headers")
		}
	case "http", "sse":
		u, err := url.Parse(s.URL)
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname()))) {
			return errors.New("remote URL must use HTTPS or loopback HTTP, with no userinfo or fragment")
		}
		if s.Command != "" || len(s.Args) != 0 || len(s.Env) != 0 || s.Cwd != "" {
			return errors.New("remote transports do not accept subprocess fields")
		}
	default:
		return errors.New("type must be stdio, http or sse")
	}
	return nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (s upstream) callTimeout() time.Duration {
	if s.CallTimeoutMS == 0 {
		return time.Minute
	}
	return time.Duration(s.CallTimeoutMS) * time.Millisecond
}

func (s upstream) startupTimeout() time.Duration {
	if s.StartupTimeoutMS == 0 {
		return 30 * time.Second
	}
	return time.Duration(s.StartupTimeoutMS) * time.Millisecond
}
