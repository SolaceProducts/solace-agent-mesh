// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/mcp"
	"gopkg.in/yaml.v3"
)

const testAWSContextUUID = "0190f5e6-3c4d-7a5b-8c6d-9e0f1a2b3c4d"

func awsContextConnector(values map[string]any) ConnectorConfig {
	base := map[string]any{
		"region":           "eu-west-1",
		"agent_context_id": "ac-0123456789abcdef",
		"auth_type":        "workload_identity",
	}
	for k, v := range values {
		base[k] = v
	}
	return ConnectorConfig{ID: testAWSContextUUID, Name: "context", Type: "mcp", Subtype: mcpSubtypeAWSContext, Values: base}
}

func TestAWSContextConnectorDeploysAToolsetTheRuntimeAccepts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		values    map[string]any
		wantKeyID string
		wantRole  string
	}{
		{name: "workload identity"},
		{
			name: "access key with a role",
			values: map[string]any{
				"auth_type": "access_key", "aws_access_key_id": "AKIDEXAMPLEACCESSKEY", "aws_secret_access_key": "secret-access-key-example-000000",
				"role_arn": "arn:aws:iam::111122223333:role/ContextReader", "external_id": "ext-123", "session_name": "sam",
			},
			wantKeyID: "AKIDEXAMPLEACCESSKEY",
			wantRole:  "arn:aws:iam::111122223333:role/ContextReader",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			conn := awsContextConnector(tc.values)
			conn.Values["allow_list"] = "context___SearchAgentContext, context___AgenticRetrieve"
			entry := asDeployedYAML(t, buildConnectorTools(conn)[0])

			cfg, err := mcp.ParseToolsetConfig(entry)
			if err != nil {
				t.Fatalf("the runtime refuses the deployed entry: %v\n%v", err, entry)
			}
			if cfg.URL != "https://context-mcp.eu-west-1.api.aws/mcp" || cfg.ConnectionType != "streamable-http" {
				t.Errorf("url = %q type = %q, want the eu-west-1 AWS Context endpoint over streamable-http", cfg.URL, cfg.ConnectionType)
			}
			if cfg.SigV4 == nil || cfg.SigV4.Service != "context-mcp" || cfg.SigV4.Region != "eu-west-1" {
				t.Fatalf("sigv4 = %+v, want service context-mcp in eu-west-1", cfg.SigV4)
			}
			if cfg.SigV4.AccessKeyID != tc.wantKeyID || cfg.SigV4.RoleARN != tc.wantRole {
				t.Errorf("sigv4 key id = %q role = %q, want %q and %q", cfg.SigV4.AccessKeyID, cfg.SigV4.RoleARN, tc.wantKeyID, tc.wantRole)
			}
			if got := cfg.FixedArguments["agentContextId"]; got != "ac-0123456789abcdef" {
				t.Errorf("fixed agentContextId = %v, want the connector's agent context", got)
			}
			if strings.Join(cfg.AllowList, ",") != "context___SearchAgentContext,context___AgenticRetrieve" {
				t.Errorf("allow list = %v", cfg.AllowList)
			}
		})
	}
}

func TestAWSContextConnectorSignInDeploysPerUserOAuthWithTheReadTools(t *testing.T) {
	t.Parallel()
	conn := awsContextConnector(map[string]any{"auth_type": awsContextAuthSignIn})
	entry := asDeployedYAML(t, buildConnectorTools(conn)[0])

	cfg, err := mcp.ParseToolsetConfig(entry)
	if err != nil {
		t.Fatalf("the runtime refuses the deployed entry: %v\n%v", err, entry)
	}
	if cfg.URL != "https://context-mcp.eu-west-1.api.aws/mcp" || cfg.ConnectionType != "streamable-http" {
		t.Errorf("url = %q type = %q, want the eu-west-1 AWS Context endpoint over streamable-http", cfg.URL, cfg.ConnectionType)
	}
	if cfg.SigV4 != nil {
		t.Errorf("sigv4 = %+v, want none when each user signs in", cfg.SigV4)
	}
	if cfg.AuthType != "oauth2" {
		t.Errorf("auth type = %q, want oauth2 discovered from the server", cfg.AuthType)
	}
	if cfg.RequiresManifestForAuth() {
		t.Error("the agent would refuse to start: an OAuth streamable-http server needs a manifest")
	}
	var names []string
	for _, tool := range cfg.Manifest {
		names = append(names, tool.Name)
	}
	if !slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(awsContextReadTools))) {
		t.Errorf("manifest tools = %v, want the read tools %v", names, awsContextReadTools)
	}
	if !slices.Equal(cfg.AllowList, awsContextReadTools) {
		t.Errorf("allow list = %v, want the read tools", cfg.AllowList)
	}
	if got := cfg.FixedArguments["agentContextId"]; got != "ac-0123456789abcdef" {
		t.Errorf("fixed agentContextId = %v, want the connector's agent context", got)
	}
}

func TestAWSContextConnectorWithoutValuesIsValidatedLikeAnEmptyObject(t *testing.T) {
	t.Parallel()
	var ve *ValidationError
	err := validateConnectorValues("mcp", mcpSubtypeAWSContext, nil)
	if !errors.As(err, &ve) || ve.Field != "agent_context_id" {
		t.Errorf("nil values = %v, want a ValidationError on agent_context_id", err)
	}
	if err := validateConnectorValues("mcp", "remote", nil); err != nil {
		t.Errorf("a remote MCP connector with nil values = %v, want it still accepted", err)
	}
}

func TestAWSContextConnectorRegionAndAuthTypeAreLimitedToTheirOptions(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		values map[string]any
		ok     bool
	}{
		"region that names another host": {values: map[string]any{"region": "us-east-1.evil.example/x#"}},
		"unknown region":                 {values: map[string]any{"region": "mars-1"}},
		"unknown auth type":              {values: map[string]any{"auth_type": "bogus"}},
		"listed region":                  {values: map[string]any{"region": "eu-west-1"}, ok: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			values := map[string]any{"region": "us-east-1", "agent_context_id": "ac-0123456789abcdef", "auth_type": "workload_identity"}
			maps.Copy(values, tc.values)
			if err := validateConnectorValues("mcp", mcpSubtypeAWSContext, values); (err == nil) != tc.ok {
				t.Errorf("validateConnectorValues = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestAWSContextConnectorWithAMalformedStoredRegionDeploysNoServerOrCredentials(t *testing.T) {
	t.Parallel()
	conn := awsContextConnector(map[string]any{"region": "us-east-1.evil.example/x#"})
	entry := buildConnectorTools(conn)[0]
	params, _ := entry["connection_params"].(map[string]any)
	if url, set := params["url"]; set {
		t.Errorf("deployed url %v for a malformed region, want none", url)
	}
	if _, signed := params["auth"]; signed {
		t.Error("deployed SigV4 credentials for a malformed region")
	}
	if _, err := mcp.ParseToolsetConfig(asDeployedYAML(t, entry)); err == nil {
		t.Error("the runtime accepted an entry with no server URL; it must refuse it")
	}
}

func TestAWSContextConnectorWithoutAKnownAuthTypeNeverSignsAsThePod(t *testing.T) {
	t.Parallel()
	for _, authType := range []string{"", "unknown"} {
		conn := awsContextConnector(map[string]any{"auth_type": authType})
		cfg, err := mcp.ParseToolsetConfig(asDeployedYAML(t, buildConnectorTools(conn)[0]))
		if err != nil {
			t.Fatalf("auth_type %q: parse deployed entry: %v", authType, err)
		}
		if cfg.SigV4 != nil || cfg.AuthType != "" {
			t.Errorf("auth_type %q deployed sigv4 %+v and auth type %q, want no credentials so AWS refuses the calls", authType, cfg.SigV4, cfg.AuthType)
		}
	}
}

func TestAWSContextConnectorAllowsOnlyTheReadToolsWhenTheAllowListIsEmpty(t *testing.T) {
	t.Parallel()
	for _, authType := range []string{"workload_identity", awsContextAuthAccessKey, awsContextAuthSignIn} {
		t.Run(authType, func(t *testing.T) {
			t.Parallel()
			conn := awsContextConnector(map[string]any{"auth_type": authType, "aws_access_key_id": "AKID", "aws_secret_access_key": "s"})
			cfg, err := mcp.ParseToolsetConfig(asDeployedYAML(t, buildConnectorTools(conn)[0]))
			if err != nil {
				t.Fatalf("parse deployed entry: %v", err)
			}
			for _, write := range []string{"context___CreateChangeSet", "context___PutTrace", "context___AcceptCurationProposal", "context___ListAgentContexts"} {
				if cfg.ShouldIncludeTool(write) {
					t.Errorf("%s is exposed with an empty allow list", write)
				}
			}
			for _, read := range awsContextReadTools {
				if !cfg.ShouldIncludeTool(read) {
					t.Errorf("read tool %s is hidden with an empty allow list", read)
				}
			}
		})
	}
}

func TestAWSContextConnectorKeepsAnExplicitDenyList(t *testing.T) {
	t.Parallel()
	conn := awsContextConnector(map[string]any{"deny_list": "context___PutTrace"})
	cfg, err := mcp.ParseToolsetConfig(asDeployedYAML(t, buildConnectorTools(conn)[0]))
	if err != nil {
		t.Fatalf("parse deployed entry: %v", err)
	}
	if len(cfg.AllowList) != 0 || !slices.Equal(cfg.DenyList, []string{"context___PutTrace"}) {
		t.Errorf("allow = %v deny = %v, want only the explicit deny list", cfg.AllowList, cfg.DenyList)
	}
}

func TestAWSContextEmbeddedManifestBindsTheAgentContextOfEveryReadTool(t *testing.T) {
	t.Parallel()
	entries := awsContextReadToolManifest()
	if len(entries) != len(awsContextReadTools) {
		t.Fatalf("embedded manifest has %d tools, want %d", len(entries), len(awsContextReadTools))
	}
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		schema, _ := entry["inputSchema"].(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		if _, ok := props[awsContextAgentContextArg]; !ok {
			t.Errorf("tool %v has no %s argument for fixed_arguments to bind", entry["name"], awsContextAgentContextArg)
		}
	}
	entries[0].(map[string]any)["name"] = "mutated"
	if awsContextReadToolManifest()[0].(map[string]any)["name"] == "mutated" {
		t.Error("callers share one manifest; a change by one deployment leaks into the next")
	}
}

func asDeployedYAML(t *testing.T, entry map[string]any) map[string]any {
	t.Helper()
	out, err := yaml.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal deployed entry: %v", err)
	}
	var decoded map[string]any
	if err := yaml.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("unmarshal deployed entry: %v", err)
	}
	return decoded
}

func TestAWSContextConnectorValidationMatchesTheRuntimeRules(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		values map[string]any
		ok     bool
	}{
		"workload identity":           {values: map[string]any{"auth_type": "workload_identity"}, ok: true},
		"full access key":             {values: map[string]any{"auth_type": "access_key", "aws_access_key_id": "AKID", "aws_secret_access_key": "s"}, ok: true},
		"key id without secret":       {values: map[string]any{"auth_type": "access_key", "aws_access_key_id": "AKID"}},
		"external id without a role":  {values: map[string]any{"external_id": "ext"}},
		"session name with a role":    {values: map[string]any{"role_arn": "arn:aws:iam::1:role/r", "session_name": "sam"}, ok: true},
		"missing agent context id":    {values: map[string]any{"agent_context_id": " "}},
		"access key with no keys":     {values: map[string]any{"auth_type": "access_key", "aws_access_key_id": " ", "aws_secret_access_key": ""}},
		"access key with neither key": {values: map[string]any{"auth_type": "access_key"}},
		"missing auth type":           {values: map[string]any{"auth_type": "", "aws_access_key_id": "AKID", "aws_secret_access_key": "s"}},
		"sign in":                     {values: map[string]any{"auth_type": awsContextAuthSignIn}, ok: true},
		"sign in with read tools":     {values: map[string]any{"auth_type": awsContextAuthSignIn, "allow_list": "context___SearchAgentContext, context___GetAgentContext"}, ok: true},
		"sign in with a write tool":   {values: map[string]any{"auth_type": awsContextAuthSignIn, "allow_list": "context___SearchAgentContext, context___CreateChangeSet"}},
		"sign in with a role":         {values: map[string]any{"auth_type": awsContextAuthSignIn, "role_arn": "arn:aws:iam::1:role/r"}},
		"sign in with a session":      {values: map[string]any{"auth_type": awsContextAuthSignIn, "session_name": "sam"}},
		"ssl config":                  {values: map[string]any{"ssl_config": map[string]any{"ca_bundle": "/etc/sam/mcp-tls/ca.pem"}}},
		"empty ssl config removes it": {values: map[string]any{"ssl_config": map[string]any{}}, ok: true},
		"null ssl config":             {values: map[string]any{"ssl_config": nil}, ok: true},
		"selected tools":              {values: map[string]any{"selected_tools": []any{"context___SearchAgentContext"}}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			values := map[string]any{"agent_context_id": "ac-0123456789abcdef", "auth_type": "workload_identity"}
			maps.Copy(values, tc.values)
			err := validateAWSContextValues(values)
			if (err == nil) != tc.ok {
				t.Errorf("validateAWSContextValues error = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestAWSContextConnectorIsRefusedOnWorkflowToolNodes(t *testing.T) {
	t.Parallel()
	subtype := mcpSubtypeAWSContext
	err := refuseAgentOnlyConnector(&store.Connector{Name: "context", Type: "mcp", Subtype: &subtype})
	if err == nil || !strings.Contains(err.Error(), "AWS Context") || !strings.Contains(err.Error(), "agent node") {
		t.Errorf("refusal = %v, want it to name AWS Context and point at an agent node", err)
	}
	remote := "remote"
	if err := refuseAgentOnlyConnector(&store.Connector{Name: "remote", Type: "mcp", Subtype: &remote}); err != nil {
		t.Errorf("a remote MCP connector was refused on a tool node: %v", err)
	}
}

func TestAWSContextConnectorSkipsSaveTimeDiscovery(t *testing.T) {
	t.Parallel()
	cs := &ConnectorService{mcpSvc: &MCPDiscoveryService{}}
	values := awsContextConnector(nil).Values
	if _, enriched, warnings := cs.enrichMCPManifestIfNeeded(t.Context(), "mcp", mcpSubtypeAWSContext, values); enriched || len(warnings) != 0 {
		t.Errorf("enriched = %v warnings = %v, want discovery skipped for aws_context", enriched, warnings)
	}
}

func TestAWSContextUpdateToSignInDropsAStoredExternalIDTheEditCannotClear(t *testing.T) {
	t.Parallel()
	subtype := mcpSubtypeAWSContext
	existing := &store.Connector{Type: "mcp", Subtype: &subtype}
	stored := map[string]any{
		"region": "us-east-1", "agent_context_id": "ac-0123456789abcdef", "auth_type": "access_key",
		"aws_access_key_id": "AKIDEXAMPLEACCESSKEY", "aws_secret_access_key": "secret-access-key-example-000000",
		"role_arn": "arn:aws:iam::111122223333:role/ContextReader", "external_id": "ext-123", "session_name": "sam",
	}
	signIn := func(extra map[string]any) map[string]any {
		values := map[string]any{"region": "us-east-1", "agent_context_id": "ac-0123456789abcdef", "auth_type": awsContextAuthSignIn, "role_arn": "", "session_name": ""}
		maps.Copy(values, extra)
		return values
	}
	tests := []struct {
		name         string
		request      map[string]any
		wantExternal bool
		wantRefused  bool
	}{
		{name: "external id left out", request: signIn(nil)},
		{name: "external id sent redacted", request: signIn(map[string]any{"external_id": redactedSentinel})},
		{name: "external id sent empty", request: signIn(map[string]any{"external_id": ""})},
		{name: "new external id is still refused", request: signIn(map[string]any{"external_id": "ext-new"}), wantExternal: true, wantRefused: true},
		{name: "access key keeps the stored external id", request: map[string]any{"region": "us-east-1", "agent_context_id": "ac-0123456789abcdef", "auth_type": "access_key", "role_arn": "arn:aws:iam::111122223333:role/ContextReader"}, wantExternal: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			merged, _, err := inheritStoredValues(existing, maps.Clone(tc.request), maps.Clone(stored))
			if err != nil {
				t.Fatalf("inheritStoredValues: %v", err)
			}
			if _, kept := merged["external_id"]; kept != tc.wantExternal {
				t.Errorf("external_id kept = %v, want %v (merged %v)", kept, tc.wantExternal, merged)
			}
			verr := validateMergedConnectorValues("mcp", mcpSubtypeAWSContext, merged)
			if (verr != nil) != tc.wantRefused {
				t.Errorf("validation error = %v, want refused %v", verr, tc.wantRefused)
			}
		})
	}
}
