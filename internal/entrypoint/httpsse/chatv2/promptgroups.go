// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
)

const GatePromptGroupReader apicontract.Gate = "promptGroupReader"

const GatePromptGroupEditor apicontract.Gate = "promptGroupEditor"

const GatePromptGroupOwner apicontract.Gate = "promptGroupOwner"

const promptGroupPath = "/promptGroups/{id}"

const promptGroupNotFoundMessage = "prompt group not found"

const PromptExportVersion = "1.0"

const (
	PromptAccessOwner = "owner"
)

var promptsTag = apicontract.Tag{Name: "Chat Prompts", Group: tagGroup, Text: "Keep reusable prompts in groups, with versions, a chat shortcut and sharing, and export a prompt or import one."}

type Prompt struct {
	ID          string              `json:"id" example:"0190f5f0-3b4c-7d5e-8f6a-7b8c9d0e1f2a"`
	Type        string              `json:"type" example:"prompt"`
	GroupID     string              `json:"groupId" example:"0190f5ee-0a1b-7c2d-8e3f-4a5b6c7d8e9f"`
	Version     int                 `json:"version" example:"1"`
	PromptText  string              `json:"promptText" example:"Summarize the following ticket in three bullet points."`
	UserID      string              `json:"userId" example:"alice@example.com"`
	Name        *string             `json:"name" example:"Ticket summary"`
	Description *string             `json:"description" example:"Short summary of a support ticket"`
	Category    *string             `json:"category" example:"Support"`
	Command     *string             `json:"command" example:"summarize"`
	CreatedTime apicontract.Instant `json:"createdTime"`
	UpdatedTime apicontract.Instant `json:"updatedTime"`
}

type PromptGroup struct {
	ID               string              `json:"id" example:"0190f5ee-0a1b-7c2d-8e3f-4a5b6c7d8e9f"`
	Type             string              `json:"type" example:"promptGroup"`
	Name             string              `json:"name" example:"Ticket summary"`
	Description      *string             `json:"description" example:"Short summary of a support ticket"`
	Category         *string             `json:"category" example:"Support"`
	Command          *string             `json:"command" example:"summarize"`
	UserID           string              `json:"userId" example:"alice@example.com"`
	AuthorName       *string             `json:"authorName" example:"Alice Example"`
	ProductionPrompt *Prompt             `json:"productionPrompt"`
	IsShared         bool                `json:"isShared" example:"false"`
	IsPinned         bool                `json:"isPinned" example:"false"`
	AccessLevel      *string             `json:"accessLevel" example:"owner"`
	CreatedTime      apicontract.Instant `json:"createdTime"`
	UpdatedTime      apicontract.Instant `json:"updatedTime"`
}

type ListPromptGroupsRequest struct {
	apicontract.StrictRequest

	Page apicontract.Page `json:"-"`

	Category string `query:"category" json:"-" example:"Support"`
	Search   string `query:"search" json:"-" example:"summary"`
}

type CreatePromptGroupRequest struct {
	Name          string  `json:"name" validate:"required" example:"Ticket summary"`
	Description   *string `json:"description" example:"Short summary of a support ticket"`
	Category      *string `json:"category" example:"Support"`
	Command       *string `json:"command" example:"summarize"`
	InitialPrompt string  `json:"initialPrompt" validate:"required" example:"Summarize the following ticket in three bullet points."`
}

type UpdatePromptGroupRequest struct {
	ID            string                    `path:"id" json:"-"`
	Name          apicontract.Patch[string] `json:"name" example:"Ticket summary"`
	Description   apicontract.Patch[string] `json:"description" example:"Short summary of a support ticket"`
	Category      apicontract.Patch[string] `json:"category" example:"Support"`
	Command       apicontract.Patch[string] `json:"command" example:"summarize"`
	InitialPrompt apicontract.Patch[string] `json:"initialPrompt" example:"Summarize the following ticket in three bullet points."`
}

type PromptGroupPinRequest struct {
	ID     string `path:"id" json:"-"`
	Pinned *bool  `json:"pinned" validate:"required" example:"true"`
}

type PromptExport struct {
	Version    string              `json:"version" example:"1.0"`
	ExportedAt apicontract.Instant `json:"exportedAt"`
	Prompt     PromptExportBody    `json:"prompt"`
}

type PromptExportBody struct {
	Name        string               `json:"name" example:"Ticket summary"`
	Description *string              `json:"description" example:"Short summary of a support ticket"`
	Category    *string              `json:"category" example:"Support"`
	Command     *string              `json:"command" example:"summarize"`
	PromptText  string               `json:"promptText" example:"Summarize the following ticket in three bullet points."`
	Metadata    PromptExportMetadata `json:"metadata"`
}

type PromptExportMetadata struct {
	OriginalVersion     int                 `json:"originalVersion" example:"3"`
	OriginalCreatedTime apicontract.Instant `json:"originalCreatedTime"`
	AuthorName          *string             `json:"authorName" example:"Alice Example"`
}

type ImportPromptGroupRequest struct {
	PromptData       PromptExport `json:"promptData"`
	PreserveCommand  *bool        `json:"preserveCommand" example:"true"`
	PreserveCategory *bool        `json:"preserveCategory" example:"true"`
}

type PromptImportResult struct {
	PromptGroup PromptGroup `json:"promptGroup"`
	Warnings    []string    `json:"warnings" example:"[\"command renamed to 'summarize-2' to avoid conflict\"]"`
}

func PromptGroupNotFound() error {
	return &apicontract.CallerError{Status: http.StatusNotFound, Message: promptGroupNotFoundMessage}
}

const promptRoleText = "A group shared with the caller can be read by it, and changed too when it was shared with edit access. Any other group answers 404, the same as one that does not exist. "

func PromptGroupRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodPost, Path: "/promptGroups", Gate: GateCaller, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatPromptGroup", Summary: "Create a prompt group",
				Text: "Creates a prompt group owned by the caller, with its first version as the production prompt, and returns it. " +
					"A command the caller already uses for another group answers 409.",
				Errors: []int{http.StatusConflict}, Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.CreatePromptGroup), "Unable to create the prompt group")},
		{Method: http.MethodPost, Path: "/promptGroups/import", Gate: GateCaller, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "importChatPromptGroup", Summary: "Create a prompt group from an export",
				Text: "Creates a prompt group owned by the caller from a document that GET /promptGroups/{id}/export produced, and returns it with warnings. " +
					"Only documents with version " + PromptExportVersion + " are read. A name over 255 characters or a promptText over 10000 is cut and a warning says so. " +
					"A command the caller already uses is renamed to command-2, command-3 and so on up to command-100, or dropped when all are taken, with a warning either way. " +
					"Set preserveCommand or preserveCategory to false to leave the command or category out; both default to true.",
				Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.ImportPromptGroup), "Unable to import the prompt group")},
		{Method: http.MethodGet, Path: "/promptGroups", Gate: GatePromptGroupReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatPromptGroups", Summary: "Get a list of prompt groups",
				Text: "Returns one page of the prompt groups the caller owns and, when sharing is configured, those shared with the caller. " +
					"Filter by category, or search the name and description. When sharing is configured each group carries accessLevel: owner, resource_editor or resource_viewer.",
				Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.ListPromptGroups), "Unable to list the prompt groups")},
		{Method: http.MethodGet, Path: promptGroupPath, Gate: GatePromptGroupReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatPromptGroup", Summary: "Get a prompt group",
				Text: "Returns a prompt group with its production prompt. " + promptRoleText,
				Tag:  promptsTag},
			Handler: apicontract.Handle(callIf(d.GetPromptGroup), "Unable to get the prompt group")},
		{Method: http.MethodPatch, Path: promptGroupPath, Gate: GatePromptGroupEditor, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatPromptGroup", Summary: "Update a prompt group",
				Text: "Changes the group's name, description, category or command. Only the fields sent change. " +
					"Sending initialPrompt adds a new version with that text and makes it the production prompt. " +
					"When sharing is configured only the owner may change the command, and an editor who sends it gets 403. " +
					"A command the caller already uses for another group answers 409. A group the caller may only read answers 404.",
				Errors: []int{http.StatusForbidden, http.StatusConflict}, Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.UpdatePromptGroup), "Unable to update the prompt group")},
		{Method: http.MethodDelete, Path: promptGroupPath, Gate: GatePromptGroupOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatPromptGroup", Summary: "Delete a prompt group",
				Text: "Deletes the group, its versions and its shares. A group the caller does not own answers 404.",
				Tag:  promptsTag},
			Handler: apicontract.Handle(callIf(d.DeletePromptGroup), "Unable to delete the prompt group")},
		{Method: http.MethodPut, Path: "/promptGroups/{id}/pin", Gate: GatePromptGroupEditor, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "pinChatPromptGroup", Summary: "Update the pin of a prompt group",
				Text: "Pins the group when pinned is true and unpins it when it is false, and returns the group. Sending the state the group already has changes nothing. " +
					"The pin is a property of the group, so everyone who can see the group sees it. A group the caller may only read answers 404.",
				Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.PinPromptGroup), "Unable to pin the prompt group")},
		{Method: http.MethodGet, Path: "/promptGroups/{id}/export", Gate: GatePromptGroupReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "exportChatPromptGroup", Summary: "Get an export of a prompt group",
				Text: "Sends a JSON document with the group's settings and the text of its production prompt, which POST /promptGroups/import reads. " +
					"The document is sent as an attachment, so fetch it with the Bearer header and turn the response into a blob instead of putting the URL in an <a href>. " +
					"A group with no production prompt answers 404. " + promptRoleText,
				FileTypes: []string{"application/json"}, Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.ExportPromptGroup), "Unable to export the prompt group")},
	}
}

func (m *PromptExportMetadata) UnmarshalJSON(data []byte) error {
	type current PromptExportMetadata
	wire := struct {
		current
		LegacyCreatedAt *int64 `json:"originalCreatedAt"`
	}{}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	*m = PromptExportMetadata(wire.current)
	if wire.LegacyCreatedAt != nil && m.OriginalCreatedTime == 0 {
		m.OriginalCreatedTime = apicontract.Instant(*wire.LegacyCreatedAt)
	}
	return nil
}
