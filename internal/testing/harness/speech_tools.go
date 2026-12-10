// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package harness

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"
)

const speechToolAgent = "SpeechToolAgent"

var speechToolSources = map[string]string{
	"text_to_speech":               "tools/go/text_to_speech",
	"multi_speaker_text_to_speech": "tools/go/multi_speaker_text_to_speech",
}

const speechToolStubsDir = "internal/testing/harness/testdata/speech-tool-stubs"

var speechToolsWithStubFFmpegOnPath = sync.OnceValues(func() (map[string]string, error) {
	dir, err := os.MkdirTemp("", "sam-speech-tools-*")
	if err != nil {
		return nil, fmt.Errorf("create speech tool dir: %w", err)
	}
	ffmpeg, err := buildGoTool(filepath.Join(speechToolStubsDir, "stub-ffmpeg"))
	if err != nil {
		return nil, err
	}
	if err = copyExecutable(ffmpeg, filepath.Join(dir, "ffmpeg"+executableSuffix())); err != nil {
		return nil, fmt.Errorf("install stub ffmpeg: %w", err)
	}
	launcher, err := buildGoTool(filepath.Join(speechToolStubsDir, "launcher"))
	if err != nil {
		return nil, err
	}
	launchers := make(map[string]string, len(speechToolSources))
	for name, source := range speechToolSources {
		launchers[name], err = installSpeechToolLauncher(dir, launcher, name, source)
		if err != nil {
			return nil, err
		}
	}
	return launchers, nil
})

func installSpeechToolLauncher(dir, launcher, name, source string) (string, error) {
	binary, err := buildGoTool(source)
	if err != nil {
		return "", err
	}
	toolLauncher := filepath.Join(dir, name+executableSuffix())
	if err = copyExecutable(launcher, toolLauncher); err != nil {
		return "", fmt.Errorf("install %s launcher: %w", name, err)
	}
	if err = os.WriteFile(filepath.Join(dir, name+".target"), []byte(binary), 0o644); err != nil {
		return "", fmt.Errorf("write %s launcher target: %w", name, err)
	}
	return toolLauncher, nil
}

func copyExecutable(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o755)
}

func (h *TestHarness) speechToolAgentConfig() (*DynamicAgentConfig, error) {
	if h.imageServer == nil {
		return nil, fmt.Errorf("%s needs the mock Gemini server; tag the scenario %q", speechToolAgent, speechToolsTag)
	}
	launchers, err := speechToolsWithStubFFmpegOnPath()
	if err != nil {
		return nil, err
	}
	cfg := &DynamicAgentConfig{}
	for name, launcher := range launchers {
		toolConfig := map[string]any{"gemini_api_key": "fake-gemini-api-key", "gemini_api_base": h.imageServer.URL()}
		if h.scenario.GatewayInput != nil && h.scenario.GatewayInput.ToolConfigs != nil {
			maps.Copy(toolConfig, h.scenario.GatewayInput.ToolConfigs[name])
		}
		cfg.GoTools = append(cfg.GoTools, GoToolDef{Executable: launcher, ToolConfig: toolConfig})
	}
	return cfg, nil
}
