// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"net/http"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
)

func (h *memoryHandler) chatV2Routes() []apicontract.Route {
	return chatv2.MemoryRoutes(chatv2.Deps{
		ListMemories:          h.listChatMemories,
		CreateMemory:          h.createChatMemory,
		UpdateMemory:          h.updateChatMemory,
		DeleteMemory:          h.deleteChatMemory,
		EraseMemories:         h.eraseChatMemories,
		GetMemorySettings:     h.getChatMemorySettings,
		UpdateMemorySettings:  h.updateChatMemorySettings,
		ListMemoryAuditEvents: h.listChatMemoryAuditEvents,
		ListProjectMemories:   h.listChatProjectMemories,
		DeleteProjectMemory:   h.deleteChatProjectMemory,
		ListMemoryReviews:     h.listChatMemoryReviews,
		UpdateMemoryReview:    h.updateChatMemoryReview,
	})
}

func chatMemoryInstant(t time.Time) apicontract.Instant {
	if t.IsZero() {
		return 0
	}
	return apicontract.Instant(t.UnixMilli())
}

func chatMemoryInstantOf(t *time.Time) apicontract.Instant {
	if t == nil {
		return 0
	}
	return chatMemoryInstant(*t)
}

func nullIfEmptyString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func chatMemoryEntryOf(e memorycontrol.Entry) chatv2.MemoryEntry {
	out := chatv2.MemoryEntry{
		ID: e.ID, Type: "memoryEntry", Scope: e.Scope, Kind: e.Kind, Content: e.Content, Origin: e.Origin,
		CreatorType: e.CreatorType, ReviewState: e.ReviewState, Version: e.Version, UseCount: e.UseCount,
		InDigest: e.InDigest, CreatedTime: chatMemoryInstant(e.CreatedAt), UpdatedTime: chatMemoryInstant(e.UpdatedAt),
		LastUsedTime: chatMemoryInstantOf(e.LastUsedAt),
	}
	if e.Scope == "agent" {
		out.AgentID = nullIfEmptyString(e.ScopeID)
	}
	return out
}

func chatMemoryEntriesPage(entries []memorycontrol.Entry, page apicontract.Page) apicontract.List[chatv2.MemoryEntry] {
	out := make([]chatv2.MemoryEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, chatMemoryEntryOf(e))
	}
	return apicontract.PageOf(out, page)
}

func (h *memoryHandler) chatMemorySettings(ctx context.Context, userID string) (chatv2.MemorySettings, error) {
	var res memorycontrol.ListResult
	if fail := h.invoke(ctx, userID, memorycontrol.MethodList, struct{}{}, &res); fail != nil {
		return chatv2.MemorySettings{}, fail.asError()
	}
	return chatv2.MemorySettings{
		Enabled: res.Enabled, ErasedTime: chatMemoryInstantOf(res.ErasedAt), UsedEntries: res.UsedEntries,
		UsedChars: res.UsedChars, MaxEntries: res.MaxEntries, MaxTotalChars: res.MaxTotalChars, MaxEntryChars: res.MaxEntryChars,
	}, nil
}

func (h *memoryHandler) listChatMemories(ctx context.Context, req chatv2.ListMemoriesRequest) (apicontract.List[chatv2.MemoryEntry], error) {
	var res memorycontrol.ListResult
	if fail := h.invoke(ctx, resolveUserIDCtx(ctx, h.core), memorycontrol.MethodList, struct{}{}, &res); fail != nil {
		return apicontract.List[chatv2.MemoryEntry]{}, fail.asError()
	}
	return chatMemoryEntriesPage(res.Entries, req.Page), nil
}

func (h *memoryHandler) createChatMemory(ctx context.Context, req chatv2.CreateMemoryRequest) (chatv2.MemoryEntry, error) {
	var e memorycontrol.Entry
	params := memorycontrol.AddParams{Kind: req.Kind, Content: req.Content}
	if fail := h.invoke(ctx, resolveUserIDCtx(ctx, h.core), memorycontrol.MethodAdd, params, &e); fail != nil {
		return chatv2.MemoryEntry{}, fail.asError()
	}
	return chatMemoryEntryOf(e), nil
}

func (h *memoryHandler) updateChatMemory(ctx context.Context, req chatv2.UpdateMemoryRequest) (chatv2.MemoryEntry, error) {
	var e memorycontrol.Entry
	params := memorycontrol.EditParams{ID: req.ID, Version: req.Version, Kind: req.Kind, Content: req.Content}
	if fail := h.invoke(ctx, resolveUserIDCtx(ctx, h.core), memorycontrol.MethodEdit, params, &e); fail != nil {
		return chatv2.MemoryEntry{}, fail.asError()
	}
	return chatMemoryEntryOf(e), nil
}

func (h *memoryHandler) deleteChatMemory(ctx context.Context, req chatv2.DeleteMemoryRequest) (struct{}, error) {
	if fail := h.invoke(ctx, resolveUserIDCtx(ctx, h.core), memorycontrol.MethodDelete, memorycontrol.IDParams{ID: req.ID}, nil); fail != nil {
		return struct{}{}, fail.asError()
	}
	return struct{}{}, nil
}

func (h *memoryHandler) eraseChatMemories(ctx context.Context, _ struct{}) (chatv2.MemoryErasure, error) {
	var res memorycontrol.EraseResult
	if fail := h.invoke(ctx, resolveUserIDCtx(ctx, h.core), memorycontrol.MethodErase, struct{}{}, &res); fail != nil {
		return chatv2.MemoryErasure{}, fail.asError()
	}
	return chatv2.MemoryErasure(res), nil
}

func (h *memoryHandler) getChatMemorySettings(ctx context.Context, _ struct{}) (chatv2.MemorySettings, error) {
	return h.chatMemorySettings(ctx, resolveUserIDCtx(ctx, h.core))
}

func (h *memoryHandler) updateChatMemorySettings(ctx context.Context, req chatv2.UpdateMemorySettingsRequest) (chatv2.MemorySettings, error) {
	userID := resolveUserIDCtx(ctx, h.core)
	if fail := h.invoke(ctx, userID, memorycontrol.MethodSetEnabled, memorycontrol.SetEnabledParams{Enabled: req.Enabled}, nil); fail != nil {
		return chatv2.MemorySettings{}, fail.asError()
	}
	return h.chatMemorySettings(ctx, userID)
}

func (h *memoryHandler) listChatMemoryAuditEvents(ctx context.Context, req chatv2.ListMemoriesRequest) (apicontract.List[chatv2.MemoryAuditEvent], error) {
	var res memorycontrol.AuditResult
	if fail := h.invoke(ctx, resolveUserIDCtx(ctx, h.core), memorycontrol.MethodAudit, memorycontrol.AuditParams{Limit: memoryAuditPageLength}, &res); fail != nil {
		return apicontract.List[chatv2.MemoryAuditEvent]{}, fail.asError()
	}
	events := make([]chatv2.MemoryAuditEvent, 0, len(res.Events))
	for _, ev := range res.Events {
		events = append(events, chatv2.MemoryAuditEvent{
			ID: ev.ID, Type: "memoryAuditEvent", OccurredTime: chatMemoryInstant(ev.At), ActorType: ev.ActorType,
			ActorID: ev.ActorID, Action: ev.Action, EntryID: nullIfEmptyString(ev.EntryID),
			Scope: nullIfEmptyString(ev.Scope), SourceTaskID: nullIfEmptyString(ev.SourceTaskID),
		})
	}
	return apicontract.PageOf(events, req.Page), nil
}

func (h *memoryHandler) listChatProjectMemories(ctx context.Context, req chatv2.ListProjectMemoriesRequest) (apicontract.List[chatv2.MemoryEntry], error) {
	userID := resolveUserIDCtx(ctx, h.core)
	if _, fail := h.projectAccessFor(ctx, userID, req.ProjectID); fail != nil {
		return apicontract.List[chatv2.MemoryEntry]{}, fail.asError()
	}
	var res memorycontrol.EntriesResult
	if fail := h.invoke(ctx, userID, memorycontrol.MethodProjectList, memorycontrol.ProjectParams{ProjectID: req.ProjectID}, &res); fail != nil {
		return apicontract.List[chatv2.MemoryEntry]{}, fail.asError()
	}
	return chatMemoryEntriesPage(res.Entries, req.Page), nil
}

func (h *memoryHandler) deleteChatProjectMemory(ctx context.Context, req chatv2.DeleteProjectMemoryRequest) (struct{}, error) {
	userID := resolveUserIDCtx(ctx, h.core)
	owner, fail := h.projectAccessFor(ctx, userID, req.ProjectID)
	if fail != nil {
		return struct{}{}, fail.asError()
	}
	if !owner {
		return struct{}{}, (&memoryFailure{status: http.StatusForbidden, message: msgProjectMemoryOwnerOnly}).asError()
	}
	params := memorycontrol.ProjectParams{ProjectID: req.ProjectID, ID: req.ID}
	if fail := h.invoke(ctx, userID, memorycontrol.MethodProjectDelete, params, nil); fail != nil {
		return struct{}{}, fail.asError()
	}
	return struct{}{}, nil
}

func (h *memoryHandler) listChatMemoryReviews(ctx context.Context, req chatv2.ListMemoryReviewsRequest) (apicontract.List[chatv2.MemoryEntry], error) {
	var res memorycontrol.EntriesResult
	if fail := h.invoke(ctx, resolveUserIDCtx(ctx, h.core), memorycontrol.MethodKnowledgeList, memorycontrol.KnowledgeListParams{AgentName: req.AgentID}, &res); fail != nil {
		return apicontract.List[chatv2.MemoryEntry]{}, fail.asError()
	}
	return chatMemoryEntriesPage(res.Entries, req.Page), nil
}

func (h *memoryHandler) updateChatMemoryReview(ctx context.Context, req chatv2.UpdateMemoryReviewRequest) (chatv2.MemoryEntry, error) {
	if fail := requireMemoryReviewRead(ctx); fail != nil {
		return chatv2.MemoryEntry{}, fail.asError()
	}
	params := memorycontrol.ReviewParams{AgentName: req.AgentID, ID: req.ID, Version: req.Version, Approve: new(req.State == memoryReviewApproved)}
	var e memorycontrol.Entry
	if fail := h.invoke(ctx, resolveUserIDCtx(ctx, h.core), memorycontrol.MethodKnowledgeReview, params, &e); fail != nil {
		return chatv2.MemoryEntry{}, fail.asError()
	}
	return chatMemoryEntryOf(e), nil
}
