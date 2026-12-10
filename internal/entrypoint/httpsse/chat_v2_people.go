// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/identity"
)

func (h *peopleHandler) chatV2Routes() []apicontract.Route {
	return chatv2.PeopleRoutes(chatv2.Deps{ListPeople: h.listChatPeople})
}

func (h *peopleHandler) listChatPeople(ctx context.Context, req chatv2.ListPeopleRequest) (apicontract.List[chatv2.ChatPerson], error) {
	search := strings.TrimSpace(req.Search)
	if search == "" || utf8.RuneCountInString(search) > chatv2.MaxPeopleSearchLength {
		return apicontract.List[chatv2.ChatPerson]{}, apicontract.QueryError(http.StatusUnprocessableEntity, "search", "must hold 1 to 50 characters")
	}
	items := []chatv2.ChatPerson{}
	if req.Page.Number == 1 {
		for _, profile := range h.search(ctx, search, min(req.Page.Size, chatv2.MaxPeoplePageSize)) {
			items = append(items, chatPersonOf(profile))
		}
	}
	return apicontract.List[chatv2.ChatPerson]{Items: items, Total: len(items)}, nil
}

func chatPersonOf(p *identity.Profile) chatv2.ChatPerson {
	return chatv2.ChatPerson{
		ID:            p.ID,
		Type:          "person",
		DisplayName:   nilIfEmpty(p.DisplayName),
		PreferredName: nilIfEmpty(p.PreferredName),
		WorkEmail:     nilIfEmpty(p.WorkEmail),
		JobTitle:      nilIfEmpty(p.JobTitle),
		Department:    nilIfEmpty(p.Department),
		Location:      nilIfEmpty(p.Location),
	}
}
