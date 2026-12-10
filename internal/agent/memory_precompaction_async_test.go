// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type blockingExtractionLLM struct {
	entered chan struct{}
	release chan struct{}

	mu         sync.Mutex
	transcript string
}

func newBlockingExtractionLLM() *blockingExtractionLLM {
	return &blockingExtractionLLM{entered: make(chan struct{}, 1), release: make(chan struct{})}
}

func (b *blockingExtractionLLM) ChatCompletion(ctx context.Context, req *llm.ChatRequest) (*llm.ChatResponse, error) {
	var seen strings.Builder
	for _, m := range req.Messages {
		seen.WriteString(m.Content)
		seen.WriteString("\n")
	}
	b.mu.Lock()
	b.transcript = seen.String()
	b.mu.Unlock()
	b.entered <- struct{}{}
	select {
	case <-b.release:
		return extractionResponse(`{"proposals": []}`), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *blockingExtractionLLM) ChatCompletionStream(context.Context, *llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	return nil, errors.New("streaming is not scripted")
}

func (b *blockingExtractionLLM) seen() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.transcript
}

type watermarkGateStore struct {
	agentmemory.Store
	release chan struct{}
}

func (s *watermarkGateStore) GetWatermark(ctx context.Context, key agentmemory.WatermarkKey) (agentmemory.Watermark, error) {
	<-s.release
	return s.Store.GetWatermark(ctx, key)
}

func TestExtractionBeforeCompactionRunsBesideTheCaller(t *testing.T) {
	t.Parallel()
	agent, memory, span, _ := preCompactionAgent(t, &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) { return nil, errors.New("replaced") }})
	client := newBlockingExtractionLLM()
	agent.svc.(*mockServices).llmMap[""] = client
	touchPreCompaction(t, memory)
	handle := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})

	returned := make(chan struct{})
	go func() {
		agent.distillBeforeCompaction(t.Context(), handle, span, nil)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		close(client.release)
		t.Fatal("distillBeforeCompaction waited for the extraction to finish, so compaction would wait for a model call")
	}
	select {
	case <-client.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the extraction never reached the model")
	}
	close(client.release)
	agent.wg.Wait()
}

func TestExtractionBeforeCompactionWorksOnACopyOfTheSpan(t *testing.T) {
	t.Parallel()
	agent, memory, span, _ := preCompactionAgent(t, &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) { return nil, errors.New("replaced") }})
	client := newBlockingExtractionLLM()
	close(client.release)
	agent.svc.(*mockServices).llmMap[""] = client
	gated := &watermarkGateStore{Store: memoryStoreOf(memory), release: make(chan struct{})}
	gatedMemory := agentmemory.NewService(gated, slog.New(slog.DiscardHandler))
	agent.svc.(*mockServices).agentMemory = gatedMemory
	touchPreCompaction(t, gatedMemory)
	handle := gatedMemory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})

	release := sync.OnceFunc(func() { close(gated.release) })
	returned := make(chan struct{})
	go func() {
		agent.distillBeforeCompaction(t.Context(), handle, span, nil)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("distillBeforeCompaction did not return while the extraction was still waiting to start")
	}
	span[0].Content = "CHANGED AFTER THE CALL RETURNED"
	release()
	agent.wg.Wait()

	if got := client.seen(); !strings.Contains(got, "Use metric units from now on.") || strings.Contains(got, "CHANGED") {
		t.Errorf("extraction transcript = %q, want the span as it was when compaction handed it over", got)
	}
}
