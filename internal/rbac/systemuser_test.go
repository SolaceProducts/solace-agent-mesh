// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package rbac

import (
	"strings"
	"testing"
)

func TestSystemUserPrincipal(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"blank yields default", "", DefaultSystemUserSub},
		{"bare name is namespaced", "helpdesk", "system:helpdesk"},
		{"already prefixed is unchanged", "system:helpdesk", "system:helpdesk"},
		{"default sub is unchanged", DefaultSystemUserSub, DefaultSystemUserSub},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SystemUserPrincipal(tc.in); got != tc.want {
				t.Errorf("SystemUserPrincipal(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestIsSystemPrincipal(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"system:default", true},
		{"system:helpdesk", true},
		{"channel-user", false},
		{"alice@example.com", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsSystemPrincipal(tc.in); got != tc.want {
			t.Errorf("IsSystemPrincipal(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestIsNonDelegatablePrincipal(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{DefaultSystemUserSub, true},
		{"system:helpdesk", true},
		{"alice@example.com", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsNonDelegatablePrincipal(tc.in); got != tc.want {
			t.Errorf("IsNonDelegatablePrincipal(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestReservedSystemUserIDNamesOnlyTheSeededRows(t *testing.T) {
	for _, u := range ReservedSystemUsers() {
		if got := ReservedSystemUserID(u.Sub); got != u.ID {
			t.Errorf("ReservedSystemUserID(%q) = %q, want %q", u.Sub, got, u.ID)
		}
		if got := ReservedSystemUserID(SystemUserPrincipal(strings.TrimPrefix(u.Sub, SystemSubPrefix))); got != u.ID {
			t.Errorf("the run_as principal for %q maps to %q, want %q", u.Sub, got, u.ID)
		}
	}
	for _, principal := range []string{"system:qa-bot", "alice@example.com", ""} {
		if got := ReservedSystemUserID(principal); got != "" {
			t.Errorf("ReservedSystemUserID(%q) = %q, want none", principal, got)
		}
	}
}

func TestLiveAgentNamespace(t *testing.T) {
	principal := LiveAgentPrincipal(testLiveAgentID)
	if principal != "system:live-agent-"+testLiveAgentID {
		t.Fatalf("LiveAgentPrincipal = %q", principal)
	}
	if !IsLiveAgentPrincipal(principal) || !IsSystemPrincipal(principal) {
		t.Errorf("%q must be both a system and a Live Agent principal", principal)
	}
	for _, name := range []string{"system:live-agent-x", " System:Live-Agent-x", "SYSTEM:LIVE-AGENT-"} {
		if !ClaimsLiveAgentNamespace(name) {
			t.Errorf("ClaimsLiveAgentNamespace(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"system:live-agentx", "live-agent-x", "system:default"} {
		if ClaimsLiveAgentNamespace(name) {
			t.Errorf("ClaimsLiveAgentNamespace(%q) = true, want false", name)
		}
	}
	for _, tc := range []struct {
		got, want string
	}{
		{LiveAgentReadScope(testLiveAgentID), "live_agent:" + testLiveAgentID + ":read"},
		{LiveAgentUpdateScope(testLiveAgentID), "live_agent:" + testLiveAgentID + ":update"},
		{LiveAgentDeleteScope(testLiveAgentID), "live_agent:" + testLiveAgentID + ":delete"},
	} {
		if tc.got != tc.want {
			t.Errorf("instance scope = %q, want %q", tc.got, tc.want)
		}
	}
	if len(UnsatisfiedScopes([]string{ScopeLiveAgentRead}, []string{LiveAgentReadScope(testLiveAgentID)})) != 0 {
		t.Errorf("%s must cover %s", ScopeLiveAgentRead, LiveAgentReadScope(testLiveAgentID))
	}
}
