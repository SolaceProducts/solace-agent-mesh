// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
	"github.com/SolaceProducts/solace-agent-mesh/internal/strutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
)

var ErrConversationTooShortToCompact = errors.New("conversation too short to summarize")

type CompactionConfig struct {
	Enabled              bool
	CompactionPercentage float64
	SummaryMaxTokens     int
}

type CompactionMetadata struct {
	Summary        string    `json:"summary"`
	CoveredThrough int       `json:"covered_through"`
	Timestamp      time.Time `json:"timestamp"`
}

const compactionMetadataKey = "_compaction"

const maxCompactionRetries = 3

const DefaultSummaryMaxTokens = 5000

const summarizationPrompt = `You are producing a fresh rolling summary of an ongoing conversation. Your output REPLACES any previous summary — it is not an edit of one. Produce the shortest summary that preserves what is still useful for continuing the conversation.

Rules:
- Be as short as possible. Include only what the next turn genuinely needs and omit everything else — do not pad. There is a hard output limit and anything past it is truncated, so spend your length budget on the essentials first.
- If a "Previous summary" section appears below, treat it as a stale draft. Do not copy it verbatim. Aggressively condense it and drop anything the new messages have made irrelevant or moved past.
- Prioritise the most recent activity: newer events get more detail; older context fades to brief mentions or is dropped entirely.
- Preserve concrete facts the next turn might need: names, identifiers, file paths, dates, error codes, decisions reached, and tool results that influence what comes next. Drop chit-chat, repeated phrasing, and resolved threads.

%s

Output only the new summary text — no preamble, no commentary.`

const (
	msgSummarizationExhausted = taxonomy.SummarizationExhaustedMessage

	msgSummarizationFailed = taxonomy.HistoryTooLongPrefix +
		"We could not further summarize your conversation history. " +
		taxonomy.StartNewConversationSuffix
)

const compactionNotice = "Your conversation history reached the limit. We automatically summarized older messages to keep things running smoothly. " +
	"All important context is preserved, so you can keep chatting seamlessly. Alternatively, you can start a new chat for a fresh conversation."

func getCompactionMetadata(sess *session.Session) *CompactionMetadata {
	if sess.Metadata == nil {
		return nil
	}
	raw, ok := sess.Metadata[compactionMetadataKey]
	if !ok {
		return nil
	}

	switch v := raw.(type) {
	case *CompactionMetadata:
		return v
	case CompactionMetadata:
		return &v
	case map[string]any:
		cm := &CompactionMetadata{}
		if s, ok := v["summary"].(string); ok {
			cm.Summary = s
		}
		if ct, ok := v["covered_through"].(float64); ok {
			cm.CoveredThrough = int(ct)
		} else if ct, ok := v["covered_through"].(int); ok {
			cm.CoveredThrough = ct
		}
		if ts, ok := v["timestamp"].(string); ok {
			cm.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		}
		return cm
	default:
		data, err := json.Marshal(raw)
		if err != nil {
			return nil
		}
		cm := &CompactionMetadata{}
		if err := json.Unmarshal(data, cm); err != nil {
			return nil
		}
		return cm
	}
}

func setCompactionMetadata(sess *session.Session, cm *CompactionMetadata) {
	if sess.Metadata == nil {
		sess.Metadata = make(map[string]any)
	}
	sess.Metadata[compactionMetadataKey] = cm
}

func filterCompactedMessages(messages []session.Message, compaction *CompactionMetadata) []session.Message {
	if compaction == nil || compaction.CoveredThrough <= 0 || compaction.CoveredThrough > len(messages) {
		return messages
	}

	filtered := make([]session.Message, 0, 1+len(messages)-compaction.CoveredThrough)
	filtered = append(filtered, session.Message{
		Role:      "assistant",
		Content:   "[Conversation Summary]\n" + compaction.Summary,
		Timestamp: compaction.Timestamp,
	})
	filtered = append(filtered, messages[compaction.CoveredThrough:]...)
	return filtered
}

func estimateTokens(msg session.Message) int {
	tokens := (len(msg.Content) + len(msg.Reasoning)) / spend.BytesPerEstimatedToken
	for _, tc := range msg.ToolCalls {
		tokens += len(tc.Arguments) / spend.BytesPerEstimatedToken
		tokens += len(tc.Name) / spend.BytesPerEstimatedToken
	}
	if msg.ToolCallID != "" {
		tokens += len(msg.Content) / spend.BytesPerEstimatedToken
	}
	if tokens == 0 {
		tokens = 1
	}
	return tokens
}

func findCompactionCutoff(messages []session.Message, percentage float64, prefixTokens int) (cutoffIdx int, err error) {
	var userIndices []int
	for i, m := range messages {
		if m.Role == "user" {
			userIndices = append(userIndices, i)
		}
	}

	var boundaries []int
	if len(userIndices) >= 2 {
		boundaries = userIndices[1:]
	} else {
		for i, m := range messages {
			if i >= 2 && m.Role == "assistant" {
				boundaries = append(boundaries, i)
			}
		}
		if len(boundaries) == 0 {
			return 0, fmt.Errorf("%w — need at least 2 user turns or one completed tool round, have %d user turns", ErrConversationTooShortToCompact, len(userIndices))
		}
	}

	totalTokens := prefixTokens
	for _, m := range messages {
		totalTokens += estimateTokens(m)
	}
	targetTokens := int(float64(totalTokens) * percentage)

	cumulative := make([]int, len(messages)+1)
	cumulative[0] = prefixTokens
	for i, m := range messages {
		cumulative[i+1] = cumulative[i] + estimateTokens(m)
	}

	bestCutoff := 0
	bestDistance := totalTokens

	for _, cutoff := range boundaries {
		tokenCount := cumulative[cutoff]
		distance := tokenCount - targetTokens
		if distance < 0 {
			distance = -distance
		}
		if distance < bestDistance {
			bestDistance = distance
			bestCutoff = cutoff
		}
	}

	if bestCutoff == 0 {
		return 0, ErrConversationTooShortToCompact
	}

	return bestCutoff, nil
}

func buildSummarizationPrompt(messages []session.Message, cutoffIdx int, prevCompaction *CompactionMetadata) string {
	var sb strings.Builder

	if prevCompaction != nil && prevCompaction.Summary != "" {
		sb.WriteString("Previous summary (stale — to be condensed and replaced):\n")
		sb.WriteString(prevCompaction.Summary)
		sb.WriteString("\n\nNew messages since the previous summary:\n")
	} else {
		sb.WriteString("Conversation:\n")
	}

	for i := 0; i < cutoffIdx && i < len(messages); i++ {
		m := messages[i]
		role := m.Role
		if role == "assistant" {
			role = "model"
		}
		if role == "tool" {
			fmt.Fprintf(&sb, "tool (%s): %s\n\n", m.ToolCallID, truncateForSummary(m.Content, 200))
			continue
		}
		sb.WriteString(role)
		sb.WriteString(": ")
		sb.WriteString(m.Content)
		if len(m.ToolCalls) > 0 {
			fmt.Fprintf(&sb, " [called %d tools]", len(m.ToolCalls))
		}
		sb.WriteString("\n\n")
	}

	return fmt.Sprintf(summarizationPrompt, sb.String())
}

func truncateForSummary(s string, maxLen int) string {
	return strutil.Truncate(s, maxLen, "...")
}

type CompactionResult struct {
	Metadata *CompactionMetadata

	SummarizerUsage *llm.Usage

	SummarizedMessagesCount int

	TokensFreed int
}

func (a *Agent) performCompaction(ctx context.Context, sess *session.Session, cfg CompactionConfig, spendAttribution *llm.SpendAttribution, memory *agentmemory.Handle) (*CompactionResult, error) {
	messages := sess.Messages
	prevCompaction := getCompactionMetadata(sess)

	startIdx := 0
	if prevCompaction != nil {
		startIdx = prevCompaction.CoveredThrough
	}
	workingMessages := messages[startIdx:]

	prefixTokens := 0
	if prevCompaction != nil {
		prefixTokens = len(prevCompaction.Summary) / spend.BytesPerEstimatedToken
	}

	cutoffIdx, err := findCompactionCutoff(workingMessages, cfg.CompactionPercentage, prefixTokens)
	if err != nil {
		return nil, err
	}

	prompt := buildSummarizationPrompt(workingMessages, cutoffIdx, prevCompaction)

	maxTokens := cfg.SummaryMaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultSummaryMaxTokens
	}

	resp, err := a.llmClient(ctx).ChatCompletion(ctx, &llm.ChatRequest{
		Model:     a.cfg.Model,
		MaxTokens: maxTokens,
		Messages: []llm.ChatMessage{
			{Role: "user", Content: prompt},
		},
		Spend: spendAttribution,
	})
	if err != nil {
		return nil, fmt.Errorf("summarization LLM call failed: %w", err)
	}

	summary := resp.Content
	if summary == "" {
		return nil, fmt.Errorf("summarization LLM returned empty response")
	}

	if resp.FinishReason == "length" || resp.FinishReason == "max_tokens" {
		a.logger.Warn("summarization output truncated by max_tokens — summary may be cut mid-sentence; raise auto_summarization.summary_max_tokens",
			"finishReason", resp.FinishReason,
			"maxTokens", maxTokens,
			"summaryLength", len(summary),
		)
	}

	absoluteCutoff := startIdx + cutoffIdx
	a.distillBeforeCompaction(ctx, memory, messages[startIdx:absoluteCutoff], spendAttribution)

	cm := &CompactionMetadata{
		Summary:        summary,
		CoveredThrough: absoluteCutoff,
		Timestamp:      time.Now(),
	}
	setCompactionMetadata(sess, cm)

	tokensFreed := 0
	for i := startIdx; i < absoluteCutoff && i < len(messages); i++ {
		tokensFreed += estimateTokens(messages[i])
	}

	a.logger.Info("context compaction completed",
		"coveredThrough", absoluteCutoff,
		"totalMessages", len(messages),
		"summaryLength", len(summary),
	)

	return &CompactionResult{
		Metadata:                cm,
		SummarizerUsage:         resp.Usage,
		SummarizedMessagesCount: absoluteCutoff - startIdx,
		TokensFreed:             tokensFreed,
	}, nil
}

const currentTimePrefix = "[Current time: "

func currentTimeStamp(now time.Time, tzName string) (stamp string, tzFallback bool) {
	loc, name, fallback := userLocation(tzName)
	return renderTimeStamp(now.In(loc), name), fallback
}

func userLocation(tzName string) (loc *time.Location, name string, fallback bool) {
	if tzName == "" {
		return time.UTC, "UTC", false
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return time.UTC, "UTC", true
	}
	return loc, tzName, false
}

func renderTimeStamp(t time.Time, tzName string) string {
	return t.Format("Monday, ") + t.Format(time.RFC3339) + " (" + tzName + ")"
}

func stripCurrentTimeStamp(s string) string {
	rest, ok := strings.CutPrefix(s, currentTimePrefix)
	if !ok {
		return s
	}
	i := strings.Index(rest, "]\n")
	if i < 0 || !isAgentStampBody(rest[:i]) {
		return s
	}
	return rest[i+2:]
}

func isAgentStampBody(body string) bool {
	if strings.ContainsRune(body, '\n') {
		return false
	}
	if _, err := time.Parse(time.RFC3339, body); err == nil {
		return true
	}
	f := strings.Fields(body)
	if len(f) != 3 {
		return false
	}
	t, err := time.Parse(time.RFC3339, f[1])
	if err != nil {
		return false
	}
	zone := f[2]
	return f[0] == t.Weekday().String()+"," &&
		len(zone) > 2 && strings.HasPrefix(zone, "(") && strings.HasSuffix(zone, ")")
}

func extractLastUserText(messages []llm.ChatMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return messages[i].Content
		}
	}
	return ""
}

const stubbedToolResult = "[This call succeeded and its result was used in the answer that follows. The result itself is left out to save space; call the tool again if you need the raw data.]"

const (
	stubTriggerTokens     = 100_000
	stubTierTriggerPct    = 85
	stubNextResultMargin  = 10_000
	stubKeepRecentResults = 3
	stubMinResultBytes    = 2 * 1024
	stubClearStepBytes    = 20_000 * spend.BytesPerEstimatedToken
	stubPreviewBytes      = 300
)

type stubPolicy struct {
	batchBytes       int
	tierTokens       int
	overheadBytes    int
	clearOnColdCache bool
	cacheTTL         time.Duration
	now              time.Time
	refsUnreadable   bool
	clearAll         bool
}

const (
	restorableStubPrefix = "[The result of "
	restorableStubMarker = " is left out to save space. It was saved as artifact "
	restorableStubFormat = restorableStubPrefix + "%s (%d bytes)" + restorableStubMarker + "%q version %d; " +
		"read it with load_artifact, or search it with artifact_grep if available, and call %s again only if the user asks for current data. It began: %s]"
	readerStubPrefix     = "[The output of "
	readerStubSuffix     = " is left out to save space. It reads from a saved artifact, so repeat the same call if you need it again.]"
	readerStubFormat     = readerStubPrefix + "%s" + readerStubSuffix
	noteFallbackToolName = "the tool"
)

func isToolResultNote(content string) bool {
	switch {
	case content == stubbedToolResult:
		return true
	case strings.HasPrefix(content, restorableStubPrefix):
		return strings.Contains(content, restorableStubMarker)
	case strings.HasPrefix(content, readerStubPrefix):
		return strings.HasSuffix(content, readerStubSuffix)
	}
	return false
}

func stubbedResultText(m llm.ChatMessage, toolName string, refsUnreadable bool) string {
	if toolName == "" {
		toolName = noteFallbackToolName
	}
	switch {
	case m.ResultArtifact != nil && !refsUnreadable:
		ref := m.ResultArtifact
		return fmt.Sprintf(restorableStubFormat, toolName, ref.Bytes, ref.Filename, ref.Version, toolName,
			strutil.Truncate(m.Content, stubPreviewBytes, ""))
	case isSavedFileReader(toolName):
		return fmt.Sprintf(readerStubFormat, toolName)
	}
	return stubbedToolResult
}

func stubToolResults(history []llm.ChatMessage, policy stubPolicy) []llm.ChatMessage {
	stubbed := make([]llm.ChatMessage, len(history))
	copy(stubbed, history)
	keptFrom := keptResultsStart(history)
	coldCut := 0
	if policy.clearOnColdCache {
		coldCut = coldStartCut(history, policy)
	}
	boundary := 0
	switch {
	case policy.clearAll:
		boundary = math.MaxInt
	case policy.projectedTokens(history) >= policy.triggerTokens():
		boundary = toolResultStubBoundary(history, coldCut, keptFrom, policy.batchBytes)
	}
	calls := toolCallsByID{}
	start := 0
	for i, m := range stubbed {
		calls.note(m)
		if !stubEligible(m, i, keptFrom) {
			continue
		}
		size := len(m.Content)
		if i < coldCut || start < boundary {
			toolName := cmp.Or(m.ToolName, calls[m.ToolCallID].name)
			note := stubbedResultText(m, toolName, policy.refsUnreadable)
			m.WithheldBytes = stubbedResultWithheldBytes(toolName, m, note)
			m.Content = note
			m.ContentBlocks = nil
			stubbed[i] = m
		}
		if i >= coldCut {
			start += size
		}
	}
	keepLargestBookingPerRepeatedCall(stubbed)
	return stubbed
}

func stubEligible(m llm.ChatMessage, index, keptFrom int) bool {
	return m.Role == "tool" && index < keptFrom && len(m.Content) >= stubMinResultBytes
}

func keptResultsStart(history []llm.ChatMessage) int {
	seen := 0
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role != "tool" {
			continue
		}
		seen++
		if seen == stubKeepRecentResults {
			return i
		}
	}
	return 0
}

func (p stubPolicy) triggerTokens() int {
	if p.tierTokens <= 0 {
		return stubTriggerTokens
	}
	return p.tierTokens * stubTierTriggerPct / 100
}

func (p stubPolicy) projectedTokens(history []llm.ChatMessage) int {
	return int(promptTextBytes(history)+int64(p.overheadBytes))/spend.BytesPerEstimatedToken + stubNextResultMargin
}

func (p stubPolicy) isCold(previous, next time.Time) bool {
	if previous.IsZero() || next.IsZero() {
		return false
	}
	return p.cacheTTL <= 0 || next.Sub(previous) > p.cacheTTL
}

func coldStartCut(history []llm.ChatMessage, policy stubPolicy) int {
	if len(history) == 0 {
		return 0
	}
	if policy.isCold(history[len(history)-1].Timestamp, policy.now) {
		return keptResultsStart(history)
	}
	for i := len(history) - 1; i > 0; i-- {
		if history[i].Role == "user" && policy.isCold(history[i-1].Timestamp, history[i].Timestamp) {
			return keptResultsStart(history[:i])
		}
	}
	return 0
}

func toolResultStubBoundary(history []llm.ChatMessage, coldCut, keptFrom, batchBytes int) int {
	step := max(batchBytes, stubClearStepBytes)
	total := 0
	for i, m := range history {
		if i >= coldCut && stubEligible(m, i, keptFrom) {
			total += len(m.Content)
		}
	}
	return total / step * step
}
