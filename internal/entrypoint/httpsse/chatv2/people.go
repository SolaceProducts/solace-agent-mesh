// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"context"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
)

const GatePeopleSearch apicontract.Gate = "peopleSearch"

const (
	MaxPeopleSearchLength = 50
	MaxPeoplePageSize     = 25
)

var peopleTag = apicontract.Tag{Name: "Chat People", Group: tagGroup, Text: "Look up the people in the directory, for example to choose who to share a project or a prompt with."}

type ChatPerson struct {
	ID            string  `json:"id" example:"alice@example.com"`
	Type          string  `json:"type" example:"person"`
	DisplayName   *string `json:"displayName" example:"Alice Example"`
	PreferredName *string `json:"preferredName" example:"Alice"`
	WorkEmail     *string `json:"workEmail" example:"alice@example.com"`
	JobTitle      *string `json:"jobTitle" example:"Engineer"`
	Department    *string `json:"department" example:"Platform"`
	Location      *string `json:"location" example:"Ottawa"`
}

type ListPeopleRequest struct {
	apicontract.StrictRequest

	Page apicontract.Page `json:"-"`

	Search string `query:"search" json:"-" example:"alice"`
}

func PeopleRoutes(deps Deps) []apicontract.Route {
	list := deps.ListPeople
	if list == nil {
		list = func(context.Context, ListPeopleRequest) (l apicontract.List[ChatPerson], err error) { return l, nil }
	}
	return []apicontract.Route{
		{Method: http.MethodGet, Path: "/people", Gate: GatePeopleSearch, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatPeople", Summary: "Get a list of people",
				Text: "Returns the people in the directory whose name or email matches the search text. " +
					"The search is required and holds at most 50 characters, and an empty or longer one fails with 422. " +
					"The list is empty when the deployment has no directory. " +
					"Read config.peopleSearchAvailable first to know whether a directory is configured. " +
					"A page holds at most 25 people, and a larger pageSize is lowered to 25. " +
					"The directory answers one page, so every page after the first is empty.",
				Tag: peopleTag},
			Handler: apicontract.Handle(list, "Unable to search the directory")},
	}
}
