// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package runas

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestEntrypointAccounts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		entrypointType string
		values         map[string]any
		want           Accounts
	}{
		{
			name:           "webhook without run as runs as the default account",
			entrypointType: "webhook",
			values:         map[string]any{"path": "/orders"},
			want:           Accounts{Active: []string{"system:default"}},
		},
		{
			name:           "webhook naming an account runs as it",
			entrypointType: "webhook",
			values:         map[string]any{"runAs": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "webhook naming channel-user runs as that service account, not the channel account",
			entrypointType: "webhook",
			values:         map[string]any{"runAs": "channel-user"},
			want:           Accounts{Named: []string{"system:channel-user"}, Active: []string{"system:channel-user"}},
		},
		{
			name:           "webhook keeps the spaces in run as, as its runtime does",
			entrypointType: "webhook",
			values:         map[string]any{"runAs": " billing-bot"},
			want:           Accounts{Named: []string{"system: billing-bot"}, Active: []string{"system: billing-bot"}},
		},
		{
			name:           "event mesh rules each run as their own account, the default when empty",
			entrypointType: "event_mesh",
			values: map[string]any{"event_rules": []any{
				map[string]any{"name": "orders", "runAs": "billing-bot"},
				map[string]any{"name": "refunds"},
				map[string]any{"name": "invoices", "runAs": "billing-bot"},
			}},
			want: Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot", "system:default"}},
		},
		{
			name:           "event mesh rule with a default identity names its account but never runs as it",
			entrypointType: "event_mesh",
			values: map[string]any{"event_rules": []any{
				map[string]any{"name": "orders", "defaultUserIdentity": "orders-feed", "runAs": "billing-bot"},
			}},
			want: Accounts{Named: []string{"system:billing-bot"}},
		},
		{
			name:           "event mesh rule with an identity expression names its account but never runs as it",
			entrypointType: "event_mesh",
			values: map[string]any{"event_rules": []any{
				map[string]any{"name": "orders", "userIdentityExpression": "input.user_properties.requester", "runAs": "billing-bot"},
			}},
			want: Accounts{Named: []string{"system:billing-bot"}},
		},
		{
			name:           "MCP with OAuth on names its account but never runs as it",
			entrypointType: "mcp",
			values:         map[string]any{"enableAuth": "true", "runAs": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}},
		},
		{
			name:           "MCP that does not switch OAuth on runs as its account, since the cluster may leave OAuth off",
			entrypointType: "mcp",
			values:         map[string]any{"runAs": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "MCP with OAuth off runs as its account",
			entrypointType: "mcp",
			values:         map[string]any{"enableAuth": false, "runAs": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "MCP over stdio runs as its account whatever OAuth says",
			entrypointType: "mcp",
			values:         map[string]any{"transport": "stdio", "enableAuth": "true", "runAs": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "MCP over stdio with OAuth on runs as its account despite a default identity it never deploys",
			entrypointType: "mcp",
			values:         map[string]any{"transport": "stdio", "enableAuth": "true", "defaultUserIdentity": "mcp-user", "runAs": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "MCP with OAuth off and a default identity names its account but never runs as it",
			entrypointType: "mcp",
			values:         map[string]any{"enableAuth": "false", "defaultUserIdentity": "mcp-user", "runAs": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}},
		},
		{
			name:           "Google Chat runs shared spaces as its account",
			entrypointType: "google_chat",
			values:         map[string]any{"run_as": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "Google Chat trims run as, as its runtime does",
			entrypointType: "google_chat",
			values:         map[string]any{"run_as": " billing-bot "},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "Google Chat keeping the real user in shared spaces names its account but never runs as it",
			entrypointType: "google_chat",
			values:         map[string]any{"use_user_identity_in_channels": true, "run_as": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}},
		},
		{
			name:           "Google Chat reads the real user flag as its runtime does, so 1 keeps the real user",
			entrypointType: "google_chat",
			values:         map[string]any{"use_user_identity_in_channels": "1", "run_as": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}},
		},
		{
			name:           "Teams channels run as the account",
			entrypointType: "teams",
			values:         map[string]any{"run_as": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "Teams reads the real user flag as its runtime does, so the string true keeps the real user",
			entrypointType: "teams",
			values:         map[string]any{"use_user_identity_in_channels": "true", "run_as": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}},
		},
		{
			name:           "Slack keeping the real user in channels names its account but never runs as it",
			entrypointType: "slack",
			values:         map[string]any{"use_user_identity_in_channels": true, "run_as": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}},
		},
		{
			name:           "Slack runs channels as its account despite the legacy user run as switch the platform never deploys",
			entrypointType: "slack",
			values:         map[string]any{"slack_user_run_as": false, "run_as": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "Slack saved without settings runs channels as the default account",
			entrypointType: "slack",
			want:           Accounts{Active: []string{"system:default"}},
		},
		{
			name:           "Slack naming the legacy channel user runs as the channel account",
			entrypointType: "slack",
			values:         map[string]any{"run_as": "channel-user"},
			want:           Accounts{Named: []string{"system:channel"}, Active: []string{"system:channel"}},
		},
		{
			name:           "WhatsApp without run as identifies senders itself",
			entrypointType: "whatsapp",
			values:         map[string]any{"sender_identity_mode": "idp_lookup"},
		},
		{
			name:           "WhatsApp with a blank sender mode runs as its account",
			entrypointType: "whatsapp",
			values:         map[string]any{"sender_identity_mode": "", "run_as": "billing-bot"},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "WhatsApp trims run as, as its runtime does",
			entrypointType: "whatsapp",
			values:         map[string]any{"run_as": " billing-bot "},
			want:           Accounts{Named: []string{"system:billing-bot"}, Active: []string{"system:billing-bot"}},
		},
		{
			name:           "an entrypoint type without run as never runs as an account",
			entrypointType: "email",
			values:         map[string]any{"run_as": "billing-bot"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := EntrypointAccounts(tc.entrypointType, tc.values)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("EntrypointAccounts(%q, %v) mismatch (-want +got):\n%s", tc.entrypointType, tc.values, diff)
			}
		})
	}
}

func TestAccountsAdded(t *testing.T) {
	t.Parallel()
	keepsRealUser := map[string]any{"use_user_identity_in_channels": true}
	cases := []struct {
		name   string
		before map[string]any
		after  map[string]any
		want   []string
	}{
		{
			name:   "naming an account while channels keep the real user adds it",
			before: keepsRealUser,
			after:  map[string]any{"use_user_identity_in_channels": true, "run_as": "billing-bot"},
			want:   []string{"system:billing-bot"},
		},
		{
			name:   "turning off the real user adds an account named while it was on",
			before: map[string]any{"use_user_identity_in_channels": true, "run_as": "billing-bot"},
			after:  map[string]any{"use_user_identity_in_channels": false, "run_as": "billing-bot"},
			want:   []string{"system:billing-bot"},
		},
		{
			name:   "clearing run as adds the default account the channels then run as",
			before: map[string]any{"run_as": "billing-bot"},
			after:  map[string]any{"run_as": ""},
			want:   []string{"system:default"},
		},
		{
			name:  "naming the default account the channels already run as adds nothing",
			after: map[string]any{"run_as": "default"},
		},
		{
			name:   "an edit that keeps the settings adds nothing",
			before: map[string]any{"use_user_identity_in_channels": true, "run_as": "billing-bot"},
			after:  map[string]any{"use_user_identity_in_channels": true, "run_as": "billing-bot", "default_agent_name": "Orders"},
		},
		{
			name:   "dropping a named account adds nothing",
			before: map[string]any{"use_user_identity_in_channels": true, "run_as": "billing-bot"},
			after:  keepsRealUser,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := EntrypointAccounts("slack", tc.after).Added(EntrypointAccounts("slack", tc.before))
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Added(%v -> %v) mismatch (-want +got):\n%s", tc.before, tc.after, diff)
			}
		})
	}
}

func TestExperimentAccount(t *testing.T) {
	t.Parallel()
	named, empty := "system:nightly-evals", ""
	cases := []struct {
		name  string
		runAs *string
		want  string
	}{
		{name: "unset runs as the eval account", runAs: nil, want: "system:eval"},
		{name: "empty runs as the eval account", runAs: &empty, want: "system:eval"},
		{name: "a named account runs as it", runAs: &named, want: "system:nightly-evals"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ExperimentAccount(tc.runAs); got != tc.want {
				t.Errorf("ExperimentAccount(%v) = %q, want %q", tc.runAs, got, tc.want)
			}
		})
	}
}
