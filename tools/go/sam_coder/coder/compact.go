// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

const compactPrompt = `You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM that will resume the task.

Include:
- Current progress and key decisions made
- Important context, constraints, or user preferences
- What remains to be done (clear next steps)
- Any critical data, examples, or references needed to continue

Be concise, structured, and focused on helping the next LLM seamlessly continue the work.

Reply with the summary as plain text. Do not call any tools.`

const compactSummaryPrefix = `Another language model started to solve this problem and produced a summary of its thinking process. You also have access to the state of the tools that were used by that language model. Use this to build on the work that has already been done and avoid duplicating work. Here is the summary produced by the other language model, use the information in this summary to assist with your own analysis:`

const (
	approxBytesPerToken   = 4
	compactKeptUserTokens = 20_000
	compactKeptUserBytes  = compactKeptUserTokens * approxBytesPerToken
	compactSummaryJoin    = "\n\n"
)

var errNoSummary = errors.New("the compaction reply had no usable summary")

func historyBytes(msgs []sdk.ChatMessage) int {
	total := 0
	for _, m := range msgs {
		total += len(m.Content)
		for _, c := range m.ToolCalls {
			total += len(c.Arguments)
		}
	}
	return total
}

const (
	compactMaxFailures   = 3
	compactRetryGrowth   = 4
	compactOverflowTrims = 4
	compactTrimShare     = 4
)

type compactionRetry struct {
	failures    int
	failedBytes int
}

func (r *compactionRetry) allowed(msgs []sdk.ChatMessage, byteLimit int) bool {
	return r.failures == 0 || (!r.exhausted() && historyBytes(msgs) >= r.failedBytes+byteLimit/compactRetryGrowth)
}

func (r *compactionRetry) exhausted() bool { return r.failures >= compactMaxFailures }

func (r *compactionRetry) record(ok bool, bytes int) {
	if ok {
		r.failures = 0
		return
	}
	r.failures++
	r.failedBytes = bytes
}

func dropOldest(msgs []sdk.ChatMessage) ([]sdk.ChatMessage, bool) {
	head := firstUserIndex(msgs) + 1
	if head >= len(msgs) {
		return msgs, false
	}
	total, dropped, cut := historyBytes(msgs[head:]), 0, head
	for cut < len(msgs) && (dropped*compactTrimShare < total || msgs[cut].Role == "tool") {
		dropped += historyBytes(msgs[cut : cut+1])
		cut++
	}
	if cut == head || cut >= len(msgs) {
		return msgs, false
	}
	return append(slices.Clone(msgs[:head]), msgs[cut:]...), true
}

func summarizeHistory(ctx context.Context, chat chatFunc, msgs []sdk.ChatMessage, opts sdk.ChatOptions, deadline time.Time) (string, *sdk.ChatResult, error) {
	var res *sdk.ChatResult
	var err error
	trims, retried := 0, false
	for {
		req := append(slices.Clone(msgs), sdk.ChatMessage{Role: "user", Content: compactPrompt})
		res, err = chat(ctx, req, opts)
		if err == nil {
			break
		}
		if isCategory(err, sdk.ChatErrorContextOverflow) && trims < compactOverflowTrims {
			trimmed, ok := dropOldest(msgs)
			if !ok {
				return "", nil, err
			}
			msgs, trims = trimmed, trims+1
			continue
		}
		if !retried && isTransient(err) && ctx.Err() == nil {
			retried = true
			backoff := retryBackoff(1)
			if (!deadline.IsZero() && time.Now().Add(backoff).After(deadline)) || !sleepFor(ctx, backoff) {
				return "", nil, err
			}
			continue
		}
		return "", nil, err
	}
	summary := strings.TrimSpace(res.Content)
	if len(res.ToolCalls) > 0 || summary == "" || cutOff(res) {
		return "", res, errNoSummary
	}
	return summary, res, nil
}

func compactedHistory(msgs []sdk.ChatMessage, summary string) []sdk.ChatMessage {
	head := firstUserIndex(msgs) + 1
	out := slices.Clone(msgs[:head])
	var kept []sdk.ChatMessage
	remaining := compactKeptUserBytes
	for i := len(msgs) - 1; i >= head && remaining > 0; i-- {
		m := msgs[i]
		if m.Role != "user" || isHarnessMessage(m.Content) {
			continue
		}
		if len(m.Content) > remaining {
			m.Content = headTail(m.Content, remaining/2, remaining/2)
			remaining = 0
		} else {
			remaining -= len(m.Content)
		}
		kept = append(kept, m)
	}
	slices.Reverse(kept)
	out = append(out, kept...)
	return append(out, sdk.ChatMessage{Role: "user", Content: compactSummaryPrefix + compactSummaryJoin + summary})
}

func firstUserIndex(msgs []sdk.ChatMessage) int {
	for i, m := range msgs {
		if m.Role == "user" {
			return i
		}
	}
	return len(msgs) - 1
}

var harnessMessagePrefixes = []string{pinnedPlanHeader, compactSummaryPrefix, cutOffPrompt, resultNudgePrompt, elisionNotePrefix}

func isHarnessMessage(content string) bool {
	for _, prefix := range harnessMessagePrefixes {
		if strings.HasPrefix(content, prefix) {
			return true
		}
	}
	return false
}
