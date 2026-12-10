// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

const (
	mockGeneratedImage = "generated-image"
	mockTranscript     = "transcribed text"
)

func (m *mockLLM) GenerateImage(_ context.Context, req *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generations = append(m.generations, *req)
	return &llm.ImageResponse{Images: []llm.GeneratedImage{{Data: []byte(mockGeneratedImage)}}, Usage: spendTestUsage}, nil
}

func (m *mockLLM) EditImage(_ context.Context, req *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.edits = append(m.edits, *req)
	return &llm.ImageResponse{Images: []llm.GeneratedImage{{Data: []byte(mockGeneratedImage)}}, Usage: spendTestUsage}, nil
}

func (m *mockLLM) Transcribe(_ context.Context, req *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.transcriptions = append(m.transcriptions, *req)
	return &llm.TranscriptionResponse{Text: mockTranscript, Usage: spendTestUsage}, nil
}

func (m *mockLLM) Synthesize(context.Context, *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	return &llm.SpeechResponse{Usage: spendTestUsage}, nil
}
