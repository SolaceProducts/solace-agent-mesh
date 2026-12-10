// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const (
	msgPromptSharingDisabled    = "prompt sharing is disabled"
	msgShareValidationFailed    = "share validation failed"
	msgPromptSharingUnavailable = "prompt sharing is not configured on this entrypoint"
	msgPromptGroupNotFound      = "prompt group not found"
	msgGetPromptGroupErr        = "get prompt group error"
	msgPromptOwnerOnly          = "only the prompt-group owner can manage shares"
	msgSharingNeedsUserAccount  = "prompt sharing requires a user account"
	msgInternalErr              = "internal error"
	msgShareNotFound            = "share not found"
)

type promptShareHandler struct {
	core            *entrypoint.GatewayCore
	promptGroupRepo *store.PromptGroupRepo
	logger          *slog.Logger
}

func isPromptSharingEnabled(core *entrypoint.GatewayCore) bool {
	return core.IdentityService() != nil
}

type promptGroupOwner struct {
	userID  string
	email   string
	groupID string
}

func (h *promptShareHandler) resolveOwnedGroup(w http.ResponseWriter, r *http.Request, notOwnerStatus int) (userID, ownerEmail, groupID string, ok bool) {
	groupID = r.PathValue("id")
	if err := validatePathUUID(groupID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return "", "", "", false
	}
	owner, fail := h.ownedGroup(r.Context(), groupID, notOwnerStatus)
	if fail != nil {
		fail.write(w)
		return "", "", "", false
	}
	return owner.userID, owner.email, owner.groupID, true
}

func (h *promptShareHandler) ownedGroup(ctx context.Context, groupID string, notOwnerStatus int) (promptGroupOwner, *sessionFailure) {
	userID := strings.ToLower(resolveUserIDCtx(ctx, h.core))
	ownerEmail, emailOK := callerEmailCtx(ctx)
	if !emailOK {
		if rbac.IsSystemPrincipal(userID) {
			return promptGroupOwner{}, failSession(http.StatusForbidden, msgSharingNeedsUserAccount)
		}
		return promptGroupOwner{}, auditActorMissing(h.logger, userID, "")
	}

	group, err := h.promptGroupRepo.GetByID(ctx, groupID)
	if err != nil {
		h.logger.Error(msgGetPromptGroupErr, "groupID", groupID, "error", err)
		return promptGroupOwner{}, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	if group == nil {
		return promptGroupOwner{}, failSession(http.StatusNotFound, msgPromptGroupNotFound)
	}
	if !artifact.SameOwner(group.UserID, userID) {
		if notOwnerStatus == http.StatusNotFound {
			return promptGroupOwner{}, failSession(http.StatusNotFound, msgPromptGroupNotFound)
		}
		return promptGroupOwner{}, failSession(notOwnerStatus, msgPromptOwnerOnly)
	}
	return promptGroupOwner{userID: userID, email: ownerEmail, groupID: groupID}, nil
}

func resolveCallerEmail(r *http.Request) (string, bool) {
	return callerEmailCtx(r.Context())
}

func callerEmailCtx(ctx context.Context) (string, bool) {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok {
		return "", false
	}
	email := strings.ToLower(strings.TrimSpace(subject.Caller().Email))
	if email == "" {
		return "", false
	}
	return email, true
}

func auditActorMissing(logger *slog.Logger, userID, path string) *sessionFailure {
	errID := idgen.New()
	if logger != nil {
		logger.Error("audit actor unavailable: identity has no email claim",
			"errorId", errID, "userID", userID, "path", path)
	}
	return &sessionFailure{status: http.StatusInternalServerError, message: msgInternalErr, errorID: errID}
}

func resolveRecipientEmail(w http.ResponseWriter, r *http.Request) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(r.PathValue("recipientEmail")))
	if !looksLikeEmail(email) {
		writeError(w, http.StatusBadRequest, "recipientEmail must be a valid email address")
		return "", false
	}
	return email, true
}

var emailRegex = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

func looksLikeEmail(s string) bool { return emailRegex.MatchString(s) }

var promptRoleOfStoredLevel = map[string]string{
	accessLevelEditor: promptRoleEditor,
	accessLevelViewer: promptRoleViewer,
}

const (
	errCodeInvalidEmail        = "invalid_email"
	errCodeDuplicateEmail      = "duplicate_email"
	errCodeCannotShareWithSelf = "cannot_share_with_self"
	errCodeInvalidAccessLevel  = "invalid_access_level"
)

const maxSharesPerRequest = 100

func validateShareBatch(shares []entrypoint.ShareRequest, ownerEmail string) map[string][]string {
	errs := map[string][]string{}
	owner := strings.ToLower(strings.TrimSpace(ownerEmail))
	seen := map[string]struct{}{}
	for i, s := range shares {
		field := fmt.Sprintf("shares[%d].userEmail", i)
		email := strings.ToLower(strings.TrimSpace(s.UserEmail))
		if email == owner {
			errs[field] = append(errs[field], errCodeCannotShareWithSelf)
		}
		if !looksLikeEmail(email) {
			errs[field] = append(errs[field], errCodeInvalidEmail)
		} else if _, found := seen[email]; found {
			errs[field] = append(errs[field], errCodeDuplicateEmail)
		} else {
			seen[email] = struct{}{}
		}
		if s.AccessLevel != "" {
			if _, ok := promptRoleOfStoredLevel[s.AccessLevel]; !ok {
				levelField := fmt.Sprintf("shares[%d].accessLevel", i)
				errs[levelField] = append(errs[levelField], errCodeInvalidAccessLevel)
			}
		}
	}
	return errs
}

func writeValidationError(w http.ResponseWriter, logger *slog.Logger, msg string, errs map[string][]string) {
	errID := idgen.New()
	if logger != nil {
		logger.Warn(msg, "errorId", errID, "validationDetails", errs)
	}
	writeJSON(w, http.StatusBadRequest, ErrorResponse{
		Message:           "validation failed",
		ErrorID:           errID,
		ValidationDetails: errs,
	})
}

func (h *promptShareHandler) sharingEnabled() *sessionFailure {
	if !isPromptSharingEnabled(h.core) {
		return failSession(http.StatusNotImplemented, msgPromptSharingDisabled)
	}
	return nil
}

func (h *promptShareHandler) sharingService() (entrypoint.PromptSharingService, *sessionFailure) {
	if fail := h.sharingEnabled(); fail != nil {
		return nil, fail
	}
	svc := h.core.PromptSharing()
	if svc == nil {
		return nil, failSession(http.StatusNotImplemented, msgPromptSharingUnavailable)
	}
	return svc, nil
}

func (h *promptShareHandler) listShares(ctx context.Context, groupID string) ([]entrypoint.PromptShareResponse, *sessionFailure) {
	svc := h.core.PromptSharing()
	if svc == nil {
		return []entrypoint.PromptShareResponse{}, nil
	}
	shares, err := svc.GetShares(ctx, groupID)
	if err != nil {
		h.logger.Error("get prompt shares error", "groupID", groupID, "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	if shares == nil {
		shares = []entrypoint.PromptShareResponse{}
	}
	return shares, nil
}

func shareCountProblem(count int, allowEmpty bool) string {
	switch {
	case !allowEmpty && count == 0:
		return "shares list cannot be empty"
	case count > maxSharesPerRequest:
		return fmt.Sprintf("shares list exceeds %d entries", maxSharesPerRequest)
	}
	return ""
}

func (h *promptShareHandler) batchShare(ctx context.Context, svc entrypoint.PromptSharingService, owner promptGroupOwner, shares []entrypoint.ShareRequest) (*entrypoint.BatchPromptShareResponse, *sessionFailure) {
	resp, err := svc.BatchShare(ctx, owner.groupID, shares, owner.email)
	if errors.Is(err, entrypoint.ErrShareLimit) {
		return nil, failSession(http.StatusUnprocessableEntity, fmt.Sprintf("a prompt group can be shared with at most %d users", entrypoint.MaxPromptGroupShares))
	}
	if err != nil {
		h.logger.Error("batch share error", "groupID", owner.groupID, "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return resp, nil
}

func (h *promptShareHandler) replaceShares(ctx context.Context, svc entrypoint.PromptSharingService, owner promptGroupOwner, shares []entrypoint.ShareRequest) *sessionFailure {
	if _, err := svc.BulkReplaceShares(ctx, owner.groupID, shares, owner.email); err != nil {
		h.logger.Error("bulk replace error", "groupID", owner.groupID, "error", err)
		return failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return nil
}

func (h *promptShareHandler) updateShare(ctx context.Context, svc entrypoint.PromptSharingService, owner promptGroupOwner, recipientEmail, accessLevel string) (*entrypoint.PromptShareResponse, *sessionFailure) {
	resp, err := svc.UpdateShare(ctx, owner.groupID, recipientEmail, accessLevel, owner.email)
	if errors.Is(err, entrypoint.ErrShareNotFound) {
		return nil, failSession(http.StatusNotFound, msgShareNotFound)
	}
	if err != nil {
		h.logger.Error("update share error", "groupID", owner.groupID, "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return resp, nil
}

func (h *promptShareHandler) deleteShare(ctx context.Context, svc entrypoint.PromptSharingService, owner promptGroupOwner, recipientEmail string) *sessionFailure {
	err := svc.DeleteShare(ctx, owner.groupID, recipientEmail, owner.email)
	if errors.Is(err, entrypoint.ErrShareNotFound) {
		return failSession(http.StatusNotFound, msgShareNotFound)
	}
	if err != nil {
		h.logger.Error("delete share error", "groupID", owner.groupID, "error", err)
		return failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return nil
}

func (h *promptShareHandler) handleGetShares(w http.ResponseWriter, r *http.Request) {
	if fail := h.sharingEnabled(); fail != nil {
		fail.write(w)
		return
	}
	_, _, groupID, ok := h.resolveOwnedGroup(w, r, http.StatusNotFound)
	if !ok {
		return
	}
	shares, fail := h.listShares(r.Context(), groupID)
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, unpagedResponse(shares))
}

func (h *promptShareHandler) resolveShareMutation(w http.ResponseWriter, r *http.Request, allowEmpty bool) (svc entrypoint.PromptSharingService, owner promptGroupOwner, req entrypoint.BatchShareRequest, ok bool) {
	svc, fail := h.sharingService()
	if fail != nil {
		fail.write(w)
		return nil, owner, req, false
	}
	_, email, gid, resolved := h.resolveOwnedGroup(w, r, http.StatusForbidden)
	if !resolved {
		return nil, owner, req, false
	}

	if decErr := decodeJSON(r, &req); decErr != nil {
		badRequestFromDecode(w, decErr)
		return nil, owner, req, false
	}
	if problem := shareCountProblem(len(req.Shares), allowEmpty); problem != "" {
		writeError(w, http.StatusBadRequest, problem)
		return nil, owner, req, false
	}
	if errs := validateShareBatch(req.Shares, email); len(errs) > 0 {
		writeValidationError(w, h.logger, msgShareValidationFailed, errs)
		return nil, owner, req, false
	}
	return svc, promptGroupOwner{email: email, groupID: gid}, req, true
}

func (h *promptShareHandler) handleCreateShares(w http.ResponseWriter, r *http.Request) {
	svc, owner, req, ok := h.resolveShareMutation(w, r, false)
	if !ok {
		return
	}
	resp, fail := h.batchShare(r.Context(), svc, owner, req.Shares)
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *promptShareHandler) handleReplaceShares(w http.ResponseWriter, r *http.Request) {
	svc, owner, req, ok := h.resolveShareMutation(w, r, true)
	if !ok {
		return
	}
	if fail := h.replaceShares(r.Context(), svc, owner, req.Shares); fail != nil {
		fail.write(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *promptShareHandler) resolveSingleShareMutation(w http.ResponseWriter, r *http.Request) (svc entrypoint.PromptSharingService, owner promptGroupOwner, recipientEmail string, ok bool) {
	svc, fail := h.sharingService()
	if fail != nil {
		fail.write(w)
		return nil, owner, "", false
	}
	_, ownerEmail, gid, resolved := h.resolveOwnedGroup(w, r, http.StatusForbidden)
	if !resolved {
		return nil, owner, "", false
	}
	email, emailOK := resolveRecipientEmail(w, r)
	if !emailOK {
		return nil, owner, "", false
	}
	return svc, promptGroupOwner{email: ownerEmail, groupID: gid}, email, true
}

func (h *promptShareHandler) handleUpdateShare(w http.ResponseWriter, r *http.Request) {
	svc, owner, email, ok := h.resolveSingleShareMutation(w, r)
	if !ok {
		return
	}

	var req entrypoint.UpdatePromptShareRequest
	if decErr := decodeJSON(r, &req); decErr != nil {
		badRequestFromDecode(w, decErr)
		return
	}
	if _, ok := promptRoleOfStoredLevel[req.AccessLevel]; !ok {
		writeValidationError(w, h.logger, msgShareValidationFailed, map[string][]string{
			"accessLevel": {errCodeInvalidAccessLevel},
		})
		return
	}

	resp, fail := h.updateShare(r.Context(), svc, owner, email, req.AccessLevel)
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *promptShareHandler) handleDeleteShare(w http.ResponseWriter, r *http.Request) {
	svc, owner, email, ok := h.resolveSingleShareMutation(w, r)
	if !ok {
		return
	}
	if fail := h.deleteShare(r.Context(), svc, owner, email); fail != nil {
		fail.write(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
