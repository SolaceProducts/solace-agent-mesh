// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func TestModelConfigService_WarnsOnceAboutSettingsAgentsDoNotReceive(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := store.NewModelConfigRepo(testOpenDB(t))
	var logs bytes.Buffer
	svc := NewModelConfigService(repo, slog.New(slog.NewJSONHandler(&logs, nil)))

	apiBase := "https://api.example.com/v1"
	saved := func(alias, authConfig, modelParams string) *store.ModelConfiguration {
		mc := &store.ModelConfiguration{
			Alias: alias, Provider: "openai", ModelName: "gpt-4o", APIBase: &apiBase,
			ModelAuthType: "apikey", ModelAuthConfig: authConfig, ModelParams: modelParams,
		}
		if err := repo.Create(ctx, mc); err != nil {
			t.Fatalf("save %s: %v", alias, err)
		}
		return mc
	}
	ignoring := saved("ignores-settings",
		`{"type":"apikey","api_key":"saved-key","api_key_file":"/etc/secrets/openai-key"}`,
		`{"endpoints":{"runtime":"env.SECRET_VARIABLE_NAME"}}`)
	saved("reads-nothing", `{"type":"apikey","api_key":"saved-key"}`, `{}`)

	for range 3 {
		if _, err := svc.ListAllRawDualKey(ctx); err != nil {
			t.Fatalf("list runtime configs: %v", err)
		}
	}
	if _, err := svc.GetByIDRaw(ctx, ignoring.ID); err != nil {
		t.Fatalf("read runtime config: %v", err)
	}

	warnings := logLinesWithMessage(t, &logs, msgModelSettingsIgnored)
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings about ignored settings, want one for the one model that has them: %s", len(warnings), logs.String())
	}
	warning := warnings[0]
	if warning["level"] != "WARN" || warning["modelID"] != ignoring.ID || warning["alias"] != "ignores-settings" {
		t.Errorf("warning = %v, want a WARN naming model %s", warning, ignoring.ID)
	}
	settings, _ := warning["settings"].([]any)
	if !slices.Equal(settings, []any{"authConfig.api_key_file", "modelParams.endpoints.runtime"}) {
		t.Errorf("settings = %v, want the two that are ignored", settings)
	}
	for _, value := range []string{"/etc/secrets/openai-key", "SECRET_VARIABLE_NAME"} {
		if strings.Contains(logs.String(), value) {
			t.Errorf("the log carries the setting's value %q", value)
		}
	}
}

func TestModelConfigService_WarnsWhenSavingRemovesSettings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := store.NewModelConfigRepo(testOpenDB(t))
	var logs bytes.Buffer
	svc := NewModelConfigService(repo, slog.New(slog.NewJSONHandler(&logs, nil)))
	apiBase := "https://api.example.com/v1"
	mc := &store.ModelConfiguration{
		Alias: "only-a-file", Provider: "openai", ModelName: "gpt-4o", APIBase: &apiBase, ModelAuthType: "apikey",
		ModelAuthConfig: `{"type":"apikey","api_key_file":"/etc/secrets/openai-key"}`, ModelParams: `{}`,
	}
	if err := repo.Create(ctx, mc); err != nil {
		t.Fatalf("save: %v", err)
	}

	if _, err := svc.Update(ctx, mc.ID, &UpdateModelConfigRequest{Description: new("renamed")}, "admin"); err != nil {
		t.Fatalf("update: %v", err)
	}

	warnings := logLinesWithMessage(t, &logs, msgModelSettingsRemoved)
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings about removed settings, want one: %s", len(warnings), logs.String())
	}
	if warnings[0]["level"] != "WARN" || warnings[0]["modelID"] != mc.ID {
		t.Errorf("warning = %v, want a WARN naming model %s", warnings[0], mc.ID)
	}
	if settings, _ := warnings[0]["settings"].([]any); !slices.Equal(settings, []any{"authConfig.api_key_file"}) {
		t.Errorf("settings = %v, want the one removed", settings)
	}
	if strings.Contains(logs.String(), "/etc/secrets/openai-key") {
		t.Error("the log carries the setting's value")
	}
}

func logLinesWithMessage(t *testing.T, logs *bytes.Buffer, message string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(logs.Bytes()))
	for scanner.Scan() {
		var line map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			t.Fatalf("log line is not JSON: %s", scanner.Text())
		}
		if line["msg"] == message {
			lines = append(lines, line)
		}
	}
	return lines
}
