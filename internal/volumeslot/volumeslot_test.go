// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volumeslot

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParse_ReportsEveryBrokenRuleWithItsSlotAndField(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		raw  []any
		want []Problem
	}{
		{
			name: "valid slots of each provision",
			raw: []any{
				map[string]any{"name": "fixed", "provision": "static", "volume_id": "vol-1"},
				map[string]any{"name": "scratch", "provision": "auto_create", "ttl": "24h"},
				map[string]any{"name": "picked", "provision": "prompt_user"},
				map[string]any{"name": "run", "provision": "auto_create", "ttl": "24h", "lifetime": "run"},
			},
		},
		{
			name: "missing name",
			raw:  []any{map[string]any{"provision": "prompt_user"}},
			want: []Problem{{Index: 0, Field: FieldName, Message: "required"}},
		},
		{
			name: "duplicate name",
			raw: []any{
				map[string]any{"name": "data", "provision": "prompt_user"},
				map[string]any{"name": "data", "provision": "prompt_user"},
			},
			want: []Problem{{Index: 1, Slot: "data", Field: FieldName, Message: `duplicate slot name "data"`}},
		},
		{
			name: "static without volume id",
			raw:  []any{map[string]any{"name": "data", "provision": "static"}},
			want: []Problem{{Index: 0, Slot: "data", Field: FieldVolumeID, Message: "required when provision is static"}},
		},
		{
			name: "auto_create without ttl",
			raw:  []any{map[string]any{"name": "data", "provision": "auto_create"}},
			want: []Problem{{Index: 0, Slot: "data", Field: FieldTTL, Message: "required when provision is auto_create"}},
		},
		{
			name: "auto_create with a ttl that is not a duration",
			raw:  []any{map[string]any{"name": "data", "provision": "auto_create", "ttl": "abc"}},
			want: []Problem{{Index: 0, Slot: "data", Field: FieldTTL, Message: `"abc" is not a duration such as 24h or 30m`}},
		},
		{
			name: "unknown provision",
			raw:  []any{map[string]any{"name": "data", "provision": "foo"}},
			want: []Problem{{Index: 0, Slot: "data", Field: FieldProvision, Message: `unknown provision "foo"; use static, auto_create or prompt_user`}},
		},
		{
			name: "run lifetime on a static slot",
			raw:  []any{map[string]any{"name": "ws", "provision": "static", "volume_id": "vol-1", "lifetime": "run"}},
			want: []Problem{{Index: 0, Slot: "ws", Field: FieldLifetime, Message: `run needs provision auto_create, not "static"`}},
		},
		{
			name: "unknown lifetime",
			raw:  []any{map[string]any{"name": "ws", "provision": "auto_create", "ttl": "24h", "lifetime": "chat"}},
			want: []Problem{{Index: 0, Slot: "ws", Field: FieldLifetime, Message: `unknown lifetime "chat"; use run or leave it out`}},
		},
		{
			name: "index counts entries that are not objects",
			raw:  []any{"not-a-slot", map[string]any{"name": "data"}},
			want: []Problem{{Index: 1, Slot: "data", Field: FieldProvision, Message: `unknown provision ""; use static, auto_create or prompt_user`}},
		},
		{
			name: "several broken slots",
			raw: []any{
				map[string]any{"provision": "foo"},
				map[string]any{"name": "b", "provision": "auto_create", "ttl": "abc"},
			},
			want: []Problem{
				{Index: 0, Field: FieldName, Message: "required"},
				{Index: 0, Field: FieldProvision, Message: `unknown provision "foo"; use static, auto_create or prompt_user`},
				{Index: 1, Slot: "b", Field: FieldTTL, Message: `"abc" is not a duration such as 24h or 30m`},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, got := Parse(tc.raw)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Parse problems (-want +got):\n%s", diff)
			}
		})
	}
}

func TestParse_ReadsEverySlotField(t *testing.T) {
	t.Parallel()
	raw := []any{map[string]any{
		"name":           "data",
		"provision":      "auto_create",
		"volume_id":      "vol-1",
		"ttl":            "1h",
		"lifetime":       "run",
		"description":    "Shared data",
		"prompt_message": "Pick a volume",
		"allow_exec":     true,
	}}

	got, problems := Parse(raw)

	want := []Slot{{
		Name: "data", Provision: "auto_create", VolumeID: "vol-1", TTL: "1h", Lifetime: "run",
		Description: "Shared data", PromptMessage: "Pick a volume", AllowExec: true,
	}}
	if diff := cmp.Diff(want, got); diff != "" || problems != nil {
		t.Errorf("Parse = %v (problems %v); slots -want +got:\n%s", got, problems, diff)
	}
}
