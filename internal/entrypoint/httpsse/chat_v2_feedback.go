// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

func (h *feedbackHandler) chatV2Routes() []apicontract.Route {
	return chatv2.FeedbackRoutes(chatv2.Deps{CreateFeedback: h.createChatFeedback, ListFeedback: h.listChatFeedback})
}

func (h *feedbackHandler) createChatFeedback(ctx context.Context, req chatv2.CreateFeedbackRequest) (chatv2.Feedback, error) {
	details := map[string][]string{}
	if !apicontract.IsCanonicalUUID(req.TaskID) {
		details["taskId"] = []string{"must be a UUID"}
	}
	if !apicontract.IsCanonicalUUID(req.SessionID) {
		details["sessionId"] = []string{"must be a UUID"}
	}
	if req.Rating == "" {
		details["rating"] = []string{"is required"}
	}
	apicontract.CheckOneOfQuery(details, "rating", req.Rating, []string{chatv2.FeedbackRatingUp, chatv2.FeedbackRatingDown})
	if len(details) > 0 {
		return chatv2.Feedback{}, &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed, Details: details}
	}
	feedback, fail := h.recordFeedback(ctx, resolveUserIDCtx(ctx, h.core), SubmitFeedbackRequest{
		TaskID: req.TaskID, SessionID: req.SessionID, FeedbackType: req.Rating, FeedbackText: req.Comment, IgnoreShareContent: true,
	})
	if fail != nil {
		return chatv2.Feedback{}, fail.asError()
	}
	return chatFeedbackOf(feedback), nil
}

func (h *feedbackHandler) listChatFeedback(ctx context.Context, req chatv2.ListFeedbackRequest) (apicontract.List[chatv2.Feedback], error) {
	none := apicontract.List[chatv2.Feedback]{}
	details := map[string][]string{}
	taskID := uuidFilter(details, "taskId", req.TaskID)
	sessionID := uuidFilter(details, "sessionId", req.SessionID)
	apicontract.CheckOneOfQuery(details, "rating", req.Rating, []string{chatv2.FeedbackRatingUp, chatv2.FeedbackRatingDown})
	from := timeFilter(details, "fromTime", req.FromTime)
	to := timeFilter(details, "toTime", req.ToTime)
	if len(details) > 0 {
		return none, &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: apicontract.MsgInvalidQueryParam, Details: details}
	}
	userID := resolveUserIDCtx(ctx, h.core)
	filter := feedbackFilter{userID: userID, rating: req.Rating}
	if taskID != nil {
		if fail := h.checkFilterTaskOwned(ctx, *taskID, userID); fail != nil {
			return none, fail.asError()
		}
		filter.taskID = *taskID
	}
	if sessionID != nil {
		filter.sessionID = *sessionID
	}
	if from != nil {
		filter.from = *from
	}
	if to != nil {
		filter.to = *to
	}
	rows, total, fail := h.searchOwnFeedback(ctx, filter, req.Page.Size, (req.Page.Number-1)*req.Page.Size)
	if fail != nil {
		return none, fail.asError()
	}
	items := make([]chatv2.Feedback, 0, len(rows))
	for _, row := range rows {
		items = append(items, chatFeedbackOf(row))
	}
	return apicontract.List[chatv2.Feedback]{Items: items, Total: total}, nil
}

type feedbackFilter struct {
	userID    string
	taskID    string
	sessionID string
	rating    string
	from      int64
	to        int64
}

func (h *feedbackHandler) searchOwnFeedback(ctx context.Context, f feedbackFilter, limit, offset int) ([]*store.Feedback, int, *sessionFailure) {
	filter := store.FeedbackFilter{UserID: f.userID, StartDate: f.from, EndDate: f.to, TaskID: f.taskID, SessionID: f.sessionID, Rating: f.rating}
	rows, err := h.feedbackRepo.Search(ctx, filter, limit, offset)
	if err != nil {
		return nil, 0, logFailure(h.logger, http.StatusInternalServerError, msgInternalErr, "search feedback error", err)
	}
	total, err := h.feedbackRepo.CountSearch(ctx, filter)
	if err != nil {
		return nil, 0, logFailure(h.logger, http.StatusInternalServerError, msgInternalErr, "count feedback error", err)
	}
	return rows, total, nil
}

func chatFeedbackOf(f *store.Feedback) chatv2.Feedback {
	return chatv2.Feedback{
		ID: f.ID, Type: "feedback", TaskID: f.TaskID, SessionID: f.SessionID, UserID: f.UserID,
		Rating: f.Rating, Comment: f.Comment, ShareTaskContent: f.ShareContent,
		CreatedTime: apicontract.Instant(f.CreatedAt), UpdatedTime: apicontract.Instant(f.UpdatedAt),
	}
}
