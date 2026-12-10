// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"slices"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func TestSkillService_PartialInitSetsTheStatusAsACompleteOneDoes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name            string
		discoveryFailed bool
	}{
		{name: "partial", discoveryFailed: true},
		{name: "complete", discoveryFailed: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSkillOutboxFixture(t)
			ctx := context.Background()
			sk := &store.Skill{Name: "initskill", Origin: "platform", DiscoveryStatus: "pending", CreatedBy: "u", UpdatedBy: "u"}
			if err := f.repo.Create(ctx, sk); err != nil {
				t.Fatalf("Create: %v", err)
			}

			initCurrentSkill(ctx, t, f.svc, remotetool.SkillInitParams{
				SkillName:       "initskill",
				Description:     "a skill with one bundled tool",
				DiscoveryFailed: tc.discoveryFailed,
				BundledTools:    []remotetool.SkillBundledTool{{ToolName: "initskill__greet", Description: "greets"}},
			})

			got, err := f.repo.GetByID(ctx, sk.ID)
			if err != nil {
				t.Fatalf("GetByID: %v", err)
			}
			if got.DiscoveryStatus != "ready" {
				t.Errorf("status after the first %s announcement of the current upload = %q, want ready", tc.name, got.DiscoveryStatus)
			}
		})
	}
}

func TestSkillService_TwoSTRsThatDisagreeOnABundledToolKeepTheSkillReady(t *testing.T) {
	t.Parallel()
	f := newSkillOutboxFixture(t)
	ctx := context.Background()
	sk := &store.Skill{Name: "splitskill", Origin: "platform", DiscoveryStatus: "pending", CreatedBy: "u", UpdatedBy: "u"}
	if err := f.repo.Create(ctx, sk); err != nil {
		t.Fatalf("Create: %v", err)
	}
	greet := remotetool.SkillBundledTool{ToolName: "splitskill__greet", Description: "greets"}
	wave := remotetool.SkillBundledTool{ToolName: "splitskill__wave", Description: "waves"}

	var statuses []string
	for range 3 {
		initCurrentSkill(ctx, t, f.svc, remotetool.SkillInitParams{
			SkillName: "splitskill", Description: "two tools", DiscoveryFailed: true,
			BundledTools: []remotetool.SkillBundledTool{greet},
		})
		f.svc.HandleToolFailed(ctx, "splitskill", "splitskill__wave", "binary cannot run on this host")
		initCurrentSkill(ctx, t, f.svc, remotetool.SkillInitParams{
			SkillName: "splitskill", Description: "two tools",
			BundledTools: []remotetool.SkillBundledTool{greet, wave},
		})
		got, err := f.repo.GetByID(ctx, sk.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		statuses = append(statuses, got.DiscoveryStatus)
	}

	if want := []string{"ready", "ready", "ready"}; !slices.Equal(statuses, want) {
		t.Errorf("status after each round = %v, want %v", statuses, want)
	}
	if got := len(f.unpublished(ctx, t)); got != 2 {
		t.Errorf("skill.updated rows = %d, want 2 (the first partial and the first complete announcement)", got)
	}
}
