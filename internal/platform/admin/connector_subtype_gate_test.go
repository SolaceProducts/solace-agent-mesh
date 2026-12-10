// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const awsContextGateFlag = "mcp_aws_context_connector"

func awsContextGateRegistry(t *testing.T, enabled bool) *features.Registry {
	t.Helper()
	t.Setenv(features.EnvVarName(awsContextGateFlag), "")
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: awsContextGateFlag, ReleasePhase: features.PhaseExperimental, Default: enabled})
	return reg
}

func seedGatedConnector(t *testing.T, f *describeFixture, name string, subtype *string) {
	t.Helper()
	desc := "connector used by the subtype gate tests"
	values := `{"region":"us-east-1","agent_context_id":"ac-0123456789abcdef","auth_type":"workload_identity"}`
	conn := &store.Connector{Name: name, Description: &desc, Type: "mcp", Subtype: subtype, Values: &values, CreatedBy: "u", UpdatedBy: "u"}
	if err := f.connectors.Create(t.Context(), conn); err != nil {
		t.Fatalf("create connector %q: %v", name, err)
	}
	if subtype == nil && f.db.Dialect() != "postgres" {
		if _, err := f.db.ExecContext(t.Context(), f.db.Rebind("UPDATE connectors SET subtype = NULL WHERE id = ?"), conn.ID); err != nil {
			t.Fatalf("store a NULL subtype for %q: %v", name, err)
		}
	}
}

func listedConnectorNames(t *testing.T, f *describeFixture) []string {
	t.Helper()
	got, err := f.mp.HandleManagement(t.Context(), "get", []string{"connectors"}, nil, nil)
	if err != nil {
		t.Fatalf("list connectors: %v", err)
	}
	resp, ok := got.(*PaginatedResponse[ConnectorResponse])
	if !ok {
		t.Fatalf("response is %T, want *PaginatedResponse[ConnectorResponse]", got)
	}
	names := make([]string, 0, len(resp.Data))
	for _, c := range resp.Data {
		names = append(names, c.Name)
	}
	slices.Sort(names)
	return names
}

func TestManageableConnectorList_HidesTheAWSContextSubtypeWhileItsFlagIsOff(t *testing.T) {
	f := newDescribeFixture(t)
	awsContext, remote := "aws_context", "remote"
	seedGatedConnector(t, f, "gate-aws-context", &awsContext)
	seedGatedConnector(t, f, "gate-remote", &remote)
	seedGatedConnector(t, f, "gate-no-subtype", nil)

	f.mp.deps.FeatureRegistry = awsContextGateRegistry(t, false)
	if got, want := listedConnectorNames(t, f), []string{"gate-no-subtype", "gate-remote"}; !slices.Equal(got, want) {
		t.Errorf("list = %v while %s is off, want %v", got, awsContextGateFlag, want)
	}

	f.mp.deps.FeatureRegistry = awsContextGateRegistry(t, true)
	if got, want := listedConnectorNames(t, f), []string{"gate-aws-context", "gate-no-subtype", "gate-remote"}; !slices.Equal(got, want) {
		t.Errorf("list = %v while %s is on, want %v", got, awsContextGateFlag, want)
	}
}

func TestToolsDescribe_ReportsAnAWSContextConnectorDisabledWhileItsFlagIsOff(t *testing.T) {
	f := newDescribeFixture(t)
	awsContext := "aws_context"
	seedGatedConnector(t, f, "gate-aws-context", &awsContext)

	f.mp.deps.FeatureRegistry = awsContextGateRegistry(t, false)
	got := f.one(t, connectorRef("gate-aws-context", ""))
	if got.Status != describeStatusUnavailable || got.Reason != reasonTypeDisabled {
		t.Errorf("flag off: got status %q reason %q, want %q and %q", got.Status, got.Reason, describeStatusUnavailable, reasonTypeDisabled)
	}
	if got.ConnectorName != "gate-aws-context" || got.ConnectorType != "mcp" {
		t.Errorf("flag off: got connector %q of type %q, want gate-aws-context of mcp", got.ConnectorName, got.ConnectorType)
	}

	f.mp.deps.FeatureRegistry = awsContextGateRegistry(t, true)
	for _, got := range f.describe(t, connectorRef("gate-aws-context", "")).Tools {
		if got.Reason == reasonTypeDisabled {
			t.Errorf("flag on: tool %q reported disabled, want the connector described", got.Name)
		}
	}
}

func TestToolsDescribe_ListsTheDefaultToolsOfAWorkloadIdentityAWSContextConnector(t *testing.T) {
	f := newDescribeFixture(t)
	awsContext := "aws_context"
	seedGatedConnector(t, f, "gate-aws-context", &awsContext)
	f.mp.deps.FeatureRegistry = awsContextGateRegistry(t, true)

	resp := f.describe(t, connectorRef("gate-aws-context", ""))
	var names []string
	for _, tool := range resp.Tools {
		if tool.Status == describeStatusUnavailable {
			t.Fatalf("tool %q reported unavailable with reason %q", tool.Name, tool.Reason)
		}
		names = append(names, tool.Name)
		if tool.ToolNode.Usable || tool.ToolNode.Reason != reasonAgentNodeOnly {
			t.Errorf("tool %q toolNode = %+v, want unusable with %q: workflow tool nodes refuse AWS Context connectors", tool.Name, tool.ToolNode, reasonAgentNodeOnly)
		}
		if slices.Contains(schemaProperties(t, tool.Parameters), awsContextAgentContextArg) {
			t.Errorf("tool %q shows %s, which the runtime hides from the model", tool.Name, awsContextAgentContextArg)
		}
	}
	slices.Sort(names)
	want := slices.Sorted(slices.Values(awsContextReadTools))
	if !slices.Equal(names, want) {
		t.Errorf("described tools = %v, want the default read tools %v", names, want)
	}
}

func TestToolsDescribe_AWSContextAllowListedToolsMatchWhatTheRuntimeRegisters(t *testing.T) {
	f := newDescribeFixture(t)
	f.mp.deps.FeatureRegistry = awsContextGateRegistry(t, true)
	subtype := "aws_context"
	seed := func(name, values string) {
		t.Helper()
		desc := "AWS Context connector for the describe allow-list test"
		conn := &store.Connector{Name: name, Description: &desc, Type: "mcp", Subtype: &subtype, Values: &values, CreatedBy: "u", UpdatedBy: "u"}
		if err := f.connectors.Create(t.Context(), conn); err != nil {
			t.Fatalf("create connector %q: %v", name, err)
		}
	}
	const base = `"region":"us-east-1","agent_context_id":"ac-0123456789abcdef"`
	seed("ctx-workload", `{`+base+`,"auth_type":"workload_identity","allow_list":"context___SearchAgentContext, context___PutTrace"}`)
	seed("ctx-key", `{`+base+`,"auth_type":"access_key","aws_access_key_id":"AKIDEXAMPLE0000000","aws_secret_access_key":"secret-access-key-example-000000","allow_list":"context___SearchAgentContext, context___PutTrace"}`)
	seed("ctx-sign-in", `{`+base+`,"auth_type":"aws_sign_in","allow_list":"context___SearchAgentContext, context___GetAgentContext"}`)

	for connector, want := range map[string][]string{
		"ctx-workload": {"context___PutTrace", "context___SearchAgentContext"},
		"ctx-key":      {"context___PutTrace", "context___SearchAgentContext"},
		"ctx-sign-in":  {"context___GetAgentContext", "context___SearchAgentContext"},
	} {
		resp := f.describe(t, connectorRef(connector, ""))
		var names []string
		for _, tool := range resp.Tools {
			names = append(names, tool.Name)
			if tool.Status == describeStatusUnavailable {
				t.Errorf("%s: %s unavailable: %s", connector, tool.Name, tool.Reason)
			}
			if slices.Contains(awsContextReadTools, tool.Name) {
				var schema struct {
					Properties map[string]any `json:"properties"`
					Required   []string       `json:"required"`
				}
				if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
					t.Fatalf("%s: %s parameters: %v", connector, tool.Name, err)
				}
				if _, shown := schema.Properties[awsContextAgentContextArg]; shown || slices.Contains(schema.Required, awsContextAgentContextArg) {
					t.Errorf("%s: %s still shows %s in properties or required", connector, tool.Name, awsContextAgentContextArg)
				}
				continue
			}
			if tool.Parameters != nil || !slices.Contains(tool.Notes, reasonPinnedNoManifest) {
				t.Errorf("%s: %s outside the built-in read tools has parameters %s and notes %v, want unknown parameters", connector, tool.Name, tool.Parameters, tool.Notes)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Errorf("%s: described tools = %v, want %v", connector, names, want)
		}
	}
}

func TestToolsDescribe_DoesNotSuggestAnAWSContextConnectorWhileItsFlagIsOff(t *testing.T) {
	f := newDescribeFixture(t)
	awsContext, remote := "aws_context", "remote"
	seedGatedConnector(t, f, "Gate Docs", &awsContext)
	seedGatedConnector(t, f, "gate-dock", &remote)

	f.mp.deps.FeatureRegistry = awsContextGateRegistry(t, false)
	got := f.one(t, connectorRef("gate-doc", ""))
	if got.Reason != reasonConnectorNotFound {
		t.Fatalf("flag off: reason = %q, want %q", got.Reason, reasonConnectorNotFound)
	}
	if !slices.Equal(got.Suggestions, []string{"gate-dock"}) {
		t.Errorf("flag off: suggestions = %v, want only gate-dock", got.Suggestions)
	}

	similar := f.one(t, connectorRef("gatedocs", ""))
	if similar.Reason != reasonConnectorNotFound || slices.Contains(similar.Suggestions, "Gate Docs") {
		t.Errorf("flag off: a name that normalises to the hidden connector gave reason %q and suggestions %v, want not found without Gate Docs", similar.Reason, similar.Suggestions)
	}

	f.mp.deps.FeatureRegistry = awsContextGateRegistry(t, true)
	got = f.one(t, connectorRef("gate-doc", ""))
	if !slices.Contains(got.Suggestions, "Gate Docs") {
		t.Errorf("flag on: suggestions = %v, want Gate Docs among them", got.Suggestions)
	}
	similar = f.one(t, connectorRef("gatedocs", ""))
	if !slices.Equal(similar.Suggestions, []string{"Gate Docs"}) {
		t.Errorf("flag on: suggestions = %v, want exactly Gate Docs", similar.Suggestions)
	}
}

func TestConnectorNamesOfTypeLeavesOutAHiddenSubtype(t *testing.T) {
	f := newDescribeFixture(t)
	awsContext, remote := "aws_context", "remote"
	seedGatedConnector(t, f, "Gate Docs", &awsContext)
	seedGatedConnector(t, f, "gate-dock", &remote)

	for _, tc := range []struct {
		enabled bool
		want    []string
	}{
		{enabled: false, want: []string{"gate-dock"}},
		{enabled: true, want: []string{"Gate Docs", "gate-dock"}},
	} {
		d := &ToolDescriber{connectors: f.connectors, flags: awsContextGateRegistry(t, tc.enabled), access: describeAccess{connectors: true}}
		got, err := d.connectorNamesOfType(t.Context(), "mcp")
		if err != nil {
			t.Fatalf("connectorNamesOfType: %v", err)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("flag on = %v: names = %v, want %v", tc.enabled, got, tc.want)
		}
	}
}

func TestConnectorFeatureKeysResolveInTheShippedCatalog(t *testing.T) {
	reg := features.NewRegistry()
	if err := features.LoadFlags(reg); err != nil {
		t.Fatalf("LoadFlags: %v", err)
	}
	for kind, key := range connectorSubtypeFeatureKeys {
		if _, ok := reg.Get(key); !ok {
			t.Errorf("subtype %s/%s is gated on %q, which the shipped catalog does not define", kind.Type, kind.Subtype, key)
		}
	}
	for connType, key := range connectorTypeFeatureKeys {
		if _, ok := reg.Get(key); !ok {
			t.Errorf("type %s is gated on %q, which the shipped catalog does not define", connType, key)
		}
	}

	t.Setenv(features.EnvVarName(awsContextGateFlag), "")
	def, _ := reg.Get(awsContextGateFlag)
	if def.ReleasePhase != features.PhaseExperimental {
		t.Errorf("%s release phase = %q, want %q", awsContextGateFlag, def.ReleasePhase, features.PhaseExperimental)
	}
	if !reg.IsEnabled(awsContextGateFlag) {
		t.Errorf("%s is off with no override; the AWS Context connector would be hidden by default", awsContextGateFlag)
	}
	if ConnectorSubtypeHidden(reg, "mcp", "aws_context") {
		t.Error("the aws_context subtype is hidden in the shipped catalog with no override")
	}
}
