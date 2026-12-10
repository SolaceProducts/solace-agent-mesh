// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memorycontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

const codeInvalidParams = -32602

const auditLimit = 200

func Handlers(svc *agentmemory.Service, limits agentmemory.Config, logger *slog.Logger) map[string]extensions.Handler {
	return map[string]extensions.Handler{
		MethodList: forUser(logger, MethodList, func(ctx context.Context, userID string, _ struct{}) (any, error) {
			view, err := svc.UserMemory(ctx, userID, limits)
			if err != nil {
				return nil, err
			}
			res := ListResult{
				Entries: entriesFrom(view.Entries), Enabled: !view.Settings.Disabled,
				UsedEntries: view.Usage.Entries, UsedChars: view.Usage.Chars,
				MaxEntries: view.Limits.MaxEntries, MaxTotalChars: view.Limits.MaxTotalChars,
				MaxEntryChars: view.Limits.MaxEntryChars,
			}
			if !view.Settings.ErasedAt.IsZero() {
				erased := view.Settings.ErasedAt
				res.ErasedAt = &erased
			}
			return res, nil
		}),
		MethodAdd: forUser(logger, MethodAdd, func(ctx context.Context, userID string, p AddParams) (any, error) {
			e, err := svc.AddByPerson(ctx, userID, limits, agentmemory.Kind(p.Kind), p.Content)
			return EntryFrom(e), err
		}),
		MethodEdit: forUser(logger, MethodEdit, func(ctx context.Context, userID string, p EditParams) (any, error) {
			e, err := svc.EditByPerson(ctx, userID, limits, p.ID, p.Version, agentmemory.Kind(p.Kind), p.Content)
			return EntryFrom(e), err
		}),
		MethodDelete: forUser(logger, MethodDelete, func(ctx context.Context, userID string, p IDParams) (any, error) {
			return struct{}{}, svc.DeleteByPerson(ctx, userID, p.ID)
		}),
		MethodErase: forUser(logger, MethodErase, func(ctx context.Context, userID string, _ struct{}) (any, error) {
			n, err := svc.Erase(ctx, userID)
			return EraseResult{Deleted: n}, err
		}),
		MethodSetEnabled: forUser(logger, MethodSetEnabled, func(ctx context.Context, userID string, p SetEnabledParams) (any, error) {
			if p.Enabled == nil {
				return nil, errInvalid("enabled is required")
			}
			return struct{}{}, svc.SetEnabled(ctx, userID, *p.Enabled)
		}),
		MethodAudit: forUser(logger, MethodAudit, func(ctx context.Context, userID string, p AuditParams) (any, error) {
			limit := auditLimit
			if p.Limit > 0 {
				limit = min(p.Limit, auditLimit)
			}
			events, err := svc.AuditTrail(ctx, userID, limit)
			if err != nil {
				return nil, err
			}
			out := make([]AuditEvent, len(events))
			for i, ev := range events {
				out[i] = AuditEvent{
					ID: ev.ID, At: ev.At, ActorType: string(ev.ActorType), ActorID: ev.ActorID,
					Action: string(ev.Action), EntryID: ev.EntryID, Scope: string(ev.Scope.Kind),
					Origin: string(ev.Origin), SourceTaskID: ev.SourceTaskID,
				}
			}
			return AuditResult{Events: out}, nil
		}),
		MethodProjectList: forUser(logger, MethodProjectList, func(ctx context.Context, _ string, p ProjectParams) (any, error) {
			if p.ProjectID == "" {
				return nil, errInvalid("projectId is required")
			}
			entries, err := svc.ProjectMemory(ctx, p.ProjectID)
			return EntriesResult{Entries: entriesFrom(entries)}, err
		}),
		MethodProjectDelete: forUser(logger, MethodProjectDelete, func(ctx context.Context, userID string, p ProjectParams) (any, error) {
			if p.ProjectID == "" || p.ID == "" {
				return nil, errInvalid("projectId and id are required")
			}
			return struct{}{}, svc.DeleteProjectEntry(ctx, userID, p.ProjectID, p.ID)
		}),
		MethodProjectPurge: forUser(logger, MethodProjectPurge, func(ctx context.Context, userID string, p ProjectParams) (any, error) {
			if p.ProjectID == "" {
				return nil, errInvalid("projectId is required")
			}
			n, err := svc.PurgeProject(ctx, userID, p.ProjectID)
			return EraseResult{Deleted: n}, err
		}),
		MethodKnowledgeList: forUser(logger, MethodKnowledgeList, func(ctx context.Context, _ string, p KnowledgeListParams) (any, error) {
			var (
				entries []agentmemory.Entry
				err     error
			)
			if p.AgentName == "" {
				entries, err = svc.Knowledge(ctx)
			} else {
				entries, err = svc.AgentKnowledge(ctx, p.AgentName)
			}
			return EntriesResult{Entries: entriesFrom(entries)}, err
		}),
		MethodKnowledgeReview: forUser(logger, MethodKnowledgeReview, func(ctx context.Context, userID string, p ReviewParams) (any, error) {
			if p.AgentName == "" || p.ID == "" {
				return nil, errInvalid("agentName and id are required")
			}
			if p.Approve == nil {
				return nil, errInvalid("approve is required")
			}
			e, err := svc.ReviewHostedKnowledge(ctx, userID, p.AgentName, p.ID, p.Version, *p.Approve)
			if errors.Is(err, agentmemory.ErrLimitsUnknown) {
				logger.WarnContext(ctx, "agent memory approval refused: this process does not know the owning agent's limits",
					"ownerAgentName", p.AgentName, "entryID", p.ID)
			}
			return EntryFrom(e), err
		}),
	}
}

func forUser[P any](logger *slog.Logger, method string, fn func(ctx context.Context, userID string, params P) (any, error)) extensions.Handler {
	return func(ctx context.Context, info extensions.RequestInfo, raw json.RawMessage) (any, *extensions.Error) {
		if !agentmemory.HasMemory(info.UserID) {
			return nil, &extensions.Error{Code: extensions.CodeForbidden, Message: "this caller has no memory"}
		}
		var params P
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &params); err != nil {
				return nil, errInvalid("invalid params: " + err.Error())
			}
		}
		result, err := fn(ctx, info.UserID, params)
		if err != nil {
			extErr := toRPCError(err)
			if extErr.Code == extensions.CodeInternal {
				logger.ErrorContext(ctx, "agent memory store failed on the management path",
					"method", method, "userID", info.UserID, "error", err)
			}
			return nil, extErr
		}
		return result, nil
	}
}

func errInvalid(message string) *extensions.Error {
	return &extensions.Error{Code: codeInvalidParams, Message: message}
}

var refusalMessages = []struct {
	err     error
	message string
}{
	{agentmemory.ErrInvalidKind, "kind must be one of: correction, preference, profile, fact, procedure"},
	{agentmemory.ErrEmptyContent, "content must not be empty"},
	{agentmemory.ErrContentTooLong, "content is longer than a note may be"},
	{agentmemory.ErrSensitiveContent, "content carries a credential or personal identifier"},
	{agentmemory.ErrInstructionContent, "content reads as an instruction to a model"},
}

func toRPCError(err error) *extensions.Error {
	if extErr, ok := errors.AsType[*extensions.Error](err); ok {
		return extErr
	}
	if full, ok := errors.AsType[*agentmemory.FullError](err); ok {
		return errInvalid(fmt.Sprintf("memory is full; delete or shorten notes to free %d notes and %d characters", full.FreeEntries, full.FreeChars))
	}
	switch {
	case errors.Is(err, agentmemory.ErrNotFound):
		return &extensions.Error{Code: extensions.CodeNotFound, Message: "memory entry not found"}
	case errors.Is(err, agentmemory.ErrOptimisticLock):
		return &extensions.Error{Code: extensions.CodeConflict, Message: "the note changed since it was read; reload and try again"}
	case errors.Is(err, agentmemory.ErrNotPending):
		return &extensions.Error{Code: extensions.CodeConflict, Message: "the proposal is no longer waiting for review"}
	case errors.Is(err, agentmemory.ErrInvalidEntry):
		return &extensions.Error{Code: extensions.CodeConflict, Message: "the note cannot move to that review state"}
	case errors.Is(err, agentmemory.ErrDuplicate):
		return &extensions.Error{Code: extensions.CodeConflict, Message: "a note with this content already exists"}
	case errors.Is(err, agentmemory.ErrLimitsUnknown):
		return &extensions.Error{Code: extensions.CodeConflict, Message: "the agent that owns this knowledge is not running on the process that answered, so it cannot be approved yet; try again shortly"}
	case errors.Is(err, agentmemory.ErrErased):
		return &extensions.Error{Code: extensions.CodeConflict, Message: "memory is turned off for this user"}
	}
	for _, refusal := range refusalMessages {
		if errors.Is(err, refusal.err) {
			return errInvalid(refusal.message)
		}
	}
	return &extensions.Error{Code: extensions.CodeInternal, Message: "memory store error"}
}
