// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package skill

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/typeschema"
)

func TestWriteTypeFieldExample_CommentsOutAnOptionalSecret(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		required bool
		want     string
	}{
		{"optional secret", false, "    # optional: external_id: ${CTX_EXTERNAL_ID}  # secret — provide via env var\n"},
		{"required secret", true, "    external_id: ${CTX_EXTERNAL_ID}  # secret — provide via env var\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			writeTypeFieldExample(&buf, "    ", typeschema.TypeFieldSchema{Name: "external_id", Type: "password", Secret: true, Required: tc.required}, "ctx", "CTX")
			if got := buf.String(); got != tc.want {
				t.Errorf("example line = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStringExampleValue_TakesTheSampleFromTheHintWhenThereIsNoPlaceholder(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		field typeschema.TypeFieldSchema
		want  string
	}{
		{"example in hint", typeschema.TypeFieldSchema{Hint: "Doesn't apply here. Example: arn:aws:iam::123456789012:role/Reader", MinLen: 20}, "arn:aws:iam::123456789012:role/Reader"},
		{"hint is only the example", typeschema.TypeFieldSchema{Hint: "Example: ac-0123", MinLen: 4}, "ac-0123"},
		{"default in hint", typeschema.TypeFieldSchema{Hint: "Applies only with a role. Default: solace-agent-mesh-mcp", MinLen: 2}, "solace-agent-mesh-mcp"},
		{"placeholder wins over hint", typeschema.TypeFieldSchema{Placeholder: "from-placeholder", Hint: "Example: from-hint"}, "from-placeholder"},
		{"schema default wins over hint", typeschema.TypeFieldSchema{Default: "us-east-1", Hint: "Example: eu-west-1"}, "us-east-1"},
		{"hint without a sample falls back to min length", typeschema.TypeFieldSchema{Hint: "The AWS Region.", MinLen: 3}, "xxx"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := stringExampleValue(tc.field); got != tc.want {
				t.Errorf("stringExampleValue = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApplicableFieldExamples_SelectFollowsSchemaDefault(t *testing.T) {
	fields := []typeschema.TypeFieldSchema{
		{
			Name:     "authMode",
			Type:     "select",
			Required: true,
			Default:  "hmac",
			OneOf:    []typeschema.TypeFieldOption{{Value: "token"}, {Value: "hmac"}},
		},
		{Name: "tokenName", Type: "string", Required: true, ShownWhen: map[string]any{"authMode": "token"}},
		{Name: "signatureHeader", Type: "string", Required: true, ShownWhen: map[string]any{"authMode": "hmac"}},
	}
	var buf bytes.Buffer
	writeApplicableFieldExamples(&buf, fields, "hook", "HOOK")
	got := buf.String()

	if !strings.Contains(got, `authMode: "hmac"`) {
		t.Errorf("example should pick the schema default, got:\n%s", got)
	}
	if !strings.Contains(got, "signatureHeader:") || strings.Contains(got, "tokenName:") {
		t.Errorf("example should carry only the fields the default mode accepts, got:\n%s", got)
	}
}

func TestApplicableFieldExamples_SelectIgnoresDefaultOutsideOptions(t *testing.T) {
	f := typeschema.TypeFieldSchema{
		Name:     "mode",
		Type:     "select",
		Required: true,
		Default:  "retired",
		OneOf:    []typeschema.TypeFieldOption{{Value: "a"}, {Value: "b"}},
	}
	var buf bytes.Buffer
	writeApplicableFieldExamples(&buf, []typeschema.TypeFieldSchema{f}, "x", "X")
	if !strings.Contains(buf.String(), `mode: "a"`) {
		t.Errorf("a default that is not an option must fall back to the first option, got:\n%s", buf.String())
	}
}

func TestTypeFieldsTable_QualifiesConditionalRequirement(t *testing.T) {
	fields := []typeschema.TypeFieldSchema{
		{Name: "always", Type: "string", Required: true},
		{Name: "tokenName", Type: "string", Required: true, ShownWhen: map[string]any{
			"authMode":   "token",
			"tokenPlace": []any{"header", "query"},
		}},
	}
	var buf bytes.Buffer
	renderTypeFieldsTable(&buf, fields)
	got := buf.String()

	if !strings.Contains(got, "| `always` | `string` | yes |") {
		t.Errorf("unconditional field should read plain yes, got:\n%s", got)
	}
	want := "yes, when `authMode`=`token` and `tokenPlace`=`header` or `query`"
	if !strings.Contains(got, want) {
		t.Errorf("conditional field should read %q, got:\n%s", want, got)
	}
}
