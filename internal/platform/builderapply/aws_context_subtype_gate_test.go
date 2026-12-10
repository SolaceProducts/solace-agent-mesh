// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package builderapply

import (
	"errors"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"
)

func awsContextConnector(name string) BuildComponentInput {
	return connectorWith(name, func(body map[string]any) {
		body["type"] = "mcp"
		body["subtype"] = "aws_context"
		body["values"] = map[string]any{
			"region":           "us-east-1",
			"agent_context_id": "ac-0123456789abcdef",
			"auth_type":        "workload_identity",
		}
	})
}

func registryWithAWSContextFlag(enabled bool) *features.Registry {
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: "mcp_aws_context_connector", ReleasePhase: features.PhaseExperimental, Default: enabled})
	return reg
}

func TestApply_RefusesAnAWSContextConnectorWhileItsFlagIsOff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		reg     *features.Registry
		wantErr bool
	}{
		{"flag off", registryWithAWSContextFlag(false), true},
		{"no registry", nil, true},
		{"flag on", registryWithAWSContextFlag(true), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTestService(t)
			svc.features = tc.reg

			resp, err := svc.Apply(t.Context(), ApplyBuildRequest{
				Components: []BuildComponentInput{awsContextConnector("aws-docs")},
			}, testActor)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}

			op := opFor(t, resp, kindConnector, "aws-docs")
			list, listErr := svc.deps.listConnectors(t.Context())
			if listErr != nil {
				t.Fatalf("listConnectors: %v", listErr)
			}
			if !tc.wantErr {
				if op.Status != statusSucceeded || op.Error != nil {
					t.Fatalf("op = %+v, want the connector created while the flag is on", op)
				}
				if len(list) != 1 {
					t.Errorf("connectors = %d, want 1", len(list))
				}
				return
			}
			if op.Status != statusFailed || op.Error == nil {
				t.Fatalf("op = %+v, want a failed operation", op)
			}
			if !strings.Contains(op.Error.Message, "mcp/aws_context") || !strings.Contains(op.Error.Message, "not enabled") {
				t.Errorf("message = %q, want it to say mcp/aws_context is not enabled", op.Error.Message)
			}
			if len(list) != 0 {
				t.Errorf("a gated connector was created anyway: %+v", list)
			}
		})
	}
}

func TestDryRun_RefusesAnAWSContextConnectorWhileItsFlagIsOff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		reg        *features.Registry
		wantStatus string
	}{
		{"flag off", registryWithAWSContextFlag(false), statusFailed},
		{"flag on", registryWithAWSContextFlag(true), statusPlanned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTestService(t)
			svc.features = tc.reg

			dry, err := svc.Apply(t.Context(), ApplyBuildRequest{DryRun: true, Components: []BuildComponentInput{awsContextConnector("aws-docs")}}, testActor)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			op := opFor(t, dry, kindConnector, "aws-docs")
			if op.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q (op %+v)", op.Status, tc.wantStatus, op)
			}
			if tc.wantStatus == statusFailed && (op.Error == nil || !strings.Contains(op.Error.Message, "mcp/aws_context")) {
				t.Errorf("op = %+v, want an error naming mcp/aws_context", op)
			}
		})
	}
}

func TestRejectInvalidCreate_AWSContextSubtypeErrorNamesTheSubtypeField(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	create := entplatform.CreateConnectorRequest{Name: "aws-docs", Type: "mcp", Subtype: "aws_context"}

	svc.features = registryWithAWSContextFlag(false)
	err := svc.rejectInvalidCreate(create)
	ve, ok := errors.AsType[*entplatform.ValidationError](err)
	if !ok || ve.Field != "subtype" {
		t.Fatalf("err = %v, want a ValidationError on field subtype", err)
	}

	svc.features = registryWithAWSContextFlag(true)
	if ve, ok := errors.AsType[*entplatform.ValidationError](svc.rejectInvalidCreate(create)); ok && ve.Field == "subtype" {
		t.Errorf("err = %v, want no subtype refusal while the flag is on", ve)
	}
}
