// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memorycontrol

import (
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

const URI = "https://solace.com/sam/ext/memory-control/v1"

const (
	MethodList            = "memory/list"
	MethodAdd             = "memory/add"
	MethodEdit            = "memory/edit"
	MethodDelete          = "memory/delete"
	MethodErase           = "memory/erase"
	MethodSetEnabled      = "memory/settings"
	MethodAudit           = "memory/audit"
	MethodProjectList     = "memory/project/list"
	MethodProjectDelete   = "memory/project/delete"
	MethodProjectPurge    = "memory/project/purge"
	MethodKnowledgeList   = "memory/knowledge/list"
	MethodKnowledgeReview = "memory/knowledge/review"
)

type Entry struct {
	ID          string     `json:"id"`
	Scope       string     `json:"scope"`
	ScopeID     string     `json:"scopeId"`
	AgentName   string     `json:"agentName,omitempty"`
	Kind        string     `json:"kind"`
	Content     string     `json:"content"`
	Origin      string     `json:"origin"`
	CreatorType string     `json:"creatorType"`
	ReviewState string     `json:"reviewState"`
	Version     int        `json:"version"`
	UseCount    int        `json:"useCount"`
	InDigest    bool       `json:"inDigest"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
}

func EntryFrom(e agentmemory.Entry) Entry {
	out := Entry{
		ID: e.ID, Scope: string(e.Scope.Kind), ScopeID: e.Scope.ID, AgentName: e.AgentName, Kind: string(e.Kind),
		Content: e.Content, Origin: string(e.Origin), CreatorType: string(e.CreatorType),
		ReviewState: string(e.ReviewState), Version: e.Version, UseCount: e.UseCount,
		InDigest: e.AutomaticContext(), CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt,
	}
	if !e.LastUsedAt.IsZero() {
		last := e.LastUsedAt
		out.LastUsedAt = &last
	}
	return out
}

func entriesFrom(entries []agentmemory.Entry) []Entry {
	out := make([]Entry, len(entries))
	for i, e := range entries {
		out[i] = EntryFrom(e)
	}
	return out
}

type ListResult struct {
	Entries       []Entry    `json:"entries"`
	Enabled       bool       `json:"enabled"`
	ErasedAt      *time.Time `json:"erasedAt,omitempty"`
	UsedEntries   int        `json:"usedEntries"`
	UsedChars     int        `json:"usedChars"`
	MaxEntries    int        `json:"maxEntries"`
	MaxTotalChars int        `json:"maxTotalChars"`
	MaxEntryChars int        `json:"maxEntryChars"`
}

type AddParams struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
}

type EditParams struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	Kind    string `json:"kind,omitempty"`
	Content string `json:"content"`
}

type IDParams struct {
	ID string `json:"id"`
}

type EraseResult struct {
	Deleted int `json:"deleted"`
}

type SetEnabledParams struct {
	Enabled *bool `json:"enabled"`
}

type AuditParams struct {
	Limit int `json:"limit,omitempty"`
}

type AuditEvent struct {
	ID           string    `json:"id"`
	At           time.Time `json:"at"`
	ActorType    string    `json:"actorType"`
	ActorID      string    `json:"actorId"`
	Action       string    `json:"action"`
	EntryID      string    `json:"entryId,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	Origin       string    `json:"origin,omitempty"`
	SourceTaskID string    `json:"sourceTaskId,omitempty"`
}

type ProjectParams struct {
	ProjectID string `json:"projectId"`
	ID        string `json:"id,omitempty"`
}

type KnowledgeListParams struct {
	AgentName string `json:"agentName,omitempty"`
}

type ReviewParams struct {
	AgentName string `json:"agentName"`
	ID        string `json:"id"`
	Version   int    `json:"version"`
	Approve   *bool  `json:"approve"`
}

type EntriesResult struct {
	Entries []Entry `json:"entries"`
}

type AuditResult struct {
	Events []AuditEvent `json:"events"`
}
