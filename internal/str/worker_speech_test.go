// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/awe/bindings"
	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"
	"github.com/SolaceProducts/solace-agent-mesh/internal/budget/budgettest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	platstore "github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/samapp"
	"github.com/SolaceProducts/solace-agent-mesh/internal/testing/spendtest"
	"github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

const (
	speechAlias     = "speech-model"
	synthesizedWAV  = "RIFF-synthesized"
	speechInputTok  = 7
	speechOutputTok = 90

	outputCostPerTokenAtPrice15 = 150_000
)

type speechLLM struct {
	spendtest.UsageLLM
	calls *atomic.Int32
}

func (s speechLLM) Synthesize(context.Context, *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	s.calls.Add(1)
	return &llm.SpeechResponse{
		Audio: []byte(synthesizedWAV), MIMEType: "audio/wav", Model: "gemini/gemini-tts",
		Usage: &llm.Usage{PromptTokens: speechInputTok, CompletionTokens: speechOutputTok, TotalTokens: speechInputTok + speechOutputTok, CompletionAudioTokens: new(speechOutputTok)},
	}, nil
}

var errNotASpeechCall = errors.New("speechLLM serves speech only")

func (speechLLM) GenerateImage(context.Context, *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	return nil, errNotASpeechCall
}

func (speechLLM) EditImage(context.Context, *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	return nil, errNotASpeechCall
}

func (speechLLM) Transcribe(context.Context, *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	return nil, errNotASpeechCall
}

type speechSTR struct {
	*spendSTR
	model platstore.ModelConfiguration
	calls *atomic.Int32
}

func startSpeechSTR(t *testing.T, fetchErr error, inProcess ...*samtoolsdk.ToolDef) *speechSTR {
	t.Helper()
	st := &speechSTR{calls: new(atomic.Int32)}
	st.spendSTR = startSpendSTRWith(t, func(s *spendSTR, svc *testServices) {
		st.model = s.createModel(t, speechAlias)
		svc.bindings = bindings.New(
			bindings.WithClientBuilder(func(context.Context, map[string]any, *slog.Logger) (llm.Client, error) {
				return speechLLM{calls: st.calls}, nil
			}),
			bindings.WithFetcher(func(_ context.Context, alias string) (map[string]any, error) {
				if fetchErr != nil {
					return nil, fetchErr
				}
				if alias != speechAlias {
					return nil, nil
				}
				return map[string]any{"model": st.model.ModelName, samapp.ModelConfigIDKey: st.model.ID}, nil
			}),
		)
	}, inProcess...)
	return st
}

func speechInvocation(toolConfig map[string]any) *remotetool.InvokeParams {
	return &remotetool.InvokeParams{ToolConfig: toolConfig, Spend: &remotetool.SpendAttribution{UserSub: "bob", AgentName: "narrator", TaskID: "agent-task"}}
}

func TestSynthesizeForTool_BooksTheCallToTheToolOnTheModelConfigurationItsToolConfigNames(t *testing.T) {
	s := startSpeechSTR(t, nil)

	resp, err := s.worker.synthesizeForTool(t.Context(), "text_to_speech", speechInvocation(map[string]any{"model": " " + speechAlias + " "}),
		&llm.SpeechRequest{Text: "hello", Voice: "Kore"})
	if err != nil {
		t.Fatalf("synthesizeForTool: %v", err)
	}

	if string(resp.Audio) != synthesizedWAV {
		t.Errorf("synthesizeForTool audio = %q, want the provider's %q", resp.Audio, synthesizedWAV)
	}
	row := s.filedRows(t, 1)[0]
	want := toolSpendRow{
		UserSub: new("bob"), AgentName: new("narrator"), Surface: "tool", ModelConfigID: new(s.model.ID), TaskID: new("agent-task"),
		UncachedInput: speechInputTok, Output: speechOutputTok, OutputCost: new(int64(speechOutputTok * outputCostPerTokenAtPrice15)),
		ToolName: new("text_to_speech"), ModelKey: new(speechAlias), ModelName: new("gemini/gemini-tts"),
	}
	if diff := cmp.Diff(want, row); diff != "" {
		t.Errorf("booked row mismatch (-want +got):\n%s", diff)
	}
}

func TestSynthesizeForTool_ReportsNoModelConfigurationSoTheToolCanUseItsOwnKey(t *testing.T) {
	tests := []struct {
		name       string
		toolConfig map[string]any
	}{
		{name: "tool_config has no model", toolConfig: map[string]any{"gemini_api_key": "k"}},
		{name: "model is not a string", toolConfig: map[string]any{"model": 42}},
		{name: "model names no model configuration", toolConfig: map[string]any{"model": "gemini-2.5-flash-preview-tts"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := startSpeechSTR(t, nil)

			_, err := s.worker.synthesizeForTool(t.Context(), "text_to_speech", speechInvocation(tc.toolConfig), &llm.SpeechRequest{Text: "hi"})

			if !errors.Is(err, errNoSpeechModelConfiguration) {
				t.Errorf("synthesizeForTool(%v) error = %v, want errNoSpeechModelConfiguration", tc.toolConfig, err)
			}
			if n := s.calls.Load(); n != 0 {
				t.Errorf("provider called %d times, want none", n)
			}
			s.filedRows(t, 0)
		})
	}
}

func TestSynthesizeForTool_ReportsAModelConfigurationLookupFailureAsUnavailable(t *testing.T) {
	lookupFailed := errors.New("platform unreachable")
	s := startSpeechSTR(t, lookupFailed)

	_, err := s.worker.synthesizeForTool(t.Context(), "text_to_speech", speechInvocation(map[string]any{"model": speechAlias}), &llm.SpeechRequest{Text: "hi"})

	if !errors.Is(err, errSpeechModelUnavailable) || errors.Is(err, errNoSpeechModelConfiguration) {
		t.Errorf("synthesizeForTool error = %v, want errSpeechModelUnavailable, not a missing model configuration", err)
	}
	if n := s.calls.Load(); n != 0 {
		t.Errorf("provider called %d times, want none", n)
	}
}

func TestInProcessToolSynthesizeWithAModelConfigurationLookupFailureIsErrSpeechModelUnavailable(t *testing.T) {
	got := make(chan error, 1)
	s := startSpeechSTR(t, errors.New("platform unreachable"), speechTool("speak", got))

	if err := invokeSpeechTool(t, s, got, map[string]any{"model": speechAlias}); !errors.Is(err, samtoolsdk.ErrSpeechModelUnavailable) {
		t.Errorf("Synthesize error = %v, want ErrSpeechModelUnavailable", err)
	}
}

func TestSynthesizeForTool_RefusesWhileTheBudgetIsSpentBeforeChoosingAModel(t *testing.T) {
	tests := []struct {
		name       string
		toolConfig map[string]any
	}{
		{name: "on a model configuration", toolConfig: map[string]any{"model": speechAlias}},
		{name: "with no model configuration", toolConfig: map[string]any{"gemini_api_key": "k"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := startSpeechSTR(t, nil)
			budgettest.BlockMesh(t, s.worker.svc.BudgetGate(), time.Now().Add(time.Hour))

			_, err := s.worker.synthesizeForTool(t.Context(), "text_to_speech", speechInvocation(tc.toolConfig), &llm.SpeechRequest{Text: "hi"})

			if !errors.Is(err, budget.ErrExhausted) {
				t.Errorf("synthesizeForTool(%v) error = %v, want the budget refusal", tc.toolConfig, err)
			}
			if n := s.calls.Load(); n != 0 {
				t.Errorf("provider called %d times while the budget was spent, want none", n)
			}
			s.filedRows(t, 0)
		})
	}
}

func speechTool(name string, got chan<- error) *samtoolsdk.ToolDef {
	return samtoolsdk.NewTool(name, "Speaks text.",
		func(ctx context.Context, _ struct{}, tc *samtoolsdk.ToolContext) (*samtoolsdk.Result, error) {
			res, err := tc.Synthesize(ctx, samtoolsdk.SpeechRequest{Text: "hello", Voice: "Kore"})
			got <- err
			if err != nil {
				return samtoolsdk.Error(err.Error()), nil
			}
			return samtoolsdk.OK(string(res.Audio)), nil
		})
}

func TestInProcessToolSynthesizeRunsOnTheSTRAndIsBookedToTheTool(t *testing.T) {
	const toolName = "speak"
	got := make(chan error, 1)
	s := startSpeechSTR(t, nil, speechTool(toolName, got))

	s.invoke(t, remotetool.InvokeParams{
		ToolName: toolName, TaskID: idgen.New(), UserID: "alice", Args: map[string]any{}, ToolConfig: map[string]any{"model": speechAlias},
		Spend: &remotetool.SpendAttribution{UserSub: "alice", AgentName: "narrator", TaskID: "agent-task"},
	}, nil)

	if err := <-got; err != nil {
		t.Fatalf("Synthesize in-process: %v", err)
	}
	row := s.filedRows(t, 1)[0]
	if !is(row.ToolName, toolName) || !is(row.ModelConfigID, s.model.ID) || !is(row.UserSub, "alice") {
		t.Errorf("booked to tool %v configuration %v user %v, want %s/%s/alice", deref(row.ToolName), deref(row.ModelConfigID), deref(row.UserSub), toolName, s.model.ID)
	}
}

func invokeSpeechTool(t *testing.T, s *speechSTR, got <-chan error, toolConfig map[string]any) error {
	t.Helper()
	s.invoke(t, remotetool.InvokeParams{ToolName: "speak", TaskID: idgen.New(), UserID: "alice", Args: map[string]any{}, ToolConfig: toolConfig,
		Spend: &remotetool.SpendAttribution{UserSub: "alice"}}, nil)
	return <-got
}

func TestInProcessToolSynthesizeWithoutAModelConfigurationIsErrNoSpeechModel(t *testing.T) {
	got := make(chan error, 1)
	s := startSpeechSTR(t, nil, speechTool("speak", got))

	if err := invokeSpeechTool(t, s, got, map[string]any{}); !errors.Is(err, samtoolsdk.ErrNoSpeechModel) {
		t.Errorf("Synthesize error = %v, want ErrNoSpeechModel", err)
	}
}

func TestInProcessToolSynthesizeWhileTheBudgetIsSpentIsABudgetExhaustedLLMError(t *testing.T) {
	got := make(chan error, 1)
	s := startSpeechSTR(t, nil, speechTool("speak", got))
	budgettest.BlockMesh(t, s.worker.svc.BudgetGate(), time.Now().Add(time.Hour))

	err := invokeSpeechTool(t, s, got, map[string]any{"model": speechAlias})

	llmErr, ok := errors.AsType[*samtoolsdk.LLMError](err)
	if !ok || llmErr.Category != samtoolsdk.ChatErrorBudgetExhausted {
		t.Errorf("Synthesize error = %v, want an *LLMError of category %q", err, samtoolsdk.ChatErrorBudgetExhausted)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
