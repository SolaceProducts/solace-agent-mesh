// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
)

const msgShareAccessLevel = "must be resource_editor or resource_viewer"

var shareProblemText = map[string]string{
	errCodeInvalidEmail:        "must be an email address",
	errCodeDuplicateEmail:      "must not repeat an email that is earlier in the list",
	errCodeCannotShareWithSelf: "must not be the email of the owner of the group",
	errCodeInvalidAccessLevel:  msgShareAccessLevel,
}

func (h *promptShareHandler) chatV2Routes() []apicontract.Route {
	return chatv2.PromptShareRoutes(chatv2.Deps{
		ListPromptGroupShares:    h.listChatPromptGroupShares,
		CreatePromptGroupShares:  h.createChatPromptGroupShares,
		ReplacePromptGroupShares: h.replaceChatPromptGroupShares,
		UpdatePromptGroupShare:   h.updateChatPromptGroupShare,
		DeletePromptGroupShare:   h.deleteChatPromptGroupShare,
	})
}

func promptShareFailure(fail *sessionFailure) error {
	if fail.status == http.StatusNotFound && fail.message == msgPromptGroupNotFound {
		return chatv2.PromptGroupNotFound()
	}
	return fail.asError()
}

func chatShareOf(groupID string, s entrypoint.PromptShareResponse) chatv2.PromptGroupShare {
	return chatv2.PromptGroupShare{
		ID:            s.ID,
		Type:          "promptGroupShare",
		GroupID:       groupID,
		UserEmail:     s.UserEmail,
		AccessLevel:   s.AccessLevel,
		SharedByEmail: s.SharedByEmail,
		CreatedTime:   shareInstant(s.CreatedAt),
		UpdatedTime:   shareInstant(s.UpdatedAt),
	}
}

func shareInstant(s string) apicontract.Instant {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return apicontract.Instant(t.UnixMilli())
}

func chatSharesOf(groupID string, shares []entrypoint.PromptShareResponse) []chatv2.PromptGroupShare {
	out := make([]chatv2.PromptGroupShare, len(shares))
	for i, s := range shares {
		out[i] = chatShareOf(groupID, s)
	}
	return out
}

func (h *promptShareHandler) ownedChatGroup(ctx context.Context, groupID string) (entrypoint.PromptSharingService, promptGroupOwner, error) {
	svc, fail := h.sharingService()
	if fail != nil {
		return nil, promptGroupOwner{}, fail.asError()
	}
	owner, fail := h.ownedGroup(ctx, groupID, http.StatusNotFound)
	if fail != nil {
		return nil, promptGroupOwner{}, promptShareFailure(fail)
	}
	return svc, owner, nil
}

func validateChatShares(in []chatv2.PromptGroupShareInput, ownerEmail string, allowEmpty bool) ([]entrypoint.ShareRequest, error) {
	details := map[string][]string{}
	if problem := shareCountProblem(len(in), allowEmpty); problem != "" {
		details["shares"] = []string{problem}
	}
	shares := make([]entrypoint.ShareRequest, len(in))
	for i, s := range in {
		if _, ok := promptRoleOfStoredLevel[s.AccessLevel]; !ok {
			field := fmt.Sprintf("shares[%d].accessLevel", i)
			details[field] = append(details[field], msgShareAccessLevel)
		}
		shares[i] = entrypoint.ShareRequest{UserEmail: s.UserEmail, AccessLevel: s.AccessLevel}
	}
	for field, codes := range validateShareBatch(shares, ownerEmail) {
		for _, code := range codes {
			details[field] = append(details[field], shareProblemText[code])
		}
	}
	if len(details) > 0 {
		return nil, &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed, Details: details}
	}
	return shares, nil
}

func (h *promptShareHandler) listChatPromptGroupShares(ctx context.Context, req chatv2.ListPromptGroupSharesRequest) (apicontract.List[chatv2.PromptGroupShare], error) {
	none := apicontract.List[chatv2.PromptGroupShare]{}
	if _, _, err := h.ownedChatGroup(ctx, req.ID); err != nil {
		return none, err
	}
	shares, fail := h.listShares(ctx, req.ID)
	if fail != nil {
		return none, fail.asError()
	}
	page := apicontract.PageOf(chatSharesOf(req.ID, shares), req.Page)
	return page, nil
}

func (h *promptShareHandler) createChatPromptGroupShares(ctx context.Context, req chatv2.CreatePromptGroupSharesRequest) (apicontract.CreatedCollection[chatv2.PromptGroupShare], error) {
	none := apicontract.CreatedCollection[chatv2.PromptGroupShare]{}
	svc, owner, err := h.ownedChatGroup(ctx, req.ID)
	if err != nil {
		return none, err
	}
	shares, err := validateChatShares(req.Shares, owner.email, false)
	if err != nil {
		return none, err
	}
	resp, fail := h.batchShare(ctx, svc, owner, shares)
	if fail != nil {
		return none, fail.asError()
	}
	byEmail := make(map[string]entrypoint.PromptShareResponse, len(shares))
	for _, s := range append(resp.Created, resp.Updated...) {
		byEmail[s.UserEmail] = s
	}
	out := make([]chatv2.PromptGroupShare, 0, len(shares))
	for _, s := range shares {
		if stored, ok := byEmail[strings.ToLower(strings.TrimSpace(s.UserEmail))]; ok {
			out = append(out, chatShareOf(req.ID, stored))
		}
	}
	return apicontract.CreatedCollection[chatv2.PromptGroupShare]{Items: out}, nil
}

func (h *promptShareHandler) replaceChatPromptGroupShares(ctx context.Context, req chatv2.ReplacePromptGroupSharesRequest) (apicontract.Collection[chatv2.PromptGroupShare], error) {
	none := apicontract.Collection[chatv2.PromptGroupShare]{}
	svc, owner, err := h.ownedChatGroup(ctx, req.ID)
	if err != nil {
		return none, err
	}
	shares, err := validateChatShares(req.Shares, owner.email, true)
	if err != nil {
		return none, err
	}
	if fail := h.replaceShares(ctx, svc, owner, shares); fail != nil {
		return none, fail.asError()
	}
	current, fail := h.listShares(ctx, req.ID)
	if fail != nil {
		return none, fail.asError()
	}
	return apicontract.Collection[chatv2.PromptGroupShare]{Items: chatSharesOf(req.ID, current)}, nil
}

func (h *promptShareHandler) shareEmailByID(ctx context.Context, groupID, shareID string) (string, error) {
	shares, fail := h.listShares(ctx, groupID)
	if fail != nil {
		return "", fail.asError()
	}
	for _, s := range shares {
		if s.ID == shareID {
			return strings.ToLower(strings.TrimSpace(s.UserEmail)), nil
		}
	}
	return "", failSession(http.StatusNotFound, msgShareNotFound).asError()
}

func (h *promptShareHandler) updateChatPromptGroupShare(ctx context.Context, req chatv2.UpdatePromptGroupShareRequest) (chatv2.PromptGroupShare, error) {
	svc, owner, err := h.ownedChatGroup(ctx, req.GroupID)
	if err != nil {
		return chatv2.PromptGroupShare{}, err
	}
	email, err := h.shareEmailByID(ctx, req.GroupID, req.ID)
	if err != nil {
		return chatv2.PromptGroupShare{}, err
	}
	if _, ok := promptRoleOfStoredLevel[req.AccessLevel]; !ok {
		return chatv2.PromptGroupShare{}, invalidField("accessLevel", msgShareAccessLevel)
	}
	resp, fail := h.updateShare(ctx, svc, owner, email, req.AccessLevel)
	if fail != nil {
		return chatv2.PromptGroupShare{}, fail.asError()
	}
	return chatShareOf(req.GroupID, *resp), nil
}

func (h *promptShareHandler) deleteChatPromptGroupShare(ctx context.Context, req chatv2.DeletePromptGroupShareRequest) (struct{}, error) {
	svc, owner, err := h.ownedChatGroup(ctx, req.GroupID)
	if err != nil {
		return struct{}{}, err
	}
	email, err := h.shareEmailByID(ctx, req.GroupID, req.ID)
	if err != nil {
		return struct{}{}, err
	}
	return struct{}{}, h.deleteShare(ctx, svc, owner, email).asError()
}
