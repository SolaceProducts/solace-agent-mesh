// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"context"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const (
	GateMemoryOwner         apicontract.Gate = "memoryOwner"
	GateProjectMemoryMember apicontract.Gate = "projectMemoryMember"
	GateProjectMemoryOwner  apicontract.Gate = "projectMemoryOwner"
)

var memoryGatewayErrors = []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}

var memoriesTag = apicontract.Tag{Name: "Chat Memories", Group: tagGroup, Text: "Read and manage what agents remember about the signed-in user and about projects, and review what agents propose to learn. A 502, 503 or 504 means the agent that keeps memory could not be reached: it failed, none is running, or it did not answer in time."}

const (
	memoriesPath      = "/memories"
	memoryPath        = "/memories/{id}"
	projectMemoryPath = "/projects/{projectId}/memories/{id}"
)

type MemoryEntry struct {
	ID           string              `json:"id" example:"0190f600-4a5b-7c6d-8e7f-9a0b1c2d3e4f"`
	Type         string              `json:"type" example:"memoryEntry"`
	Scope        string              `json:"scope" example:"user"`
	AgentID      *string             `json:"agentId" example:"Support"`
	Kind         string              `json:"kind" example:"preference"`
	Content      string              `json:"content" example:"Prefers answers as short bullet lists."`
	Origin       string              `json:"origin" example:"user_turn"`
	CreatorType  string              `json:"creatorType" example:"agent"`
	ReviewState  string              `json:"reviewState" example:"none"`
	Version      int                 `json:"version" example:"1"`
	UseCount     int                 `json:"useCount" example:"3"`
	InDigest     bool                `json:"inDigest" example:"true"`
	CreatedTime  apicontract.Instant `json:"createdTime"`
	UpdatedTime  apicontract.Instant `json:"updatedTime"`
	LastUsedTime apicontract.Instant `json:"lastUsedTime"`
}

type MemorySettings struct {
	Enabled       bool                `json:"enabled" example:"true"`
	ErasedTime    apicontract.Instant `json:"erasedTime"`
	UsedEntries   int                 `json:"usedEntries" example:"12"`
	UsedChars     int                 `json:"usedChars" example:"1840"`
	MaxEntries    int                 `json:"maxEntries" example:"200"`
	MaxTotalChars int                 `json:"maxTotalChars" example:"20000"`
	MaxEntryChars int                 `json:"maxEntryChars" example:"500"`
}

type MemoryErasure struct {
	Deleted int `json:"deleted" example:"12"`
}

type MemoryAuditEvent struct {
	ID           string              `json:"id" example:"0190f601-5b6c-7d7e-8f80-ab1c2d3e4f50"`
	Type         string              `json:"type" example:"memoryAuditEvent"`
	OccurredTime apicontract.Instant `json:"occurredTime"`
	ActorType    string              `json:"actorType" example:"human"`
	ActorID      string              `json:"actorId" example:"jane.doe@example.com"`
	Action       string              `json:"action" example:"supersede"`
	EntryID      *string             `json:"entryId" example:"0190f600-4a5b-7c6d-8e7f-9a0b1c2d3e4f"`
	Scope        *string             `json:"scope" example:"user"`
	SourceTaskID *string             `json:"sourceTaskId" example:"0190f5f3-7d8e-7f9a-8b0c-2d3e4f5a6b7c"`
}

type ListMemoriesRequest struct {
	apicontract.StrictRequest
	Page apicontract.Page `json:"-"`
}

type ListMemoryReviewsRequest struct {
	apicontract.StrictRequest
	Page    apicontract.Page `json:"-"`
	AgentID string           `query:"agentId" json:"-" example:"Support"`
}

type CreateMemoryRequest struct {
	Kind    string `json:"kind" example:"preference" validate:"required,oneof=correction preference profile fact procedure"`
	Content string `json:"content" example:"Prefers answers as short bullet lists." validate:"required"`
}

type UpdateMemoryRequest struct {
	ID      string `path:"id" json:"-"`
	Version int    `json:"version" example:"1" validate:"required,min=1"`
	Kind    string `json:"kind" example:"preference" validate:"omitempty,oneof=correction preference profile fact procedure"`
	Content string `json:"content" example:"Prefers answers as short bullet lists." validate:"required"`
}

type DeleteMemoryRequest struct {
	apicontract.StrictRequest
	ID string `path:"id" json:"-"`
}

type UpdateMemorySettingsRequest struct {
	Enabled *bool `json:"enabled" example:"false" validate:"required"`
}

type ListProjectMemoriesRequest struct {
	apicontract.StrictRequest
	ProjectID string           `path:"projectId" json:"-"`
	Page      apicontract.Page `json:"-"`
}

type DeleteProjectMemoryRequest struct {
	apicontract.StrictRequest
	ProjectID string `path:"projectId" json:"-"`
	ID        string `path:"id" json:"-"`
}

type UpdateMemoryReviewRequest struct {
	ID      string `path:"id" json:"-"`
	AgentID string `json:"agentId" example:"Support" validate:"required"`
	Version int    `json:"version" example:"1" validate:"required,min=1"`
	State   string `json:"state" example:"approved" validate:"required,oneof=approved rejected"`
}

func memoriesUnavailable() error {
	return &apicontract.CallerError{Status: http.StatusServiceUnavailable, Message: "Agent memory is not available on this gateway."}
}

func callIfMemories[Req, Resp any](fn func(context.Context, Req) (Resp, error)) func(context.Context, Req) (Resp, error) {
	if fn == nil {
		return func(context.Context, Req) (resp Resp, err error) { return resp, memoriesUnavailable() }
	}
	return fn
}

func MemoryRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodGet, Path: memoriesPath, Gate: GateMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatMemories", Summary: "Get a list of the memories of the caller",
				Text: "Returns one page of what agents remember about the caller, newest change first, including the notes the caller wrote.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.ListMemories), "Unable to list memories")},
		{Method: http.MethodPost, Path: memoriesPath, Gate: GateMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatMemory", Summary: "Create a memory",
				Text: "Adds a note the caller wrote to their own memory and returns it with 201. Adding text that matches a note the caller already wrote returns that note unchanged. Adding text that matches a note an agent wrote replaces the agent's note with the caller's. An agent cannot change or forget a note the caller wrote. A kind that is not allowed, text that is empty, too long or holds a credential, or a memory with no room left fails with 422. The request fails with 409 while memory is turned off for the caller, or when another change to the same note lands first.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.CreateMemory), "Unable to create the memory")},
		{Method: http.MethodPatch, Path: memoryPath, Gate: GateMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatMemory", Summary: "Update a memory",
				Text: "Replaces the content of one of the caller's notes. Send the version the caller read. If the note changed since, the request fails with 409.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.UpdateMemory), "Unable to update the memory")},
		{Method: http.MethodDelete, Path: memoryPath, Gate: GateMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc:     apicontract.Doc{ID: "deleteChatMemory", Summary: "Delete a memory", Text: "Deletes one of the caller's notes. A note that is not the latest version, because it was edited since the caller read it, fails with 409 and nothing is deleted. After a failover a note that is already gone also answers 204.", Tag: memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.DeleteMemory), "Unable to delete the memory")},
		{Method: http.MethodPut, Path: "/memories/erasure", Gate: GateMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "eraseChatMemories", Summary: "Update the memories of the caller to erase them",
				Text: "Deletes every note agents hold about the caller and refuses writes from tasks that started before the erasure. It returns how many notes it deleted.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.EraseMemories), "Unable to erase memories")},
		{Method: http.MethodGet, Path: "/memories/settings", Gate: GateMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatMemorySettings", Summary: "Get the memory settings of the caller",
				Text: "Returns whether agents remember anything about the caller, when the caller last erased their memory, and how much of the memory limits the caller has used.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.GetMemorySettings), "Unable to get the memory settings")},
		{Method: http.MethodPut, Path: "/memories/settings", Gate: GateMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatMemorySettings", Summary: "Update the memory settings of the caller",
				Text: "Turns memory on or off for the caller. While it is off, agents neither read nor write anything about the caller. Turning it off does not delete what is already stored.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.UpdateMemorySettings), "Unable to update the memory settings")},
		{Method: http.MethodGet, Path: "/memories/audit", Gate: GateMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatMemoryAuditEvents", Summary: "Get a list of the memory audit events of the caller",
				Text: "Returns one page of the most recent changes to the caller's memory and who made them, newest first. It holds the last 100 changes.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.ListMemoryAuditEvents), "Unable to list the memory audit events")},
		{Method: http.MethodGet, Path: "/projects/{projectId}/memories", Gate: GateProjectMemoryMember, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatProjectMemories", Summary: "Get a list of the memories of a project",
				Text: "Returns one page of what agents remember about a project. A project the caller cannot read answers 404.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.ListProjectMemories), "Unable to list the project's memories")},
		{Method: http.MethodDelete, Path: projectMemoryPath, Gate: GateProjectMemoryOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatProjectMemory", Summary: "Delete a memory of a project",
				Text: "Deletes one note of a project's memory. Only the project's owner may. Someone the project is shared with gets 403. A note that is not the latest version, because it was edited since the caller read it, fails with 409 and nothing is deleted. After a failover a note that is already gone also answers 204.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.DeleteProjectMemory), "Unable to delete the project's memory")},
		{Method: http.MethodGet, Path: "/memoryReviews", Scope: rbac.ScopeMemoryRead, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatMemoryReviews", Summary: "Get a list of the memories waiting for review",
				Text: "Returns one page of the notes agents propose to teach every user of an agent and the ones a reviewer already approved, including their content. Without agentId the list holds at most 500 proposals, oldest first, followed by at most 500 approved notes, most recently approved first, of every agent together. Send agentId to list every note of one agent. A reviewer approves or rejects a proposal, and rejects an approved note to revoke it.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.ListMemoryReviews), "Unable to list the memories waiting for review")},
		{Method: http.MethodPatch, Path: "/memoryReviews/{id}", Scope: rbac.ScopeMemoryUpdate, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatMemoryReview", Summary: "Update a memory waiting for review",
				Text: "Approves or rejects a note an agent proposes to teach every user of that agent. Rejecting a note that was already approved revokes it, so no user of the agent sees it any more. The caller needs both the `memory:*:update` and the `memory:*:read` scope, because the response carries the note's content. Send the version the reviewer read. If the note changed since, the request fails with 409.",
				Tag:  memoriesTag, Errors: memoryGatewayErrors},
			Handler: apicontract.Handle(callIfMemories(d.UpdateMemoryReview), "Unable to update the memory under review")},
	}
}
