// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

type genAIPart struct {
	Type      string          `json:"type"`
	Content   string          `json:"content,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Response  *string         `json:"response,omitempty"`
}

type genAIMessage struct {
	Role         string      `json:"role"`
	Parts        []genAIPart `json:"parts"`
	FinishReason string      `json:"finish_reason,omitempty"`
}

const (
	minInputMessagesBudget      = 8 * 32768
	inputMessagesBudgetPerBytes = 4
)

func inputMessagesBudget() int {
	return max(minInputMessagesBudget, inputMessagesBudgetPerBytes*tracing.ContentMaxBytes())
}

func inputMessagesJSON(msgs []llm.ChatMessage) string {
	out := make([]genAIMessage, 0, len(msgs))
	for i := range msgs {
		m := &msgs[i]
		if m.OmitFromTrace {
			continue
		}
		out = append(out, genAIMessage{Role: m.Role, Parts: messageParts(m)})
	}
	return marshalOrEmpty(capMessages(out))
}

func capMessages(msgs []genAIMessage) []genAIMessage {
	sizes := make([]int, len(msgs))
	total := 2
	for i, m := range msgs {
		b, _ := json.Marshal(m)
		sizes[i] = len(b) + 1
		total += sizes[i]
	}
	totalBudget := inputMessagesBudget()
	if total <= totalBudget {
		return msgs
	}
	const markerReserve = 100
	budget := totalBudget - markerReserve
	for i, m := range msgs {
		if m.Role == "system" {
			budget -= sizes[i]
		}
	}
	keepFrom := len(msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "system" {
			continue
		}
		if keepFrom == len(msgs) && sizes[i] > budget {
			msgs[i] = keepLeadingParts(msgs[i], budget)
			keepFrom = i
			budget = 0
			continue
		}
		if sizes[i] > budget {
			break
		}
		budget -= sizes[i]
		keepFrom = i
	}
	var out []genAIMessage
	dropped := 0
	for i, m := range msgs {
		switch {
		case m.Role == "system" || i >= keepFrom:
			out = append(out, m)
		default:
			dropped++
		}
	}
	if dropped == 0 {
		return out
	}
	marker := genAIMessage{Role: "user", Parts: []genAIPart{{
		Type: "text", Content: "[" + strconv.Itoa(dropped) + " earlier messages omitted]",
	}}}
	at := 0
	for at < len(out) && out[at].Role == "system" {
		at++
	}
	return slices.Insert(out, at, marker)
}

func keepLeadingParts(m genAIMessage, budget int) genAIMessage {
	kept := make([]genAIPart, 0, len(m.Parts))
	used := 0
	for i, p := range m.Parts {
		b, _ := json.Marshal(p)
		if i > 0 && used+len(b)+1 > budget {
			kept = append(kept, genAIPart{Type: "text", Content: "[" + strconv.Itoa(len(m.Parts)-i) + " more parts omitted]"})
			break
		}
		used += len(b) + 1
		kept = append(kept, p)
	}
	m.Parts = kept
	return m
}

func outputMessagesJSON(resp *llm.ChatResponse) string {
	if resp == nil {
		return "[]"
	}
	parts := make([]genAIPart, 0, 1+len(resp.ToolCalls))
	if resp.Content != "" {
		parts = append(parts, textPart(resp.Content))
	}
	parts = appendToolCallParts(parts, resp.ToolCalls)
	return marshalOrEmpty([]genAIMessage{{Role: "assistant", Parts: parts, FinishReason: resp.FinishReason}})
}

func setInputMessageAttributes(span trace.Span, msgs []llm.ChatMessage) {
	if !tracing.RecordsContent(span) {
		return
	}
	span.SetAttributes(attribute.String("gen_ai.input.messages", inputMessagesJSON(msgs)))
}

func setOutputMessageAttributes(span trace.Span, resp *llm.ChatResponse) {
	if !tracing.RecordsContent(span) || resp == nil {
		return
	}
	span.SetAttributes(attribute.String("gen_ai.output.messages", outputMessagesJSON(resp)))
}

func messageParts(m *llm.ChatMessage) []genAIPart {
	if m.ToolCallID != "" {
		resp := tracing.Truncate(m.Content)
		return []genAIPart{{Type: "tool_call_response", ID: m.ToolCallID, Response: &resp}}
	}
	parts := make([]genAIPart, 0, len(m.ContentBlocks)+len(m.ToolCalls)+1)
	if len(m.ContentBlocks) > 0 {
		for _, b := range m.ContentBlocks {
			if b.Type == "text" {
				parts = append(parts, textPart(b.Text))
			} else {
				parts = append(parts, genAIPart{Type: "text", Content: "[" + b.Type + " omitted]"})
			}
		}
	} else if m.Content != "" {
		parts = append(parts, textPart(m.Content))
	}
	return appendToolCallParts(parts, m.ToolCalls)
}

func textPart(s string) genAIPart {
	return genAIPart{Type: "text", Content: tracing.Truncate(s)}
}

func appendToolCallParts(parts []genAIPart, calls []llm.ToolCall) []genAIPart {
	for _, tc := range calls {
		parts = append(parts, genAIPart{
			Type: "tool_call", ID: tc.ID, Name: tc.Name, Arguments: argumentsJSON(tc.Arguments),
		})
	}
	return parts
}

func argumentsJSON(args string) json.RawMessage {
	if args == "" {
		return nil
	}
	truncated := tracing.Truncate(args)
	if truncated == args && json.Valid([]byte(args)) {
		return json.RawMessage(args)
	}
	b, _ := json.Marshal(truncated)
	return b
}

func marshalOrEmpty(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}

type streamAccumulator struct {
	captureContent bool
	content        strings.Builder
	calls          map[int]*accumulatedToolCall
	finishReason   string
	model          string
	usage          *llm.Usage
}

type accumulatedToolCall struct {
	id        string
	name      string
	arguments strings.Builder
}

func newStreamAccumulator(captureContent bool) *streamAccumulator {
	return &streamAccumulator{captureContent: captureContent, calls: map[int]*accumulatedToolCall{}}
}

func (a *streamAccumulator) add(c llm.StreamChunk) {
	if c.Model != "" {
		a.model = c.Model
	}
	if c.FinishReason != "" {
		a.finishReason = c.FinishReason
	}
	if c.Usage != nil && hasBucketedTokens(*c.Usage) {
		a.usage = c.Usage
	}
	if !a.captureContent {
		return
	}
	a.content.WriteString(c.ContentDelta)
	for _, d := range c.ToolCallDeltas {
		tc := a.calls[d.Index]
		if tc == nil {
			tc = &accumulatedToolCall{}
			a.calls[d.Index] = tc
		}
		if tc.id == "" {
			tc.id = d.ID
		}
		if d.Name != "" {
			tc.name = d.Name
		}
		tc.arguments.WriteString(d.ArgumentsDelta)
	}
}

func (a *streamAccumulator) response() *llm.ChatResponse {
	resp := &llm.ChatResponse{
		Content:      a.content.String(),
		FinishReason: a.finishReason,
		Model:        a.model,
		Usage:        a.usage,
	}
	indexes := make([]int, 0, len(a.calls))
	for i := range a.calls {
		indexes = append(indexes, i)
	}
	slices.Sort(indexes)
	for _, i := range indexes {
		tc := a.calls[i]
		resp.ToolCalls = append(resp.ToolCalls, llm.ToolCall{ID: tc.id, Name: tc.name, Arguments: tc.arguments.String()})
	}
	return resp
}
