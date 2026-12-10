// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
)

const promptNotFoundMessage = "prompt not found"

func PromptNotFound() error {
	return &apicontract.CallerError{Status: http.StatusNotFound, Message: promptNotFoundMessage}
}

type ListPromptGroupPromptsRequest struct {
	apicontract.StrictRequest

	ID   string           `path:"id" json:"-"`
	Page apicontract.Page `json:"-"`
}

type CreatePromptRequest struct {
	ID         string `path:"id" json:"-"`
	PromptText string `json:"promptText" example:"Summarize the following ticket in three bullet points."`
}

type UpdatePromptRequest struct {
	ID         string `path:"id" json:"-"`
	PromptText string `json:"promptText" example:"Summarize the following ticket in two sentences."`
}

func PromptRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodGet, Path: "/promptGroups/{id}/prompts", Gate: GatePromptGroupReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatPromptGroupPrompts", Summary: "Get a list of the prompts of a prompt group",
				Text: "Returns one page of the versions of a prompt group, newest first. The version the group serves is the one its productionPrompt names. " + promptRoleText,
				Tag:  promptsTag},
			Handler: apicontract.Handle(callIf(d.ListPromptGroupPrompts), "Unable to list the prompts")},
		{Method: http.MethodPost, Path: "/promptGroups/{id}/prompts", Gate: GatePromptGroupEditor, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatPromptGroupPrompt", Summary: "Create a prompt in a prompt group",
				Text: "Adds a new version to the group, numbered after the latest one. The new version does not become the production prompt; call PUT /prompts/{id}/production for that. " + promptRoleText,
				Tag:  promptsTag},
			Handler: apicontract.Handle(callIf(d.CreatePrompt), "Unable to create the prompt")},
		{Method: http.MethodPatch, Path: "/prompts/{id}", Gate: GatePromptGroupEditor, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatPrompt", Summary: "Update a prompt",
				Text: "Replaces the text of one version in place. To keep the old text, add a new version instead. The caller needs edit access to the group that holds the version, and anyone else gets 404.",
				Tag:  promptsTag},
			Handler: apicontract.Handle(callIf(d.UpdatePrompt), "Unable to update the prompt")},
		{Method: http.MethodPut, Path: "/prompts/{id}/production", Gate: GatePromptGroupEditor, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "makeChatPromptProduction", Summary: "Update a prompt to make it the production prompt",
				Text: "Makes this version the one its group serves. The caller needs edit access to the group that holds the version, and anyone else gets 404. Making the production prompt again changes nothing.",
				Tag:  promptsTag},
			Handler: apicontract.Handle(callIf(d.MakePromptProduction), "Unable to make the prompt the production prompt")},
		{Method: http.MethodDelete, Path: "/prompts/{id}", Gate: GatePromptGroupOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatPrompt", Summary: "Delete a prompt",
				Text: "Deletes one version. When it was the production prompt, the latest remaining version takes its place. Deleting the last version deletes the whole group and its shares. Only the owner of the group may delete, and anyone else gets 404.",
				Tag:  promptsTag},
			Handler: apicontract.Handle(callIf(d.DeletePrompt), "Unable to delete the prompt")},
	}
}
