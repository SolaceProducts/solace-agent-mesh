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

const GateFeedbackOwner apicontract.Gate = "feedbackOwner"

const (
	FeedbackRatingUp   = "up"
	FeedbackRatingDown = "down"
)

var feedbackTag = apicontract.Tag{Name: "Chat Feedback", Group: tagGroup, Text: "Rate an answer with a thumbs up or down, with an optional comment, and read back the ratings the caller gave."}

type Feedback struct {
	ID               string              `json:"id" example:"0190f600-2a3b-7c4d-8e5f-6a7b8c9d0e1f"`
	Type             string              `json:"type" example:"feedback"`
	TaskID           string              `json:"taskId" example:"0190f5ee-1d2e-7f3a-9b4c-5d6e7f8a9b0c"`
	SessionID        string              `json:"sessionId" example:"0190f5ee-0a1b-7c2d-8e3f-4a5b6c7d8e9f"`
	UserID           string              `json:"userId" example:"alice@example.com"`
	Rating           string              `json:"rating" example:"up"`
	Comment          *string             `json:"comment" example:"Exactly what I needed."`
	ShareTaskContent bool                `json:"shareTaskContent" example:"false"`
	CreatedTime      apicontract.Instant `json:"createdTime"`
	UpdatedTime      apicontract.Instant `json:"updatedTime"`
}

type CreateFeedbackRequest struct {
	TaskID    string  `json:"taskId" example:"0190f5ee-1d2e-7f3a-9b4c-5d6e7f8a9b0c"`
	SessionID string  `json:"sessionId" example:"0190f5ee-0a1b-7c2d-8e3f-4a5b6c7d8e9f"`
	Rating    string  `json:"rating" example:"up"`
	Comment   *string `json:"comment" example:"Exactly what I needed."`
}

type ListFeedbackRequest struct {
	apicontract.StrictRequest

	Page apicontract.Page `json:"-"`

	TaskID    string `query:"taskId" json:"-" example:"0190f5ee-1d2e-7f3a-9b4c-5d6e7f8a9b0c"`
	SessionID string `query:"sessionId" json:"-" example:"0190f5ee-0a1b-7c2d-8e3f-4a5b6c7d8e9f"`
	Rating    string `query:"rating" json:"-" example:"down"`
	FromTime  string `query:"fromTime" json:"-" example:"2026-11-01T00:00:00.000Z"`
	ToTime    string `query:"toTime" json:"-" example:"2026-11-30T23:59:59.999Z"`
}

func FeedbackRoutes(deps Deps) []apicontract.Route {
	create := deps.CreateFeedback
	if create == nil {
		create = func(context.Context, CreateFeedbackRequest) (f Feedback, err error) { return f, nil }
	}
	list := deps.ListFeedback
	if list == nil {
		list = func(context.Context, ListFeedbackRequest) (l apicontract.List[Feedback], err error) { return l, nil }
	}
	return []apicontract.Route{
		{Method: http.MethodPost, Path: "/feedback", Gate: GateFeedbackOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatFeedback", Summary: "Create feedback",
				Text: "Rates the answer of one task with up or down and an optional comment. " +
					"The caller must own both the task and the session, and either one that is missing or belongs to another user answers 404. " +
					"Feedback cannot be changed, with one exception: feedback stored with a rating only can get its comment added once, by a second request with the same rating and a comment. " +
					"Any other second request for the same task with different content answers 409, and the same content again answers the stored feedback.",
				Errors: []int{http.StatusConflict}, Tag: feedbackTag},
			Handler: apicontract.Handle(create, "Unable to save the feedback")},
		{Method: http.MethodGet, Path: "/feedback", Gate: GateCaller, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatFeedback", Summary: "Get a list of feedback",
				Text: "Returns one page of the feedback the caller gave, newest first. " +
					"Filter by taskId, sessionId, rating, and the time the feedback was last updated with fromTime and toTime. " +
					"A taskId that is not the caller's answers 404.",
				Tag: feedbackTag},
			Handler: apicontract.Handle(list, "Unable to list the feedback")},
	}
}
