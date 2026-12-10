// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const awsContextFlag = "mcp_aws_context_connector"

func awsContextValues() map[string]any {
	return map[string]any{
		"region":           "us-east-1",
		"agent_context_id": "ac-0123456789abcdef",
		"auth_type":        "workload_identity",
	}
}

func mcpSubtypes(t *testing.T, app *apiClient) []string {
	t.Helper()
	schema := decodeData[ConnectorSchema](t, app.call(http.MethodGet, "/connectorSchemas/mcp", nil))
	names := make([]string, 0, len(schema.Subtypes))
	for _, s := range schema.Subtypes {
		names = append(names, s.Subtype)
	}
	return names
}

func TestConnectors_FlagTurnsTheAWSContextSubtypeOffAndOnAgain(t *testing.T) {
	t.Setenv(features.EnvVarName(awsContextFlag), "false")
	core, deps := newTestCore(t)
	app := newAPIClient(t, core)

	if got := mcpSubtypes(t, app); !slices.Equal(got, []string{"remote"}) {
		t.Errorf("mcp subtypes = %v while %s is off, want only remote", got, awsContextFlag)
	}

	rec := app.call(http.MethodPost, "/connectors", map[string]any{
		"name": "blocked-aws-context", "description": "An AWS Context connector while its subtype is off.",
		"connectorType": "mcp", "connectorSubtype": "aws_context", "values": awsContextValues(),
	})
	expectDetail(t, rec, http.StatusUnprocessableEntity, "connectorSubtype")
	if detail := decodeError(t, rec).ValidationDetails["connectorSubtype"]; !strings.Contains(strings.Join(detail, " "), "not enabled") {
		t.Errorf("connectorSubtype detail = %v, want it to say the subtype is not enabled", detail)
	}

	repo := store.NewConnectorRepo(deps.DB)
	awsContext, remote := "aws_context", "remote"
	seeded := []*store.Connector{
		{Name: "seeded-aws-context", Type: "mcp", Subtype: &awsContext, CreatedBy: "u", UpdatedBy: "u"},
		{Name: "seeded-remote", Type: "mcp", Subtype: &remote, CreatedBy: "u", UpdatedBy: "u"},
		{Name: "seeded-no-subtype", Type: "mcp", CreatedBy: "u", UpdatedBy: "u"},
	}
	for _, c := range seeded {
		if err := repo.Create(t.Context(), c); err != nil {
			t.Fatalf("seed %s: %v", c.Name, err)
		}
	}
	if deps.DB.Dialect() != "postgres" {
		if _, err := deps.DB.ExecContext(t.Context(), deps.DB.Rebind("UPDATE connectors SET subtype = NULL WHERE id = ?"), seeded[2].ID); err != nil {
			t.Fatalf("store a NULL subtype, as rows written before subtypes were required have: %v", err)
		}
	}
	hidden := decodeList[Connector](t, app.call(http.MethodGet, "/connectors", nil))
	if got := connectorNames(hidden.Data); !slices.Equal(sortedNames(got), []string{"seeded-no-subtype", "seeded-remote"}) {
		t.Errorf("list = %v while %s is off, want the remote and the subtype-less connector only", got, awsContextFlag)
	}

	t.Setenv(features.EnvVarName(awsContextFlag), "true")

	if got := mcpSubtypes(t, app); !slices.Equal(got, []string{"remote", "aws_context"}) {
		t.Errorf("mcp subtypes = %v while %s is on, want [remote aws_context]", got, awsContextFlag)
	}
	shown := decodeList[Connector](t, app.call(http.MethodGet, "/connectors", nil))
	if len(shown.Data) != 3 {
		t.Errorf("list = %v while %s is on, want all three seeded connectors", connectorNames(shown.Data), awsContextFlag)
	}
	created := app.call(http.MethodPost, "/connectors", map[string]any{
		"name": "allowed-aws-context", "description": "An AWS Context connector while its subtype is on.",
		"connectorType": "mcp", "connectorSubtype": "aws_context", "values": awsContextValues(),
	})
	expectStatus(t, created, http.StatusCreated)
}

func TestConnectors_AWSContextRefusesHalfAnAccessKeyAndRoleOptionsWithoutARole(t *testing.T) {
	t.Setenv(features.EnvVarName(awsContextFlag), "true")
	core, _ := newTestCore(t)
	app := newAPIClient(t, core)

	tests := map[string]map[string]any{
		"key id without secret": {"auth_type": "access_key", "aws_access_key_id": "AKIDEXAMPLEACCESSKEY"},
		"external id without role": {
			"external_id": "ext-123",
		},
		"session name without role": {
			"session_name": "sam",
		},
	}
	for name, extra := range tests {
		t.Run(name, func(t *testing.T) {
			values := awsContextValues()
			for k, v := range extra {
				values[k] = v
			}
			rec := app.call(http.MethodPost, "/connectors", map[string]any{
				"name": "invalid-aws-context", "description": "An AWS Context connector with conflicting credentials.",
				"connectorType": "mcp", "connectorSubtype": "aws_context", "values": values,
			})
			if rec.Code == http.StatusCreated {
				t.Fatalf("created a connector with %s", name)
			}
		})
	}
}

func TestConnectors_AWSContextWithoutValuesIsRefused(t *testing.T) {
	t.Setenv(features.EnvVarName(awsContextFlag), "true")
	core, _ := newTestCore(t)
	app := newAPIClient(t, core)

	for name, body := range map[string]map[string]any{
		"values omitted": {},
		"values null":    {"values": nil},
	} {
		t.Run(name, func(t *testing.T) {
			body["name"] = "aws-context-without-values"
			body["description"] = "An AWS Context connector that names no agent context."
			body["connectorType"] = "mcp"
			body["connectorSubtype"] = "aws_context"
			rec := app.call(http.MethodPost, "/connectors", body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 for an aws_context connector with %s: %s", rec.Code, name, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "agent_context_id") {
				t.Errorf("refusal %s does not name agent_context_id", rec.Body.String())
			}
		})
	}
}

func sortedNames(names []string) []string {
	out := slices.Clone(names)
	slices.Sort(out)
	return out
}
