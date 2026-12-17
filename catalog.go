package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosida95/uritemplate/v3"
)

type catalog struct {
	tools     map[string]*mcp.Tool
	prompts   map[string]*mcp.Prompt
	resources map[string]*mcp.Resource
	templates map[string]*mcp.ResourceTemplate
}

func discover(ctx context.Context, cs *mcp.ClientSession) (c catalog, err error) {
	caps := cs.InitializeResult().Capabilities
	if caps == nil {
		return c, nil
	}
	if caps.Tools != nil {
		c.tools, err = catalogMap(cs.Tools(ctx, nil), func(t *mcp.Tool) string {
			data, e := json.Marshal(t.InputSchema)
			var schema struct{ Type string }
			if e != nil || json.Unmarshal(data, &schema) != nil || schema.Type != "object" {
				return ""
			}
			return t.Name
		})
		if err != nil {
			return c, err
		}
	}
	if caps.Prompts != nil {
		c.prompts, err = catalogMap(cs.Prompts(ctx, nil), func(p *mcp.Prompt) string { return p.Name })
		if err != nil {
			return c, err
		}
	}
	if caps.Resources != nil {
		c.resources, err = catalogMap(cs.Resources(ctx, nil), func(r *mcp.Resource) string {
			if u, e := url.Parse(r.URI); e == nil && u.IsAbs() {
				return r.URI
			}
			return ""
		})
		if err != nil {
			return c, err
		}
		c.templates, err = catalogMap(cs.ResourceTemplates(ctx, nil), func(r *mcp.ResourceTemplate) string {
			if _, e := uritemplate.New(r.URITemplate); e == nil {
				return r.URITemplate
			}
			return ""
		})
	}
	return c, err
}

func catalogMap[T any](seq iter.Seq2[*T, error], key func(*T) string) (map[string]*T, error) {
	out := make(map[string]*T)
	for item, err := range seq {
		if err != nil {
			var rpc *jsonrpc.Error
			if errors.As(err, &rpc) && rpc.Code == -32601 {
				return out, nil
			}
			return nil, err
		}
		if item != nil {
			if k := key(item); k != "" {
				out[k] = item
			}
		}
	}
	return out, nil
}

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9_]`)

func publicName(id, name string) string {
	if id == "" {
		return name
	}
	const max = 44
	raw := strings.ReplaceAll(id, "-", "_") + "__" + name
	if len(raw) <= max && !unsafeName.MatchString(raw) {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	prefix := unsafeName.ReplaceAllString(raw, "_")
	return prefix[:min(len(prefix), max-17)] + "_" + hex.EncodeToString(sum[:8])
}

func resourcePrefix(id string) string {
	if id == "" {
		return ""
	}
	return "mcp-gateway://" + id + "/"
}

// The gateway lock serializes catalog changes and prevents retired workers from publishing.
func (g *gateway) publish(w *worker, cs *mcp.ClientSession, next catalog) {
	w.ready = cs != nil
	prior := w.published
	w.published = next
	update(prior.tools, next.tools, func(t *mcp.Tool, key string) {
		w.toolsChanged = time.Now().UnixMicro()
		tool := *t
		tool.Name = publicName(w.id, key)
		g.server.AddTool(&tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			ctx, cancel := context.WithTimeout(ctx, w.spec.callTimeout())
			defer cancel()
			p := req.Params
			args := &mcp.CallToolParams{Name: key, InputResponses: p.InputResponses, RequestState: p.RequestState}
			if len(p.Arguments) > 0 {
				args.Arguments = p.Arguments
			}
			result, err := cs.CallTool(ctx, args)
			if err != nil {
				return nil, relayError(ctx, err)
			}
			for _, item := range result.Content {
				prefixContent(w.id, item)
			}
			return result, nil
		})
	}, func(names ...string) {
		w.toolsChanged = time.Now().UnixMicro()
		g.server.RemoveTools(renameAll(names, func(s string) string { return publicName(w.id, s) })...)
	})
	update(prior.prompts, next.prompts, func(p *mcp.Prompt, key string) {
		prompt := *p
		prompt.Name = publicName(w.id, key)
		g.server.AddPrompt(&prompt, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			ctx, cancel := context.WithTimeout(ctx, w.spec.callTimeout())
			defer cancel()
			params := *req.Params
			params.Name = key
			params.Meta = nil
			result, err := cs.GetPrompt(ctx, &params)
			if err != nil {
				return nil, relayError(ctx, err)
			}
			for _, message := range result.Messages {
				prefixContent(w.id, message.Content)
			}
			return result, nil
		})
	}, func(names ...string) {
		g.server.RemovePrompts(renameAll(names, func(s string) string { return publicName(w.id, s) })...)
	})
	prefix := resourcePrefix(w.id)
	read := func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		ctx, cancel := context.WithTimeout(ctx, w.spec.callTimeout())
		defer cancel()
		params := *req.Params
		params.URI = strings.TrimPrefix(params.URI, prefix)
		params.Meta = nil
		result, err := cs.ReadResource(ctx, &params)
		if err != nil {
			return nil, relayError(ctx, err)
		}
		for _, c := range result.Contents {
			c.URI = prefix + c.URI
		}
		return result, nil
	}
	update(prior.resources, next.resources, func(r *mcp.Resource, key string) {
		resource := *r
		resource.URI = prefix + key
		g.server.AddResource(&resource, read)
	}, func(names ...string) {
		g.server.RemoveResources(renameAll(names, func(s string) string { return prefix + s })...)
	})
	update(prior.templates, next.templates, func(t *mcp.ResourceTemplate, key string) {
		template := *t
		template.URITemplate = prefix + key
		g.server.AddResourceTemplate(&template, read)
	}, func(names ...string) {
		g.server.RemoveResourceTemplates(renameAll(names, func(s string) string { return prefix + s })...)
	})
}

func prefixContent(id string, c mcp.Content) {
	prefix := resourcePrefix(id)
	if prefix == "" {
		return
	}
	switch item := c.(type) {
	case *mcp.ResourceLink:
		item.URI = prefix + item.URI
	case *mcp.EmbeddedResource:
		if item.Resource != nil {
			item.Resource.URI = prefix + item.Resource.URI
		}
	}
}

func renameAll(names []string, transform func(string) string) []string {
	for i, name := range names {
		names[i] = transform(name)
	}
	return names
}

func relayError(ctx context.Context, err error) error {
	var protocol *jsonrpc.Error
	if errors.As(err, &protocol) {
		return protocol
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("upstream transport failed")
}
