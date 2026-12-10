// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
)

const GatePromptShareOwner apicontract.Gate = "promptShareOwner"
const promptSharesPath = promptGroupPath + "/shares"

const promptShareItemPath = "/promptGroups/{groupId}/shares/{id}"

const MaxPromptGroupShares = 100

type PromptGroupShare struct {
	ID            string              `json:"id" example:"0190f700-3b4c-7d5e-8f6a-7b8c9d0e1f2a"`
	Type          string              `json:"type" example:"promptGroupShare"`
	GroupID       string              `json:"groupId" example:"0190f6ff-2a3b-7c4d-8e5f-6a7b8c9d0e1f"`
	UserEmail     string              `json:"userEmail" example:"bob@example.com"`
	AccessLevel   string              `json:"accessLevel" example:"resource_viewer"`
	SharedByEmail string              `json:"sharedByEmail" example:"alice@example.com"`
	CreatedTime   apicontract.Instant `json:"createdTime"`
	UpdatedTime   apicontract.Instant `json:"updatedTime"`
}

type PromptGroupShareInput struct {
	UserEmail   string `json:"userEmail" example:"bob@example.com"`
	AccessLevel string `json:"accessLevel" example:"resource_editor"`
}

type ListPromptGroupSharesRequest struct {
	apicontract.StrictRequest

	ID   string           `path:"id" json:"-"`
	Page apicontract.Page `json:"-"`
}

type CreatePromptGroupSharesRequest struct {
	ID     string                  `path:"id" json:"-"`
	Shares []PromptGroupShareInput `json:"shares" validate:"required" example:"[{\"userEmail\":\"bob@example.com\",\"accessLevel\":\"resource_editor\"}]"`
}

type ReplacePromptGroupSharesRequest struct {
	ID     string                  `path:"id" json:"-"`
	Shares []PromptGroupShareInput `json:"shares" validate:"required" example:"[{\"userEmail\":\"bob@example.com\",\"accessLevel\":\"resource_viewer\"}]"`
}

type UpdatePromptGroupShareRequest struct {
	GroupID     string `path:"groupId" json:"-"`
	ID          string `path:"id" json:"-"`
	AccessLevel string `json:"accessLevel" validate:"required" example:"resource_viewer"`
}

type DeletePromptGroupShareRequest struct {
	apicontract.StrictRequest

	GroupID string `path:"groupId" json:"-"`
	ID      string `path:"id" json:"-"`
}

func PromptShareRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodGet, Path: promptSharesPath, Gate: GatePromptShareOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatPromptGroupShares", Summary: "Get a list of shares of a prompt group",
				Text: "Returns one page of the users the prompt group is shared with. Only the owner of the group can read its shares, and a group that belongs to someone else answers 404, the same as one that does not exist. " +
					"Answers 501 when prompt sharing is turned off.",
				Errors: []int{http.StatusNotImplemented}, Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.ListPromptGroupShares), "Unable to list the shares of the prompt group")},
		{Method: http.MethodPost, Path: promptSharesPath, Gate: GatePromptShareOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatPromptGroupShares", Summary: "Create shares of a prompt group",
				Text: "Shares the prompt group with 1 to 100 users in one request, and a group can be shared with at most 100 users in total, so a request that would take it over 100 fails with 422. A user the group is already shared with gets the new access level. Users the request does not name keep their share. " +
					"Returns the shares the call created or updated. A share with the owner's own email, a repeated email, an address that is not an email or an access level other than resource_editor or resource_viewer fails the whole request with 422. " +
					"A group that belongs to someone else answers 404. Answers 501 when prompt sharing is turned off.",
				Errors: []int{http.StatusNotImplemented}, Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.CreatePromptGroupShares), "Unable to share the prompt group")},
		{Method: http.MethodPut, Path: promptSharesPath, Gate: GatePromptShareOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "replaceChatPromptGroupShares", Summary: "Update shares of a prompt group to a new set",
				Text: "Makes the list in the request the whole set of shares of the prompt group: users it names are added or get the new access level, and every other user loses access. " +
					"An empty list revokes every share. Returns the shares the group has afterwards. The same 422 rules as for creating shares apply. " +
					"A group that belongs to someone else answers 404. Answers 501 when prompt sharing is turned off.",
				Errors: []int{http.StatusNotImplemented}, Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.ReplacePromptGroupShares), "Unable to replace the shares of the prompt group")},
		{Method: http.MethodPatch, Path: promptShareItemPath, Gate: GatePromptShareOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatPromptGroupShare", Summary: "Update a share of a prompt group",
				Text: "Changes the access level of the share with the id in the path, and returns the share. " +
					"A share the group does not have, and a group that belongs to someone else, answer 404. Answers 501 when prompt sharing is turned off.",
				Errors: []int{http.StatusNotImplemented}, Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.UpdatePromptGroupShare), "Unable to update the share of the prompt group")},
		{Method: http.MethodDelete, Path: promptShareItemPath, Gate: GatePromptShareOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatPromptGroupShare", Summary: "Delete a share of a prompt group",
				Text: "Removes the share with the id in the path, so the prompt group is no longer shared with that user. " +
					"A share the group does not have, and a group that belongs to someone else, answer 404. Answers 501 when prompt sharing is turned off.",
				Errors: []int{http.StatusNotImplemented}, Tag: promptsTag},
			Handler: apicontract.Handle(callIf(d.DeletePromptGroupShare), "Unable to delete the share of the prompt group")},
	}
}
