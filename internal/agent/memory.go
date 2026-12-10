// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/decision"
	"github.com/SolaceProducts/solace-agent-mesh/internal/decision/aliased"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type AgentMemoryConfig struct {
	Enabled  bool
	Limits   agentmemory.Config
	Decision *AgentMemoryDecisionConfig
	Pipeline AgentMemoryPipelineConfig
}

type AgentMemoryPipelineConfig struct {
	Background    bool
	PreCompaction bool
	Instructions  string
}

func (c *AgentMemoryConfig) learns() bool {
	return c != nil && c.Enabled && (c.Pipeline.Background || c.Pipeline.PreCompaction)
}

type AgentMemoryDecisionConfig struct {
	ModelAlias string
	Gate       agentmemory.DecisionConfig
}

const memoryDigestMetadataKey = "_memory_digest"

type memoryDigestMetadata struct {
	UserID    string    `json:"userId"`
	ProjectID string    `json:"projectId,omitempty"`
	BuiltAt   time.Time `json:"builtAt"`
	EntryIDs  []string  `json:"entryIds,omitempty"`
	Omitted   int       `json:"omitted,omitempty"`
}

func (md memoryDigestMetadata) servesFor(h *agentmemory.Handle) bool {
	return md.UserID == h.UserID() && md.ProjectID == h.ProjectID() &&
		(h.ErasedAt().IsZero() || md.BuiltAt.After(h.ErasedAt()))
}

var untrustedIngressChannels = []string{"event_mesh", "webhook", "mcp"}

func untrustedIngress(props a2a.UserProperties) bool {
	return props.Trigger == a2a.TriggerEvent || slices.Contains(untrustedIngressChannels, props.Channel)
}

func claimedIdentityIngress(props a2a.UserProperties) bool {
	return props.Trigger == a2a.TriggerEvent || props.Channel == "event_mesh"
}

func delegatedTask(isStructured bool, props a2a.UserProperties) bool {
	return isStructured || props.IsPeerCall() || props.CallDepth > 0 || untrustedIngress(props)
}

func (a *Agent) memoryHandle(ctx context.Context, toolCtx *tool.Context, source agentmemory.Source, isStructured bool, props a2a.UserProperties) *agentmemory.Handle {
	if !a.memoryOn() || claimedIdentityIngress(props) {
		return nil
	}
	source.TraceID = toolCtx.TraceID
	h := a.svc.AgentMemory().ForUser(ctx, toolCtx.Caller().Sub, a.cfg.Name, a.cfg.AgentMemory.Limits, source)
	if h != nil && delegatedTask(isStructured, props) {
		return h.WithOrigin(agentmemory.OriginToolResult)
	}
	return h
}

func (rc *taskRunContext) memoryHandle() *agentmemory.Handle {
	if rc.toolCtx == nil {
		return nil
	}
	return rc.toolCtx.AgentMemory
}

const memoryRequestMaxAge = 60 * time.Second

func staleMemoryRequest(props a2a.UserProperties, now time.Time) (time.Duration, bool) {
	if props.Timestamp <= 0 {
		return 0, false
	}
	age := now.Sub(time.UnixMilli(props.Timestamp))
	return age, age > memoryRequestMaxAge
}

func (a *Agent) registerMemoryHandlers() {
	if !a.memoryOn() {
		return
	}
	for method, h := range memorycontrol.Handlers(a.svc.AgentMemory(), a.cfg.AgentMemory.Limits, a.logger) {
		a.RegisterExtensionMethod(memorycontrol.URI, method, h)
	}
}

func (a *Agent) registerMemoryHosting() {
	if !a.memoryOn() {
		return
	}
	a.svc.AgentMemory().RegisterLimits(a.cfg.Name, a.cfg.AgentMemory.Limits, a)
	if a.cfg.AgentMemory.learns() {
		a.svc.AgentMemory().RegisterHosted(a.cfg.Name, a)
	}
	if a.cfg.AgentMemory.Pipeline.Background {
		a.svc.AgentMemory().RegisterDistiller(a.cfg.Name, a)
	}
}

func (a *Agent) unregisterMemory() {
	if a.memoryOn() {
		a.svc.AgentMemory().UnregisterDistiller(a.cfg.Name, a)
		a.svc.AgentMemory().UnregisterHosted(a.cfg.Name, a)
		a.svc.AgentMemory().UnregisterLimits(a.cfg.Name, a)
	}
}

func (a *Agent) memoryOn() bool {
	if a.cfg.AgentMemory == nil || !a.cfg.AgentMemory.Enabled || a.svc == nil || a.svc.AgentMemory() == nil {
		return false
	}
	reg := a.svc.FeatureRegistry()
	return reg != nil && reg.IsEnabled(features.KeyAgentMemory)
}

func (a *Agent) recordMemorySession(ctx context.Context, h *agentmemory.Handle, sess *session.Session, startedAt time.Time, userUUID string, runScoped bool, logger *slog.Logger) {
	if h == nil || runScoped || !a.cfg.AgentMemory.learns() {
		return
	}
	var since time.Time
	if n := len(sess.Messages); n > 0 {
		since = sess.Messages[n-1].Timestamp
	}
	err := a.svc.AgentMemory().Watermarks().TouchSession(ctx, agentmemory.Watermark{
		SessionID: sess.SessionID, AgentName: a.cfg.Name, UserID: h.UserID(), SessionUserID: sess.UserID,
		ProjectID: h.ProjectID(), UserUUID: userUUID, DistilledThrough: since, LastSeenAt: startedAt,
	})
	if err != nil {
		logger.Warn("agent memory session not recorded for distillation", "error", err)
	}
}

func (a *Agent) memoryDecisionGate(attribution func() *llm.SpendAttribution, logger *slog.Logger) agentmemory.DecisionGate {
	if a.cfg.AgentMemory == nil || a.cfg.AgentMemory.Decision == nil {
		return nil
	}
	eval := spend.NewMeteredEvaluator(a.memoryDecisions(), a.spendPublisher, attribution(), a.svc.BudgetGate())
	return agentmemory.NewDecisionGate(eval, a.cfg.AgentMemory.Decision.Gate, logger)
}

func (a *Agent) attachMemoryDecisions(toolCtx *tool.Context, attribution func() *llm.SpendAttribution, logger *slog.Logger) {
	if toolCtx.AgentMemory == nil {
		return
	}
	if gate := a.memoryDecisionGate(attribution, logger); gate != nil {
		toolCtx.AgentMemory = toolCtx.AgentMemory.WithDecisionGate(gate)
	}
}

func (a *Agent) memoryForCall(h *agentmemory.Handle, state *TaskExecutionState) *agentmemory.Handle {
	if h == nil || state == nil {
		return h
	}
	if !state.priorToolReads && !turnReadToolResults(state.Messages, a.isMemoryToolName) {
		return h
	}
	return h.WithOrigin(agentmemory.OriginToolResult)
}

func (a *Agent) withCallOrigin(state *TaskExecutionState, toolCtx *tool.Context) *tool.Context {
	memory := a.memoryForCall(toolCtx.AgentMemory, state)
	if memory == toolCtx.AgentMemory {
		return toolCtx
	}
	withOrigin := *toolCtx
	withOrigin.AgentMemory = memory
	return &withOrigin
}

func (a *Agent) beginToolBatch(state *TaskExecutionState, calls []llm.ToolCall) {
	if !a.memoryOn() {
		return
	}
	state.priorToolReads = state.priorToolReads || state.lastBatchToolReads
	state.lastBatchToolReads = slices.ContainsFunc(calls, func(tc llm.ToolCall) bool { return !a.isMemoryToolName(tc.Name) })
}

func turnReadToolResults(messages []llm.ChatMessage, isMemoryTool func(name string) bool) bool {
	skippedCurrentBatch := false
	for i := len(messages) - 1; i >= 0; i-- {
		switch m := messages[i]; m.Role {
		case "user":
			return false
		case "assistant":
			if !skippedCurrentBatch {
				skippedCurrentBatch = true
				continue
			}
			if slices.ContainsFunc(m.ToolCalls, func(tc llm.ToolCall) bool { return !isMemoryTool(tc.Name) }) {
				return true
			}
		}
	}
	return false
}

func (a *Agent) buildMemoryDecisionEvaluator() decision.Evaluator {
	alias := a.cfg.AgentMemory.Decision.ModelAlias
	eval, err := aliased.New(aliased.Config{
		Alias: alias, Bindings: a.svc.Bindings(), HTTPClient: a.svc.HTTPClient(), Logger: a.logger,
	})
	if err != nil {
		a.logger.Warn("agent memory decision model unavailable; saves will be refused", "alias", alias, "error", err)
		return unavailableEvaluator{err: err}
	}
	return eval
}

type unavailableEvaluator struct{ err error }

func (u unavailableEvaluator) Evaluate(context.Context, decision.Request) (decision.Result, error) {
	return decision.Result{}, u.err
}

func (a *Agent) memoryToolsFor(defs []llm.ToolDefinition, toolCtx *tool.Context) []llm.ToolDefinition {
	if toolCtx != nil && toolCtx.AgentMemory != nil {
		return defs
	}
	if !slices.ContainsFunc(defs, a.isBuiltinMemoryTool) {
		return defs
	}
	return slices.DeleteFunc(slices.Clone(defs), a.isBuiltinMemoryTool)
}

func (a *Agent) isBuiltinMemoryTool(d llm.ToolDefinition) bool {
	return a.isMemoryToolName(d.Name)
}

func (a *Agent) isMemoryToolName(name string) bool {
	return tool.IsAgentMemoryTool(a.tools.GetTool(name))
}

const omittedNotesHint = "\n\n%d more saved notes are not shown here. Before you say you don't know something " +
	"about this user or their work, look with memory_search."

func memoryDigestText(digest agentmemory.Digest, canSearch bool) string {
	if canSearch && digest.Omitted > 0 {
		return digest.Text + fmt.Sprintf(omittedNotesHint, digest.Omitted)
	}
	return digest.Text
}

func memoryNotes(ctx context.Context, h *agentmemory.Handle) agentmemory.Notes {
	if h == nil {
		return agentmemory.Notes{}
	}
	return h.Notes(ctx)
}

func sessionMemoryDigest(ctx context.Context, h *agentmemory.Handle, notes agentmemory.Notes, sess *session.Session, canSearch bool, logger *slog.Logger) string {
	if h == nil {
		return ""
	}
	if text, ok := storedMemoryDigestText(h, notes, sess, canSearch, logger); ok {
		return text
	}
	digest, err := h.BuildDigestFrom(ctx, notes)
	if err != nil {
		logger.Warn("agent memory digest not built; continuing without it", "error", err)
		return ""
	}
	if sess.Metadata == nil {
		sess.Metadata = map[string]any{}
	}
	sess.Metadata[memoryDigestMetadataKey] = memoryDigestMetadata{
		UserID: h.UserID(), ProjectID: h.ProjectID(), BuiltAt: time.Now(), EntryIDs: digest.EntryIDs, Omitted: digest.Omitted,
	}
	return memoryDigestText(digest, canSearch)
}

func resumedMemoryDigest(ctx context.Context, h *agentmemory.Handle, notes agentmemory.Notes, sess *session.Session, canSearch bool, logger *slog.Logger) string {
	if h == nil {
		return ""
	}
	if _, stored := storedMemoryDigest(sess); !stored {
		return sessionMemoryDigest(ctx, h, notes, sess, canSearch, logger)
	}
	text, _ := storedMemoryDigestText(h, notes, sess, canSearch, logger)
	return text
}

func storedMemoryDigestText(h *agentmemory.Handle, notes agentmemory.Notes, sess *session.Session, canSearch bool, logger *slog.Logger) (string, bool) {
	stored, ok := storedMemoryDigest(sess)
	if !ok || !stored.servesFor(h) {
		return "", false
	}
	digest, err := h.RenderDigestFrom(notes, stored.EntryIDs, stored.Omitted)
	if err != nil {
		logger.Warn("agent memory digest not rendered; continuing without it", "error", err)
		return "", true
	}
	return memoryDigestText(digest, canSearch), true
}

func storedMemoryDigest(sess *session.Session) (memoryDigestMetadata, bool) {
	if sess == nil || sess.Metadata == nil {
		return memoryDigestMetadata{}, false
	}
	switch v := sess.Metadata[memoryDigestMetadataKey].(type) {
	case memoryDigestMetadata:
		return v, true
	case nil:
		return memoryDigestMetadata{}, false
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return memoryDigestMetadata{}, false
		}
		var md memoryDigestMetadata
		if err := json.Unmarshal(raw, &md); err != nil || md.UserID == "" {
			return memoryDigestMetadata{}, false
		}
		return md, true
	}
}
