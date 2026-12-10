// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/str"
	"github.com/google/go-cmp/cmp"
)

const (
	toolChatAlias         = "fast"
	toolDecisionAlias     = "judge"
	toolUnconfiguredAlias = "draft"
)

type modelAliasPatchCase struct {
	name         string
	value        any
	wantRejected bool
	wantStored   any
}

var modelAliasPatchCases = []modelAliasPatchCase{
	{name: "chat model alias is stored", value: toolChatAlias, wantStored: toolChatAlias},
	{name: "null sets no override", value: nil, wantStored: nil},
	{name: "empty alias means the default", value: "", wantStored: ""},
	{name: "number is rejected", value: 42.0, wantRejected: true, wantStored: nil},
	{name: "alias with no model config is rejected", value: "no-such-model", wantRejected: true, wantStored: nil},
	{name: "decision model alias is rejected", value: toolDecisionAlias, wantRejected: true, wantStored: nil},
	{name: "model that is not configured is rejected", value: toolUnconfiguredAlias, wantRejected: true, wantStored: nil},
}

func seedToolModelAliases(t *testing.T, db *store.DB) {
	t.Helper()
	repo := store.NewModelConfigRepo(db)
	seedAPIKeyModel(t, repo, toolChatAlias, store.ModelTypeChat)
	seedAPIKeyModel(t, repo, toolDecisionAlias, store.ModelTypeDecision)
	unconfigured := &store.ModelConfiguration{
		Alias: toolUnconfiguredAlias, Provider: placeholderValue, ModelName: placeholderValue,
		ModelAuthType: authTypeAPIKey, ModelAuthConfig: "{}", ModelParams: "{}",
		ModelType: store.ModelTypeChat, CreatedBy: "tester", UpdatedBy: "tester",
	}
	if err := repo.Create(t.Context(), unconfigured); err != nil {
		t.Fatalf("seed unconfigured model: %v", err)
	}
}

func detailsOrNoneOnSuccess(t *testing.T, err error) map[string][]string {
	t.Helper()
	if err == nil {
		return nil
	}
	verr, ok := errors.AsType[*ValidationError](err)
	if !ok {
		t.Fatalf("error = %T %v, want nil or *ValidationError", err, err)
	}
	return verr.Details
}

func TestToolsetService_PatchConfig_ToolModelAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range modelAliasPatchCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newToolsetFixture(t)
			ctx := t.Context()
			seedToolModelAliases(t, f.db)
			p := seedReadyToolWithSchema(ctx, t, f, "pkg_model_alias", "do", cfgSchemaSecretRequired)

			_, err := f.svc.PatchConfig(ctx, p.ID, ToolsetConfigPatchRequest{
				Values: map[string]any{"do": map[string]any{str.ToolConfigModelAliasKey: tc.value}},
			}, "alice")

			details := detailsOrNoneOnSuccess(t, err)
			detailKey := "do." + str.ToolConfigModelAliasKey
			if gotRejected := len(details[detailKey]) > 0; gotRejected != tc.wantRejected {
				t.Errorf("rejected = %v, want %v (details %v)", gotRejected, tc.wantRejected, details)
			}
			resp, err := f.svc.GetConfig(ctx, p.ID)
			if err != nil {
				t.Fatalf("GetConfig: %v", err)
			}
			toolVals, _ := resp.Values["do"].(map[string]any)
			if got := toolVals[str.ToolConfigModelAliasKey]; got != tc.wantStored {
				t.Errorf("stored %s = %v, want %v", str.ToolConfigModelAliasKey, got, tc.wantStored)
			}
		})
	}
}

func TestSkillService_PatchConfig_ToolModelAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range modelAliasPatchCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSkillFixture(t)
			ctx := t.Context()
			seedToolModelAliases(t, f.db)
			id := f.seedReadySkill(ctx, t, "model_alias_skill", skillSchemaSecretRequired)

			_, err := f.svc.PatchConfig(ctx, id, SkillConfigPatchRequest{
				Values: map[string]map[string]any{"render": {str.ToolConfigModelAliasKey: tc.value}},
			}, "alice")

			details := detailsOrNoneOnSuccess(t, err)
			detailKey := "render." + str.ToolConfigModelAliasKey
			if gotRejected := len(details[detailKey]) > 0; gotRejected != tc.wantRejected {
				t.Errorf("rejected = %v, want %v (details %v)", gotRejected, tc.wantRejected, details)
			}
			resp, err := f.svc.GetConfig(ctx, id)
			if err != nil {
				t.Fatalf("GetConfig: %v", err)
			}
			if got := resp.Values["render"][str.ToolConfigModelAliasKey]; got != tc.wantStored {
				t.Errorf("stored %s = %v, want %v", str.ToolConfigModelAliasKey, got, tc.wantStored)
			}
		})
	}
}

func TestValidateToolsetBindingValues_ToolModelAlias(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		value        any
		wantRejected bool
	}{
		{name: "string alias is accepted", value: toolChatAlias},
		{name: "number is rejected", value: 42.0, wantRejected: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newToolsetFixture(t)
			ctx := t.Context()
			p := seedReadyToolWithSchema(ctx, t, f, "pkg_binding_alias", "do", cfgSchemaSecretRequired)

			err := validateToolsetBindingValues(ctx, "pkg_binding_alias", p.ID,
				map[string]any{"do": map[string]any{str.ToolConfigModelAliasKey: tc.value}}, f.repo, nil)

			details := detailsOrNoneOnSuccess(t, err)
			detailKey := "pkg_binding_alias.do." + str.ToolConfigModelAliasKey
			if gotRejected := len(details[detailKey]) > 0; gotRejected != tc.wantRejected {
				t.Errorf("rejected = %v, want %v (details %v)", gotRejected, tc.wantRejected, details)
			}
		})
	}
}

func TestBuildToolConfigForFile_ToolModelAlias(t *testing.T) {
	t.Parallel()
	withSchema := `[{"key":"timeout","type":"integer","default":30}]`
	tests := []struct {
		name         string
		configSchema *string
		configValues map[string]any
		want         map[string]any
	}{
		{
			name:         "alias is emitted beside schema fields",
			configSchema: &withSchema,
			configValues: map[string]any{str.ToolConfigModelAliasKey: toolChatAlias},
			want:         map[string]any{"timeout": 30.0, str.ToolConfigModelAliasKey: toolChatAlias},
		},
		{
			name:         "alias is emitted for a tool with no config schema",
			configSchema: nil,
			configValues: map[string]any{str.ToolConfigModelAliasKey: toolChatAlias},
			want:         map[string]any{str.ToolConfigModelAliasKey: toolChatAlias},
		},
		{
			name:         "null alias is not emitted",
			configSchema: &withSchema,
			configValues: map[string]any{str.ToolConfigModelAliasKey: nil},
			want:         map[string]any{"timeout": 30.0},
		},
		{
			name:         "blank alias is not emitted",
			configSchema: nil,
			configValues: map[string]any{str.ToolConfigModelAliasKey: ""},
			want:         nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := store.ToolPackageFile{ToolName: "do", ConfigSchema: tc.configSchema}
			got := buildToolConfigForFile(f, tc.configValues)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("tool_config mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildPerSkillToolConfigWithSchemaDefaults_ToolModelAlias(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		alias string
		want  map[string]map[string]any
	}{
		{
			name:  "alias is emitted beside schema defaults",
			alias: toolChatAlias,
			want: map[string]map[string]any{
				"render": {"timeout": 30, str.ToolConfigModelAliasKey: toolChatAlias},
				"sketch": {str.ToolConfigModelAliasKey: toolChatAlias},
			},
		},
		{
			name:  "blank alias is not emitted",
			alias: "",
			want:  map[string]map[string]any{"render": {"timeout": 30}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			info := SkillConfigInfo{
				SchemasByTool: map[string][]configSchemaField{
					"render": {{Key: "timeout", Type: "integer", Default: 30}},
					"sketch": {},
				},
				ConfigValues: map[string]map[string]any{
					"render": {str.ToolConfigModelAliasKey: tc.alias},
					"sketch": {str.ToolConfigModelAliasKey: tc.alias},
				},
			}
			if diff := cmp.Diff(tc.want, buildPerSkillToolConfigWithSchemaDefaults(info)); diff != "" {
				t.Errorf("tool_config mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

const (
	aliasToolset         = "pkg_agent_alias"
	aliasNoSchemaToolset = "pkg_plain_alias"
	aliasSkill           = "plotter"
)

type agentAliasFixture struct {
	svc     *AgentService
	tools   *store.ToolPackageRepo
	skills  *store.SkillRepo
	agents  *store.AgentRepo
	skillID string
}

func newAgentAliasFixture(t *testing.T) *agentAliasFixture {
	t.Helper()
	f := newToolsetFixture(t)
	ctx := t.Context()
	seedToolModelAliases(t, f.db)
	seedReadyToolWithSchema(ctx, t, f, aliasToolset, "do", cfgSchemaSecretRequired)
	seedReadyToolWithSchema(ctx, t, f, aliasNoSchemaToolset, "plain", `[]`)
	skills := store.NewSkillRepo(f.db)
	bt := `[{"tool_name":"render","config_schema":[{"key":"timeout","type":"integer"}]}]`
	sk := &store.Skill{Name: aliasSkill, Origin: "platform", DiscoveryStatus: "ready", BundledTools: &bt, CreatedBy: "test", UpdatedBy: "test"}
	if err := skills.Create(ctx, sk); err != nil {
		t.Fatalf("seed skill: %v", err)
	}
	agents := store.NewAgentRepo(f.db)
	modelSvc := NewModelConfigService(store.NewModelConfigRepo(f.db), slog.New(slog.DiscardHandler))
	svc := NewAgentService(agents, nil, nil, f.repo, nil, modelSvc, slog.New(slog.DiscardHandler))
	svc.WithSkillRepo(skills)
	return &agentAliasFixture{svc: svc, tools: f.repo, skills: skills, agents: agents, skillID: sk.ID}
}

type agentOverrideAliasCase struct {
	name            string
	toolset         string
	toolValues      map[string]any
	skillValues     map[string]any
	skillByIDOnly   bool
	wantDetailPaths []string
}

func (tc agentOverrideAliasCase) wantRejected() bool { return len(tc.wantDetailPaths) > 0 }

var agentOverrideAliasCases = []agentOverrideAliasCase{
	{name: "toolset override naming a chat model is saved", toolset: aliasToolset, toolValues: map[string]any{"_model_alias": toolChatAlias}},
	{name: "skill override naming a chat model is saved", skillValues: map[string]any{"_model_alias": toolChatAlias}},
	{name: "empty toolset override means the default", toolset: aliasToolset, toolValues: map[string]any{"_model_alias": ""}},
	{name: "empty skill override means the default", skillValues: map[string]any{"_model_alias": ""}},
	{name: "toolset override with no model config is rejected", toolset: aliasToolset, toolValues: map[string]any{"_model_alias": "no-such-model"}, wantDetailPaths: []string{"pkg_agent_alias.do._model_alias"}},
	{name: "toolset override naming a decision model is rejected", toolset: aliasToolset, toolValues: map[string]any{"_model_alias": toolDecisionAlias}, wantDetailPaths: []string{"pkg_agent_alias.do._model_alias"}},
	{name: "toolset override naming an unconfigured model is rejected", toolset: aliasToolset, toolValues: map[string]any{"_model_alias": toolUnconfiguredAlias}, wantDetailPaths: []string{"pkg_agent_alias.do._model_alias"}},
	{name: "number on a toolset that declares no settings is rejected", toolset: aliasNoSchemaToolset, toolValues: map[string]any{"_model_alias": 123.0}, wantDetailPaths: []string{"pkg_plain_alias.plain._model_alias"}},
	{name: "toolset alias and an unknown field are both reported", toolset: aliasToolset, toolValues: map[string]any{"_model_alias": "no-such-model", "not_a_field": "x"}, wantDetailPaths: []string{"pkg_agent_alias.do._model_alias", "pkg_agent_alias.do.not_a_field"}},
	{name: "skill override with no model config is rejected", skillValues: map[string]any{"_model_alias": "no-such-model"}, wantDetailPaths: []string{"plotter/render._model_alias"}},
	{name: "skill override naming a decision model is rejected", skillValues: map[string]any{"_model_alias": toolDecisionAlias}, wantDetailPaths: []string{"plotter/render._model_alias"}},
	{name: "number in a skill override is rejected", skillValues: map[string]any{"_model_alias": 42.0}, wantDetailPaths: []string{"plotter/render._model_alias"}},
	{name: "skill override sent by id only is reported under the skill name", skillValues: map[string]any{"_model_alias": "no-such-model"}, skillByIDOnly: true, wantDetailPaths: []string{"plotter/render._model_alias"}},
	{name: "skill alias and an unknown field are both reported", skillValues: map[string]any{"_model_alias": "no-such-model", "not_a_field": "x"}, wantDetailPaths: []string{"plotter/render._model_alias", "plotter/render.not_a_field"}},
}

func (f *agentAliasFixture) bindings(tc agentOverrideAliasCase) ([]ToolsetConfigBinding, []SkillConfigBinding) {
	var toolsets []ToolsetConfigBinding
	if tc.toolset != "" {
		tool := "do"
		if tc.toolset == aliasNoSchemaToolset {
			tool = "plain"
		}
		toolsets = []ToolsetConfigBinding{{ToolsetName: tc.toolset, ConfigValues: map[string]any{tool: tc.toolValues}}}
	}
	var skills []SkillConfigBinding
	if tc.skillValues != nil {
		b := SkillConfigBinding{SkillID: f.skillID, ConfigValues: map[string]map[string]any{"render": tc.skillValues}}
		if !tc.skillByIDOnly {
			b.SkillName = aliasSkill
		}
		skills = []SkillConfigBinding{b}
	}
	return toolsets, skills
}

func assertAliasOutcome(t *testing.T, err error, tc agentOverrideAliasCase) {
	t.Helper()
	if gotFailed := err != nil; gotFailed != tc.wantRejected() {
		t.Fatalf("error = %v, want failure %v", err, tc.wantRejected())
	}
	details := detailsOrNoneOnSuccess(t, err)
	for _, path := range tc.wantDetailPaths {
		if len(details[path]) == 0 {
			t.Errorf("no detail at %q; details %v", path, details)
		}
	}
}

func TestAgentService_Create_OverrideToolModelAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range agentOverrideAliasCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAgentAliasFixture(t)
			ctx := t.Context()
			toolsetConfigs, skillConfigs := f.bindings(tc)

			_, err := f.svc.Create(ctx, CreateAgentRequest{
				Name:           "alias-agent",
				Description:    "An agent that overrides a tool model",
				SystemPrompt:   "You are helpful.",
				Toolsets:       []string{aliasToolset, aliasNoSchemaToolset},
				ToolsetConfigs: toolsetConfigs,
				SkillIDs:       []string{f.skillID},
				SkillConfigs:   skillConfigs,
			}, "u")

			assertAliasOutcome(t, err, tc)
			stored, _, _, _, _, getErr := f.agents.GetByName(ctx, "alias-agent")
			if getErr != nil {
				t.Fatalf("GetByName: %v", getErr)
			}
			if gotStored := stored != nil; gotStored == tc.wantRejected() {
				t.Errorf("agent stored = %v after Create error %v", gotStored, err)
			}
		})
	}
}

type agentOverrideSnapshot struct {
	Description *string
	Toolsets    []store.AgentToolsetConfig
	Skills      []store.AgentSkillRow
}

func (f *agentAliasFixture) snapshot(t *testing.T, agentID string) agentOverrideSnapshot {
	t.Helper()
	ctx := t.Context()
	agent, _, _, _, _, err := f.agents.GetByID(ctx, agentID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	toolsets, err := f.tools.GetToolsetConfigsForAgent(ctx, agentID)
	if err != nil {
		t.Fatalf("GetToolsetConfigsForAgent: %v", err)
	}
	skills, err := f.skills.GetAgentSkillRowsForAgent(ctx, agentID)
	if err != nil {
		t.Fatalf("GetAgentSkillRowsForAgent: %v", err)
	}
	return agentOverrideSnapshot{Description: agent.Description, Toolsets: toolsets, Skills: skills}
}

func TestAgentService_Update_OverrideToolModelAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range agentOverrideAliasCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAgentAliasFixture(t)
			ctx := t.Context()
			created, err := f.svc.Create(ctx, CreateAgentRequest{
				Name:           "alias-agent",
				Description:    "before",
				SystemPrompt:   "You are helpful.",
				Toolsets:       []string{aliasToolset, aliasNoSchemaToolset},
				ToolsetConfigs: []ToolsetConfigBinding{{ToolsetName: aliasToolset, ConfigValues: map[string]any{"do": map[string]any{"_model_alias": toolChatAlias}}}},
				SkillIDs:       []string{f.skillID},
				SkillConfigs:   []SkillConfigBinding{{SkillID: f.skillID, SkillName: aliasSkill, ConfigValues: map[string]map[string]any{"render": {"_model_alias": toolChatAlias}}}},
			}, "u")
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			before := f.snapshot(t, created.ID)
			toolsetConfigs, skillConfigs := f.bindings(tc)
			skillIDs := []string{f.skillID}

			_, err = f.svc.Update(ctx, created.ID, UpdateAgentRequest{
				Name:           "alias-agent",
				Description:    "after",
				SystemPrompt:   "You are helpful.",
				Toolsets:       []string{aliasToolset, aliasNoSchemaToolset},
				ToolsetConfigs: toolsetConfigs,
				SkillIDs:       &skillIDs,
				SkillConfigs:   skillConfigs,
			}, "u")

			assertAliasOutcome(t, err, tc)
			if !tc.wantRejected() {
				return
			}
			if diff := cmp.Diff(before, f.snapshot(t, created.ID)); diff != "" {
				t.Errorf("rejected Update changed the agent (-before +after):\n%s", diff)
			}
		})
	}
}

type storedAliasPatchCase struct {
	name      string
	patch     map[string]any
	wantAlias any
}

var storedAliasPatchCases = []storedAliasPatchCase{
	{name: "null clears a stored alias", patch: map[string]any{str.ToolConfigModelAliasKey: nil}, wantAlias: nil},
	{name: "patching another field keeps a stored alias", patch: map[string]any{"model_id": "gpt-5"}, wantAlias: toolChatAlias},
}

func TestToolsetService_PatchConfig_StoredToolModelAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range storedAliasPatchCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newToolsetFixture(t)
			ctx := t.Context()
			seedToolModelAliases(t, f.db)
			p := seedReadyToolWithSchema(ctx, t, f, "pkg_stored_alias", "do", cfgSchemaSecretRequired)
			if _, err := f.svc.PatchConfig(ctx, p.ID, ToolsetConfigPatchRequest{
				Values: map[string]any{"do": map[string]any{str.ToolConfigModelAliasKey: toolChatAlias}},
			}, "alice"); err != nil {
				t.Fatalf("store alias: %v", err)
			}

			if _, err := f.svc.PatchConfig(ctx, p.ID, ToolsetConfigPatchRequest{Values: map[string]any{"do": tc.patch}}, "alice"); err != nil {
				t.Fatalf("second patch: %v", err)
			}

			resp, err := f.svc.GetConfig(ctx, p.ID)
			if err != nil {
				t.Fatalf("GetConfig: %v", err)
			}
			toolVals, _ := resp.Values["do"].(map[string]any)
			if got := toolVals[str.ToolConfigModelAliasKey]; got != tc.wantAlias {
				t.Errorf("stored alias = %v, want %v", got, tc.wantAlias)
			}
		})
	}
}

func TestSkillService_PatchConfig_StoredToolModelAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range storedAliasPatchCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSkillFixture(t)
			ctx := t.Context()
			seedToolModelAliases(t, f.db)
			id := f.seedReadySkill(ctx, t, "stored_alias_skill", skillSchemaSecretRequired)
			if _, err := f.svc.PatchConfig(ctx, id, SkillConfigPatchRequest{
				Values: map[string]map[string]any{"render": {str.ToolConfigModelAliasKey: toolChatAlias}},
			}, "alice"); err != nil {
				t.Fatalf("store alias: %v", err)
			}

			if _, err := f.svc.PatchConfig(ctx, id, SkillConfigPatchRequest{Values: map[string]map[string]any{"render": tc.patch}}, "alice"); err != nil {
				t.Fatalf("second patch: %v", err)
			}

			resp, err := f.svc.GetConfig(ctx, id)
			if err != nil {
				t.Fatalf("GetConfig: %v", err)
			}
			if got := resp.Values["render"][str.ToolConfigModelAliasKey]; got != tc.wantAlias {
				t.Errorf("stored alias = %v, want %v", got, tc.wantAlias)
			}
		})
	}
}

const skillSchemaWithPlainTool = `[{"tool_name":"render","config_schema":[{"key":"timeout","type":"integer"}]},{"tool_name":"plain"}]`

type noSettingsToolCase struct {
	name         string
	key          string
	wantRejected bool
	wantStored   any
}

var noSettingsToolCases = []noSettingsToolCase{
	{name: "model alias is stored", key: str.ToolConfigModelAliasKey, wantStored: toolChatAlias},
	{name: "any other key is rejected", key: "not_a_field", wantRejected: true, wantStored: nil},
}

func TestToolsetService_PatchConfig_ToolWithNoSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range noSettingsToolCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newToolsetFixture(t)
			ctx := t.Context()
			seedToolModelAliases(t, f.db)
			p := seedReadyToolWithSchema(ctx, t, f, "pkg_plain", "plain", `[]`)

			_, err := f.svc.PatchConfig(ctx, p.ID, ToolsetConfigPatchRequest{
				Values: map[string]any{"plain": map[string]any{tc.key: toolChatAlias}},
			}, "alice")

			details := detailsOrNoneOnSuccess(t, err)
			if gotRejected := len(details["plain."+tc.key]) > 0; gotRejected != tc.wantRejected {
				t.Errorf("rejected = %v, want %v (details %v)", gotRejected, tc.wantRejected, details)
			}
			resp, err := f.svc.GetConfig(ctx, p.ID)
			if err != nil {
				t.Fatalf("GetConfig: %v", err)
			}
			toolVals, _ := resp.Values["plain"].(map[string]any)
			if got := toolVals[tc.key]; got != tc.wantStored {
				t.Errorf("stored %s = %v, want %v", tc.key, got, tc.wantStored)
			}
		})
	}
}

func TestSkillService_PatchConfig_ToolWithNoSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range noSettingsToolCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSkillFixture(t)
			ctx := t.Context()
			seedToolModelAliases(t, f.db)
			id := f.seedReadySkill(ctx, t, "plain_skill", skillSchemaWithPlainTool)

			_, err := f.svc.PatchConfig(ctx, id, SkillConfigPatchRequest{
				Values: map[string]map[string]any{"plain": {tc.key: toolChatAlias}},
			}, "alice")

			details := detailsOrNoneOnSuccess(t, err)
			if gotRejected := len(details["plain."+tc.key]) > 0; gotRejected != tc.wantRejected {
				t.Errorf("rejected = %v, want %v (details %v)", gotRejected, tc.wantRejected, details)
			}
			resp, err := f.svc.GetConfig(ctx, id)
			if err != nil {
				t.Fatalf("GetConfig: %v", err)
			}
			if got := resp.Values["plain"][tc.key]; got != tc.wantStored {
				t.Errorf("stored %s = %v, want %v", tc.key, got, tc.wantStored)
			}
		})
	}
}

func TestValidateToolsetBindingValues_ToolWithNoSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range noSettingsToolCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newToolsetFixture(t)
			ctx := t.Context()
			p := seedReadyToolWithSchema(ctx, t, f, "pkg_mixed", "do", cfgSchemaSecretRequired)
			params, noSchema := `{"type":"object"}`, `[]`
			announceCurrent(ctx, t, f.svc, f.repo, "pkg_mixed__plain", "desc", ToolInitMeta{Params: &params, ConfigSchema: &noSchema})

			err := validateToolsetBindingValues(ctx, "pkg_mixed", p.ID,
				map[string]any{"plain": map[string]any{tc.key: toolChatAlias}}, f.repo, nil)

			details := detailsOrNoneOnSuccess(t, err)
			if gotRejected := len(details["pkg_mixed.plain."+tc.key]) > 0; gotRejected != tc.wantRejected {
				t.Errorf("rejected = %v, want %v (details %v)", gotRejected, tc.wantRejected, details)
			}
			if gotFailed := err != nil; gotFailed != tc.wantRejected {
				t.Errorf("error = %v, want failure %v", err, tc.wantRejected)
			}
		})
	}
}

func TestBuildAgentSkillRows_ToolWithNoSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range noSettingsToolCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAgentSkillBindingsFixture(t)
			ctx := t.Context()
			bt := skillSchemaWithPlainTool
			sk := &store.Skill{Name: "plain_skill", Origin: "platform", DiscoveryStatus: "ready", BundledTools: &bt, CreatedBy: "test", UpdatedBy: "test"}
			if err := f.skillRepo.Create(ctx, sk); err != nil {
				t.Fatalf("seed skill: %v", err)
			}

			rows, err := buildAgentSkillRows(ctx, f.agentID, []string{sk.ID}, []SkillConfigBinding{{
				SkillID:      sk.ID,
				ConfigValues: map[string]map[string]any{"plain": {tc.key: toolChatAlias}},
			}}, f.skillRepo, nil)

			details := detailsOrNoneOnSuccess(t, err)
			if gotRejected := len(details["plain_skill/plain."+tc.key]) > 0; gotRejected != tc.wantRejected {
				t.Errorf("rejected = %v, want %v (details %v)", gotRejected, tc.wantRejected, details)
			}
			var stored map[string]map[string]any
			if len(rows) == 1 && rows[0].ConfigValues != nil {
				if err := json.Unmarshal([]byte(*rows[0].ConfigValues), &stored); err != nil {
					t.Fatalf("decode row config: %v", err)
				}
			}
			if got := stored["plain"][tc.key]; got != tc.wantStored {
				t.Errorf("row %s = %v, want %v", tc.key, got, tc.wantStored)
			}
		})
	}
}

func TestResolveAttachedSkillConfigs_ToolWithNoSettingsKeepsModelAlias(t *testing.T) {
	t.Parallel()
	db := testOpenDB(t)
	ctx := t.Context()
	repo := store.NewSkillRepo(db)
	bt := skillSchemaWithPlainTool
	sk := &store.Skill{Name: "plain_skill", Origin: "platform", DiscoveryStatus: "ready", BundledTools: &bt, CreatedBy: "u", UpdatedBy: "u"}
	if err := repo.Create(ctx, sk); err != nil {
		t.Fatalf("seed skill: %v", err)
	}
	skillVals := `{"plain":{"_model_alias":"fast"}}`
	if err := repo.SetSkillConfig(ctx, sk.ID, &skillVals, "operator"); err != nil {
		t.Fatalf("set skill config: %v", err)
	}

	resolved, err := resolveAttachedSkillConfigs(ctx, "a0000000-0000-0000-0000-000000000011", []string{sk.ID}, repo, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("resolveAttachedSkillConfigs: %v", err)
	}

	want := map[string]map[string]any{"plain": {str.ToolConfigModelAliasKey: toolChatAlias}}
	if diff := cmp.Diff(want, buildPerSkillToolConfigWithSchemaDefaults(resolved["plain_skill"])); diff != "" {
		t.Errorf("deployed tool_config mismatch (-want +got):\n%s", diff)
	}
}
