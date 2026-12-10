// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const retiredToolAlias = "retired"

type toolAliasRefsFixture struct {
	db       *store.DB
	agents   *store.AgentRepo
	tools    *store.ToolPackageRepo
	skills   *store.SkillRepo
	models   *store.ModelConfigRepo
	packages map[string]string
	skillIDs map[string]string
}

func newToolAliasRefsFixture(t *testing.T) *toolAliasRefsFixture {
	t.Helper()
	db := testOpenDB(t)
	return &toolAliasRefsFixture{
		db:       db,
		agents:   store.NewAgentRepo(db),
		tools:    store.NewToolPackageRepo(db),
		skills:   store.NewSkillRepo(db),
		models:   store.NewModelConfigRepo(db),
		packages: map[string]string{},
		skillIDs: map[string]string{},
	}
}

func (f *toolAliasRefsFixture) toolset(t *testing.T, name, sharedConfig string) {
	t.Helper()
	ctx := t.Context()
	pkg := &store.ToolPackage{Name: name, DiscoveryStatus: "ready", CreatedBy: "test", UpdatedBy: "test"}
	if err := f.tools.Create(ctx, pkg); err != nil {
		t.Fatalf("create toolset %q: %v", name, err)
	}
	f.packages[name] = pkg.ID
	if sharedConfig != "" {
		if err := f.tools.SetToolsetConfig(ctx, pkg.ID, &sharedConfig, "test"); err != nil {
			t.Fatalf("set toolset config: %v", err)
		}
	}
}

func (f *toolAliasRefsFixture) skill(t *testing.T, name, sharedConfig string) {
	t.Helper()
	ctx := t.Context()
	bt := `[{"tool_name":"render"}]`
	sk := &store.Skill{Name: name, Origin: "platform", DiscoveryStatus: "ready", BundledTools: &bt, CreatedBy: "test", UpdatedBy: "test"}
	if err := f.skills.Create(ctx, sk); err != nil {
		t.Fatalf("create skill %q: %v", name, err)
	}
	f.skillIDs[name] = sk.ID
	if sharedConfig != "" {
		if err := f.skills.SetSkillConfig(ctx, sk.ID, &sharedConfig, "test"); err != nil {
			t.Fatalf("set skill config: %v", err)
		}
	}
}

type agentToolBinding struct {
	toolset  string
	skill    string
	override string
	excluded string
}

func (f *toolAliasRefsFixture) agent(t *testing.T, name string, bindings ...agentToolBinding) {
	t.Helper()
	ctx := t.Context()
	provider := "other"
	var toolsets []string
	exclusions := map[string]string{}
	for _, b := range bindings {
		if b.toolset != "" {
			toolsets = append(toolsets, b.toolset)
		}
		if b.excluded != "" {
			exclusions[b.toolset] = b.excluded
		}
	}
	agentID := createTestAgent(t, f.agents, name, AgentTypeStandard, &provider)
	if len(toolsets) > 0 {
		if err := f.agents.Update(ctx, storedAgent(t, f.agents, agentID), toolsets, nil, nil, nil, exclusions); err != nil {
			t.Fatalf("bind toolsets: %v", err)
		}
	}
	var toolsetConfigs []store.AgentToolsetConfig
	var skillRows []store.AgentSkillRow
	for _, b := range bindings {
		var vals *string
		if b.override != "" {
			vals = &b.override
		}
		if b.toolset != "" && vals != nil {
			toolsetConfigs = append(toolsetConfigs, store.AgentToolsetConfig{AgentID: agentID, PackageID: f.packages[b.toolset], ConfigValues: vals})
		}
		if b.skill != "" {
			skillRows = append(skillRows, store.AgentSkillRow{AgentID: agentID, SkillID: f.skillIDs[b.skill], ConfigValues: vals})
		}
	}
	if err := f.tools.SetToolsetConfigsForAgent(ctx, agentID, toolsetConfigs); err != nil {
		t.Fatalf("set agent toolset configs: %v", err)
	}
	if err := f.skills.SetAgentSkillsWithConfigs(ctx, agentID, skillRows); err != nil {
		t.Fatalf("set agent skills: %v", err)
	}
}

func storedAgent(t *testing.T, repo *store.AgentRepo, id string) *store.Agent {
	t.Helper()
	agent, _, _, _, _, err := repo.GetByID(t.Context(), id)
	if err != nil || agent == nil {
		t.Fatalf("get agent %s: %v", id, err)
	}
	return agent
}

func seedToolAliasUsers(t *testing.T) *toolAliasRefsFixture {
	t.Helper()
	f := newToolAliasRefsFixture(t)
	f.toolset(t, "ledger", `{"summarize":{"_model_alias":"retired"},"lookup":{"region":"us"}}`)
	f.toolset(t, "plain", "")
	f.skill(t, "plotter", `{"render":{"_model_alias":"retired"}}`)
	f.skill(t, "sketcher", "")
	f.agent(t, "inherits-toolset", agentToolBinding{toolset: "ledger"})
	f.agent(t, "masks-with-another-model", agentToolBinding{toolset: "ledger", override: `{"summarize":{"_model_alias":"fast"}}`})
	f.agent(t, "masks-with-the-default", agentToolBinding{toolset: "ledger", override: `{"summarize":{"_model_alias":""}}`})
	f.agent(t, "keeps-toolset-model", agentToolBinding{toolset: "ledger", override: `{"summarize":{"region":"eu"}}`})
	f.agent(t, "clears-the-toolset-model", agentToolBinding{toolset: "ledger", override: `{"summarize":{"_model_alias":null}}`})
	f.agent(t, "excludes-the-tool", agentToolBinding{toolset: "ledger", excluded: `["summarize"]`})
	f.agent(t, "excludes-another-tool", agentToolBinding{toolset: "ledger", excluded: `["lookup"]`})
	f.agent(t, "overrides-an-excluded-tool", agentToolBinding{toolset: "plain", override: `{"lookup":{"_model_alias":"retired"}}`, excluded: `["lookup"]`})
	f.agent(t, "overrides-toolset", agentToolBinding{toolset: "plain", override: `{"lookup":{"_model_alias":"retired"}}`})
	f.agent(t, "inherits-skill", agentToolBinding{skill: "plotter"})
	f.agent(t, "overrides-skill", agentToolBinding{skill: "sketcher", override: `{"render":{"_model_alias":"retired"}}`})
	f.agent(t, "unrelated", agentToolBinding{toolset: "plain"})
	return f
}

func TestModelDependents_IncludeAgentsWhoseToolsUseTheModel(t *testing.T) {
	t.Parallel()
	f := seedToolAliasUsers(t)
	h := NewModelDependentsHandler(f.agents, nil, nil, f.models, nil, slog.New(slog.DiscardHandler))

	deps, err := h.GetDependents(t.Context(), retiredToolAlias)
	if err != nil {
		t.Fatalf("GetDependents: %v", err)
	}

	var got []string
	for _, d := range deps {
		got = append(got, d.Name)
	}
	slices.Sort(got)
	want := []string{"excludes-another-tool", "inherits-skill", "inherits-toolset", "keeps-toolset-model", "overrides-skill", "overrides-toolset"}
	if !slices.Equal(got, want) {
		t.Errorf("dependents = %v, want %v", got, want)
	}
}

func TestModelRename_RefusedWhileToolsUseTheModel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name              string
		toolsNameTheModel bool
		newAlias          string
		wantConflict      []string
	}{
		{
			name:              "toolset, skill and agent overrides naming the model block the rename",
			toolsNameTheModel: true,
			newAlias:          "renamed",
			wantConflict: []string{
				`toolset "ledger"`, `skill "plotter"`,
				`agent "overrides-skill"`, `agent "overrides-toolset"`,
			},
		},
		{name: "a model tools use can still be edited when the alias is unchanged", toolsNameTheModel: true, newAlias: retiredToolAlias},
		{name: "a rename goes through when no tool names the model", newAlias: "renamed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := seedToolAliasUsers(t)
			if !tc.toolsNameTheModel {
				f = newToolAliasRefsFixture(t)
				f.toolset(t, "ledger", `{"summarize":{"_model_alias":"fast"}}`)
			}
			seedAPIKeyModel(t, f.models, retiredToolAlias, store.ModelTypeChat)
			mc, err := f.models.GetByAlias(t.Context(), retiredToolAlias)
			if err != nil || mc == nil {
				t.Fatalf("get seeded model: %v", err)
			}
			svc := NewModelConfigService(f.models, slog.New(slog.DiscardHandler))
			description := "edited"

			_, err = svc.Update(t.Context(), mc.ID, &UpdateModelConfigRequest{Alias: &tc.newAlias, Description: &description}, "test")

			stored, getErr := f.models.GetByID(t.Context(), mc.ID)
			if getErr != nil || stored == nil {
				t.Fatalf("get model after update: %v", getErr)
			}
			if len(tc.wantConflict) == 0 {
				if err != nil {
					t.Fatalf("update error = %v, want none", err)
				}
				if stored.Alias != tc.newAlias || stored.Description == nil || *stored.Description != description {
					t.Errorf("stored alias %q, description %v; want %q, %q", stored.Alias, stored.Description, tc.newAlias, description)
				}
				return
			}
			conflict, ok := errors.AsType[*ConflictError](err)
			if !ok {
				t.Fatalf("rename error = %v, want *ConflictError", err)
			}
			for _, want := range tc.wantConflict {
				if !strings.Contains(conflict.Message, want) {
					t.Errorf("conflict %q does not name %s", conflict.Message, want)
				}
			}
			for _, notUsing := range []string{"inherits", "excluded", "clears"} {
				if strings.Contains(conflict.Message, notUsing) {
					t.Errorf("conflict %q names an agent matching %q, which does not override a used tool with the model", conflict.Message, notUsing)
				}
			}
			if stored.Alias != retiredToolAlias {
				t.Errorf("stored alias = %q after a refused rename, want %q", stored.Alias, retiredToolAlias)
			}
		})
	}
}
