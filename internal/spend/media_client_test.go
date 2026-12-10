// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package spend

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/budget/budgettest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type mediaLLM struct {
	countingLLM
	mu            sync.Mutex
	mediaCalls    int
	image         *llm.ImageResponse
	transcription *llm.TranscriptionResponse
	speech        *llm.SpeechResponse
}

func (c *mediaLLM) GenerateImage(context.Context, *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	c.recordMedia()
	return c.image, nil
}

func (c *mediaLLM) EditImage(context.Context, *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	c.recordMedia()
	return c.image, nil
}

func (c *mediaLLM) Transcribe(context.Context, *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	c.recordMedia()
	return c.transcription, nil
}

func (c *mediaLLM) Synthesize(context.Context, *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	c.recordMedia()
	return c.speech, nil
}

func (c *mediaLLM) recordMedia() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mediaCalls++
}

func (c *mediaLLM) mediaCallCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mediaCalls
}

func imageAndTranscriptionLLM() *mediaLLM {
	return &mediaLLM{
		image: &llm.ImageResponse{
			Model: "openai/gpt-image-1",
			Usage: &llm.Usage{PromptTokens: 12, CompletionTokens: 34, TotalTokens: 46, CompletionImageTokens: new(34)},
		},
		transcription: &llm.TranscriptionResponse{
			Text:  "hello",
			Model: "openai/gpt-4o-transcribe",
			Usage: &llm.Usage{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25, PromptAudioTokens: new(20)},
		},
		speech: &llm.SpeechResponse{
			Audio: []byte("wav"), MIMEType: "audio/wav",
			Model: "gemini/gemini-2.5-flash-preview-tts",
			Usage: &llm.Usage{PromptTokens: 7, CompletionTokens: 90, TotalTokens: 97, CompletionAudioTokens: new(90)},
		},
	}
}

func callEveryMediaMethod(t *testing.T, client llm.Client, spend *llm.SpendAttribution) []error {
	t.Helper()
	media, err := llm.AsMediaClient(client)
	if err != nil {
		t.Fatalf("AsMediaClient: %v", err)
	}
	_, generateErr := media.GenerateImage(t.Context(), &llm.ImageGenerationRequest{Prompt: "a fox", Spend: spend})
	_, editErr := media.EditImage(t.Context(), &llm.ImageEditRequest{Prompt: "make it blue", Spend: spend})
	_, transcribeErr := media.Transcribe(t.Context(), &llm.TranscriptionRequest{Audio: []byte("wav"), Spend: spend})
	_, synthesizeErr := media.Synthesize(t.Context(), &llm.SpeechRequest{Text: "hello", Voice: "Kore", Spend: spend})
	return []error{generateErr, editErr, transcribeErr, synthesizeErr}
}

func TestGatedClient_RefusesEveryMediaCallWithoutReachingTheProviderWhileBlocked(t *testing.T) {
	inner := imageAndTranscriptionLLM()
	gate := budgettest.NewGate()
	gate.Apply(t.Context(), budgettest.MeshState(true, gatedPeriodEnd, time.Now()))

	for _, err := range callEveryMediaMethod(t, NewGatedClient(inner, gate), attribution()) {
		assertExhausted(t, err)
	}
	if n := inner.mediaCallCount(); n != 0 {
		t.Errorf("provider called %d times while the budget was spent, want 0", n)
	}
}

func TestGatedClient_PassesEveryMediaCallThroughWhileTheGateAdmits(t *testing.T) {
	inner := imageAndTranscriptionLLM()
	gate := budgettest.NewGate()
	gate.Apply(t.Context(), budgettest.MeshState(false, gatedPeriodEnd, time.Now()))

	for _, err := range callEveryMediaMethod(t, NewGatedClient(inner, gate), attribution()) {
		if err != nil {
			t.Errorf("admitted media call failed: %v", err)
		}
	}
	if n := inner.mediaCallCount(); n != 4 {
		t.Errorf("provider called %d times, want each of the 4 media calls once", n)
	}
}

func TestRecordingClient_EachMediaCallRecordsOneEventWithItsAttributionModelAndTokens(t *testing.T) {
	bus := newSpendBus(t)
	pub := bus.publisher(t)
	client := NewRecordingClient(imageAndTranscriptionLLM(), "bound-model", pub)

	for _, err := range callEveryMediaMethod(t, client, attribution()) {
		if err != nil {
			t.Fatalf("media call failed: %v", err)
		}
	}

	base := Event{
		SchemaVersion: EventSchemaVersion, UserID: testUserID, AgentID: testAgentID, WorkflowID: testWorkflowID,
		WorkflowNodeID: "node-1", RootKind: RootWorkflow, RootID: testRootID, RootNodeID: "root-node",
		EntrypointID: testEntrypointID, Channel: "ui", TriggerKind: TriggerSchedule, TriggerID: "trigger-1",
		Surface: SurfaceTool, ToolName: "search", ModelKey: "alias-1", TaskID: "task-1", ParentTaskID: "parent-1",
		TraceID: "trace-1", SessionID: "session-1", CacheWritesReported: new(false),
	}
	image := base
	image.ModelName, image.AttemptCount = "openai/gpt-image-1", 0
	image.Tokens = Tokens{UncachedInput: 12, Output: 34}
	image.ModalityTokens = &ModalityTokens{OutputImage: new(int64(34))}
	transcription := base
	transcription.ModelName = "openai/gpt-4o-transcribe"
	transcription.Tokens = Tokens{UncachedInput: 20, Output: 5}
	transcription.ModalityTokens = &ModalityTokens{InputAudio: new(int64(20))}

	speech := base
	speech.ModelName = "gemini/gemini-2.5-flash-preview-tts"
	speech.Tokens = Tokens{UncachedInput: 7, Output: 90}
	speech.ModalityTokens = &ModalityTokens{OutputAudio: new(int64(90))}

	want := []Event{image, image, transcription, speech}
	got := bus.published(t, pub)
	if diff := cmp.Diff(want, got, cmpopts.IgnoreFields(Event{}, "ID", "CompletedTime")); diff != "" {
		t.Errorf("published events mismatch (-want +got):\n%s", diff)
	}
}

func TestRecordingClient_AMediaCallWithoutTokenUsageRecordsNothing(t *testing.T) {
	bus := newSpendBus(t)
	pub := bus.publisher(t)
	inner := imageAndTranscriptionLLM()
	inner.image.Usage, inner.transcription.Usage, inner.speech.Usage = nil, nil, nil
	client := NewRecordingClient(inner, "bound-model", pub)

	for _, err := range callEveryMediaMethod(t, client, attribution()) {
		if err != nil {
			t.Fatalf("media call failed: %v", err)
		}
	}

	if events := bus.published(t, pub); len(events) != 0 {
		t.Errorf("published %d events for calls that reported no tokens, want none: %+v", len(events), events)
	}
}

func TestMeteredClient_AClientWithoutMediaSupportRefusesMediaCalls(t *testing.T) {
	gate := budgettest.NewGate()
	gate.Apply(t.Context(), budgettest.MeshState(false, gatedPeriodEnd, time.Now()))
	client := NewMeteredClient(newCountingLLM(), "bound-model", newSpendBus(t).publisher(t), gate)

	for _, err := range callEveryMediaMethod(t, client, attribution()) {
		if !errors.Is(err, llm.ErrMediaUnsupported) {
			t.Errorf("media call on a chat-only client error = %v, want ErrMediaUnsupported", err)
		}
	}
}

func TestCheckBudget(t *testing.T) {
	blocked := budgettest.NewGate()
	blocked.Apply(t.Context(), budgettest.MeshState(true, gatedPeriodEnd, time.Now()))
	assertExhausted(t, CheckBudget(blocked, attribution()))

	admitting := budgettest.NewGate()
	admitting.Apply(t.Context(), budgettest.MeshState(false, gatedPeriodEnd, time.Now()))
	if err := CheckBudget(admitting, attribution()); err != nil {
		t.Errorf("CheckBudget on an admitting gate = %v, want nil", err)
	}
	if err := CheckBudget(nil, attribution()); err != nil {
		t.Errorf("CheckBudget with no gate = %v, want nil", err)
	}
}
