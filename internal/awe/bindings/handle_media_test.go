// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bindings

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type mediaStub struct {
	stubClient
	closeOnce sync.Once
	closed    chan struct{}
}

func (m *mediaStub) GenerateImage(context.Context, *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	return &llm.ImageResponse{Model: m.id + "/generate"}, nil
}

func (m *mediaStub) EditImage(context.Context, *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	return &llm.ImageResponse{Model: m.id + "/edit"}, nil
}

func (m *mediaStub) Transcribe(context.Context, *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	return &llm.TranscriptionResponse{Model: m.id + "/transcribe"}, nil
}

func (m *mediaStub) Synthesize(context.Context, *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	return &llm.SpeechResponse{Model: m.id + "/synthesize"}, nil
}

func (m *mediaStub) Shutdown() { m.closeOnce.Do(func() { close(m.closed) }) }

func mediaRegistry(t *testing.T) (*BindingsRegistry, *sync.Map) {
	t.Helper()
	var clients sync.Map
	r := New(WithClientBuilder(func(_ context.Context, raw map[string]any, _ *slog.Logger) (llm.Client, error) {
		id, _ := raw["id"].(string)
		if chatOnly, _ := raw["chat_only"].(bool); chatOnly {
			return &stubClient{id: id}, nil
		}
		c := &mediaStub{stubClient: stubClient{id: id}, closed: make(chan struct{})}
		clients.Store(id, c)
		return c, nil
	}))
	return r, &clients
}

func mediaCalls(t *testing.T, c llm.Client) ([]string, []error) {
	t.Helper()
	media, err := llm.AsMediaClient(c)
	if err != nil {
		t.Fatalf("AsMediaClient(binding): %v", err)
	}
	generated, generateErr := media.GenerateImage(t.Context(), &llm.ImageGenerationRequest{})
	edited, editErr := media.EditImage(t.Context(), &llm.ImageEditRequest{})
	transcribed, transcribeErr := media.Transcribe(t.Context(), &llm.TranscriptionRequest{})
	synthesized, synthesizeErr := media.Synthesize(t.Context(), &llm.SpeechRequest{})
	var served []string
	if generated != nil {
		served = append(served, generated.Model)
	}
	if edited != nil {
		served = append(served, edited.Model)
	}
	if transcribed != nil {
		served = append(served, transcribed.Model)
	}
	if synthesized != nil {
		served = append(served, synthesized.Model)
	}
	return served, []error{generateErr, editErr, transcribeErr, synthesizeErr}
}

func TestBinding_EachMediaCallReachesTheCurrentClientAndReleasesIt(t *testing.T) {
	t.Parallel()
	r, clients := mediaRegistry(t)
	if err := r.UpsertModel(t.Context(), "image_gen", map[string]any{"id": "v1"}); err != nil {
		t.Fatalf("UpsertModel(v1): %v", err)
	}
	binding, err := r.ModelClient("image_gen")
	if err != nil {
		t.Fatalf("ModelClient(image_gen): %v", err)
	}

	served, errs := mediaCalls(t, binding)

	if diff := cmp.Diff([]string{"v1/generate", "v1/edit", "v1/transcribe", "v1/synthesize"}, served); diff != "" {
		t.Errorf("media calls served by (-want +got):\n%s", diff)
	}
	for _, err := range errs {
		if err != nil {
			t.Errorf("media call through a live binding: %v", err)
		}
	}
	if err := r.UpsertModel(t.Context(), "image_gen", map[string]any{"id": "v2"}); err != nil {
		t.Fatalf("UpsertModel(v2): %v", err)
	}
	v1, _ := clients.Load("v1")
	waitMediaShutdown(t, v1.(*mediaStub))
}

func waitMediaShutdown(t *testing.T, c *mediaStub) {
	t.Helper()
	select {
	case <-c.closed:
	case <-time.After(2 * time.Second):
		t.Fatalf("client %s was never shut down: a media call did not release it", c.id)
	}
}

func TestBinding_AMediaCallThroughARemovedBindingFailsAsUnbound(t *testing.T) {
	t.Parallel()
	r, _ := mediaRegistry(t)
	if err := r.UpsertModel(t.Context(), "image_gen", map[string]any{"id": "v1"}); err != nil {
		t.Fatalf("UpsertModel: %v", err)
	}
	kept, err := r.ModelClient("image_gen")
	if err != nil {
		t.Fatalf("ModelClient(image_gen): %v", err)
	}

	r.DeleteModel("image_gen")
	served, errs := mediaCalls(t, kept)

	if len(served) != 0 {
		t.Errorf("a removed binding served %v, want nothing", served)
	}
	for _, err := range errs {
		if !errors.Is(err, ErrAliasUnbound) {
			t.Errorf("media call through a removed binding: err = %v, want ErrAliasUnbound", err)
		}
	}
}

func TestBinding_AMediaCallOnAChatOnlyClientIsUnsupported(t *testing.T) {
	t.Parallel()
	r, _ := mediaRegistry(t)
	if err := r.UpsertModel(t.Context(), "general", map[string]any{"id": "chat", "chat_only": true}); err != nil {
		t.Fatalf("UpsertModel: %v", err)
	}
	binding, err := r.ModelClient("general")
	if err != nil {
		t.Fatalf("ModelClient(general): %v", err)
	}

	_, errs := mediaCalls(t, binding)

	for _, err := range errs {
		if !errors.Is(err, llm.ErrMediaUnsupported) {
			t.Errorf("media call on a chat-only client: err = %v, want llm.ErrMediaUnsupported", err)
		}
	}
}
