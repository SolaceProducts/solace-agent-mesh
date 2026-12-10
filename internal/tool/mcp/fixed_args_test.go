// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const testAgentContextID = "ac-0123456789abcdef"

type receivedArgs struct {
	mu   sync.Mutex
	args []map[string]any
}

func (r *receivedArgs) record(args map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
}

func (r *receivedArgs) last(t *testing.T) map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.args) == 0 {
		t.Fatal("the server received no tool call")
	}
	return r.args[len(r.args)-1]
}

func newContextSearchServer(t *testing.T, useTLS bool) (*httptest.Server, *receivedArgs) {
	t.Helper()
	received := &receivedArgs{}
	srv := server.NewMCPServer("context-search", "1.0.0", server.WithToolCapabilities(true))
	srv.AddTool(mcpgo.NewTool("context___SearchAgentContext",
		mcpgo.WithDescription("Searches an agent context."),
		mcpgo.WithString("agentContextId", mcpgo.Required()),
		mcpgo.WithString("query", mcpgo.Required()),
	), func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		received.record(req.GetArguments())
		return mcpgo.NewToolResultText("ok"), nil
	})
	ts := httptest.NewUnstartedServer(server.NewStreamableHTTPServer(srv))
	if useTLS {
		ts.StartTLS()
	} else {
		ts.Start()
	}
	t.Cleanup(ts.Close)
	return ts, received
}

func fixedArgsToolset(url string, extra map[string]any) map[string]any {
	raw := map[string]any{
		"tool_type":          "mcp",
		"connection_params":  map[string]any{"type": "streamable-http", "url": url},
		FixedArgumentsKey:    map[string]any{"agentContextId": testAgentContextID},
		sourceConnectorIDKey: "0190f5e6-3c4d-7a5b-8c6d-9e0f1a2b3c4d",
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func TestFixedArgumentsAreHiddenFromTheModelAndSentOnEveryCall(t *testing.T) {
	t.Parallel()
	manifest := []any{map[string]any{
		"name":        "context___SearchAgentContext",
		"description": "Searches an agent context.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"agentContextId": map[string]any{"type": "string"},
				"query":          map[string]any{"type": "string"},
			},
			"required": []any{"agentContextId", "query"},
		},
	}}
	cases := []struct {
		name   string
		useTLS bool
		extra  map[string]any
	}{
		{name: "bifrost client", extra: nil},
		{name: "direct client", useTLS: true},
		{name: "manifest", extra: map[string]any{"manifest": manifest}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts, received := newContextSearchServer(t, tc.useTLS)
			raw := fixedArgsToolset(ts.URL+"/mcp", tc.extra)
			if tc.useTLS {
				raw["connection_params"].(map[string]any)["ssl_config"] = map[string]any{"verify": false}
			}
			cfg, err := ParseToolsetConfig(raw)
			if err != nil {
				t.Fatalf("ParseToolsetConfig: %v", err)
			}
			mgr := NewManager(slog.Default())
			t.Cleanup(mgr.Stop)
			if addErr := mgr.AddClient(cfg); addErr != nil {
				t.Fatalf("AddClient: %v", addErr)
			}
			if tc.useTLS {
				if _, direct := clientCounts(mgr); direct != 1 {
					t.Fatalf("direct clients = %d, want the entry on the direct path", direct)
				}
			}
			tools, err := mgr.DiscoverTools(cfg)
			if err != nil || len(tools) != 1 {
				t.Fatalf("DiscoverTools = %d tools, %v", len(tools), err)
			}
			search := tools[0]

			schema := search.Parameters().Map()
			props, _ := schema["properties"].(map[string]any)
			if _, shown := props["agentContextId"]; shown {
				t.Errorf("the model is still shown agentContextId: %v", props)
			}
			if _, kept := props["query"]; !kept {
				t.Errorf("the model lost the query argument: %v", props)
			}
			if requiredNames(schema["required"]) != "query" {
				t.Errorf("required = %v, want only query", schema["required"])
			}

			_, err = search.Execute(t.Context(), map[string]any{"query": "customers", "agentContextId": "ac-the-model-guessed"}, newMCPToolCtx(t))
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			got := received.last(t)
			if got["agentContextId"] != testAgentContextID || got["query"] != "customers" {
				t.Errorf("server received %v, want agentContextId %q and the model's query", got, testAgentContextID)
			}
		})
	}
}

func TestFixedArgumentsBindOnlyToolsThatDeclareThem(t *testing.T) {
	t.Parallel()
	received := map[string]*receivedArgs{"context___SearchAgentContext": {}, "context___ListAgentContexts": {}}
	srv := server.NewMCPServer("context-mixed", "1.0.0", server.WithToolCapabilities(true))
	srv.AddTool(mcpgo.NewTool("context___SearchAgentContext",
		mcpgo.WithString("agentContextId", mcpgo.Required()),
		mcpgo.WithString("query", mcpgo.Required()),
	), func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		received["context___SearchAgentContext"].record(req.GetArguments())
		return mcpgo.NewToolResultText("ok"), nil
	})
	srv.AddTool(mcpgo.NewTool("context___ListAgentContexts",
		mcpgo.WithString("nextToken"),
	), func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		received["context___ListAgentContexts"].record(req.GetArguments())
		return mcpgo.NewToolResultText("ok"), nil
	})
	ts := httptest.NewServer(server.NewStreamableHTTPServer(srv))
	t.Cleanup(ts.Close)

	cfg, err := ParseToolsetConfig(fixedArgsToolset(ts.URL+"/mcp", nil))
	if err != nil {
		t.Fatalf("ParseToolsetConfig: %v", err)
	}
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if addErr := mgr.AddClient(cfg); addErr != nil {
		t.Fatalf("AddClient: %v", addErr)
	}
	tools, err := mgr.DiscoverTools(cfg)
	if err != nil || len(tools) != 2 {
		t.Fatalf("DiscoverTools = %d tools, %v", len(tools), err)
	}
	for _, tl := range tools {
		args := map[string]any{"query": "customers"}
		if strings.HasSuffix(tl.Name(), "ListAgentContexts") {
			args = map[string]any{}
		}
		if _, err := tl.Execute(t.Context(), args, newMCPToolCtx(t)); err != nil {
			t.Fatalf("Execute %s: %v", tl.Name(), err)
		}
	}
	if got := received["context___SearchAgentContext"].last(t)["agentContextId"]; got != testAgentContextID {
		t.Errorf("the declaring tool received agentContextId %v, want %q", got, testAgentContextID)
	}
	if got, sent := received["context___ListAgentContexts"].last(t)["agentContextId"]; sent {
		t.Errorf("a tool that does not declare agentContextId received it: %v", got)
	}
	if unbound := unboundFixedArguments(map[string]any{"agentContextId": "x", "agentContextIdd": "y"}, tools); !slices.Equal(unbound, []string{"agentContextIdd"}) {
		t.Errorf("unbound fixed arguments = %v, want only the misspelled name", unbound)
	}
}

func TestFixedArgumentsBindAManifestToolThatDeclaresThemThroughComposition(t *testing.T) {
	t.Parallel()
	ts, received := newContextSearchServer(t, false)
	manifest := []any{map[string]any{
		"name": "context___SearchAgentContext",
		"inputSchema": map[string]any{
			"type":       "object",
			"properties": map[string]any{"query": map[string]any{"type": "string"}},
			"allOf": []any{map[string]any{
				"properties": map[string]any{"agentContextId": map[string]any{"type": "string"}},
				"required":   []any{"agentContextId"},
			}},
		},
	}}
	cfg, err := ParseToolsetConfig(fixedArgsToolset(ts.URL+"/mcp", map[string]any{"manifest": manifest}))
	if err != nil {
		t.Fatalf("ParseToolsetConfig: %v", err)
	}
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if addErr := mgr.AddClient(cfg); addErr != nil {
		t.Fatalf("AddClient: %v", addErr)
	}
	tools, err := mgr.DiscoverTools(cfg)
	if err != nil || len(tools) != 1 {
		t.Fatalf("DiscoverTools = %d tools, %v", len(tools), err)
	}
	if _, err := tools[0].Execute(t.Context(), map[string]any{"query": "customers", "agentContextId": "ac-the-model-guessed"}, newMCPToolCtx(t)); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := received.last(t)["agentContextId"]; got != testAgentContextID {
		t.Errorf("server received agentContextId %v, want the fixed %q even though the schema declares it under allOf", got, testAgentContextID)
	}
}

func requiredNames(v any) string {
	var names []string
	switch list := v.(type) {
	case []any:
		for _, n := range list {
			if s, ok := n.(string); ok {
				names = append(names, s)
			}
		}
	case []string:
		names = list
	}
	slices.Sort(names)
	return strings.Join(names, ",")
}

func TestFixedArgumentsAreRefusedOnAHandWrittenEntry(t *testing.T) {
	t.Parallel()
	for name, marker := range map[string]any{"no connector id": nil, "empty connector id": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := fixedArgsToolset("https://mcp.example.com/mcp", nil)
			if marker == nil {
				delete(raw, sourceConnectorIDKey)
			} else {
				raw[sourceConnectorIDKey] = marker
			}
			err := ValidateToolsetConfig(raw)
			if err == nil || !strings.Contains(err.Error(), "set only by a connector") {
				t.Errorf("ValidateToolsetConfig error = %v, want the connector-only refusal", err)
			}
		})
	}
}

func TestDeclaresFixedArguments(t *testing.T) {
	t.Parallel()
	if !DeclaresFixedArguments(map[string]any{FixedArgumentsKey: map[string]any{}}) {
		t.Error("an entry with fixed_arguments is not reported")
	}
	if DeclaresFixedArguments(map[string]any{"tool_type": "mcp"}) {
		t.Error("an entry without fixed_arguments is reported")
	}
}

func TestFixedArgumentsConfigMustBeAMapOfNames(t *testing.T) {
	t.Parallel()
	tests := map[string]any{
		"a list":     []any{"agentContextId"},
		"a string":   "agentContextId=ac-1",
		"empty name": map[string]any{"": "x"},
	}
	for name, value := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := fixedArgsToolset("https://mcp.example.com/mcp", nil)
			raw[FixedArgumentsKey] = value
			if err := ValidateToolsetConfig(raw); err == nil || !strings.Contains(err.Error(), FixedArgumentsKey) {
				t.Errorf("ValidateToolsetConfig error = %v, want one naming %s", err, FixedArgumentsKey)
			}
		})
	}
}

func TestEntriesDifferingOnlyInFixedArgumentsShareOneConnection(t *testing.T) {
	t.Parallel()
	a, err := ParseToolsetConfig(fixedArgsToolset("https://mcp.example.com/mcp", map[string]any{"tool_name_prefix": "a_"}))
	if err != nil {
		t.Fatalf("ParseToolsetConfig a: %v", err)
	}
	b := fixedArgsToolset("https://mcp.example.com/mcp", map[string]any{"tool_name_prefix": "b_"})
	b[FixedArgumentsKey] = map[string]any{"agentContextId": "ac-other"}
	bCfg, err := ParseToolsetConfig(b)
	if err != nil {
		t.Fatalf("ParseToolsetConfig b: %v", err)
	}
	if a.ClientID != bCfg.ClientID {
		t.Errorf("client ids differ (%q vs %q): two agent contexts on one server should share its connection", a.ClientID, bCfg.ClientID)
	}
}
