// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

type promptHandler struct {
	core       *entrypoint.GatewayCore
	groupRepo  *store.PromptGroupRepo
	promptRepo *store.PromptRepo
	shareRepo  *store.ResourceAccessShareRepo
	logger     *slog.Logger
}

type PromptResponse struct {
	ID          string  `json:"id"`
	PromptText  string  `json:"promptText"`
	GroupID     string  `json:"groupId"`
	UserID      string  `json:"userId"`
	CreatedBy   string  `json:"createdBy"`
	Version     int     `json:"version"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Category    *string `json:"category"`
	Command     *string `json:"command"`
	CreatedTime string  `json:"createdAt"`
	UpdatedTime string  `json:"updatedAt"`
}

type CreatePromptRequest struct {
	PromptText  string  `json:"promptText"`
	Description *string `json:"description,omitempty"`
}

type UpdatePromptRequest struct {
	PromptText  string  `json:"promptText"`
	Description *string `json:"description,omitempty"`
}

func (h *promptHandler) groupAccess(ctx context.Context, groupID, userID, required string) *sessionFailure {
	role, err := resolvePromptGroupRole(ctx, h.core, h.groupRepo, h.shareRepo, groupID, userID)
	if err != nil {
		h.logger.Error("check permission error", "groupID", groupID, "userID", userID, "error", err)
		return failSession(http.StatusInternalServerError, msgInternalErr)
	}
	if role == "" {
		return failSession(http.StatusNotFound, "prompt group not found")
	}
	switch required {
	case "write":
		if role == "viewer" {
			return failSession(http.StatusForbidden, "not authorized to modify this prompt group")
		}
	case "delete":
		if role != "owner" {
			return failSession(http.StatusForbidden, "not authorized to delete this prompt")
		}
	}
	return nil
}

func (h *promptHandler) promptForAccess(ctx context.Context, promptID, userID, required, action string) (*store.Prompt, *sessionFailure) {
	prompt, err := h.promptRepo.GetByID(ctx, promptID)
	if err != nil {
		h.logger.Error("fetch prompt failed", "action", action, "promptID", promptID, "userID", userID, "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	if prompt == nil {
		return nil, failSession(http.StatusNotFound, "prompt not found")
	}
	if fail := h.groupAccess(ctx, prompt.GroupID, userID, required); fail != nil {
		return nil, fail
	}
	return prompt, nil
}

func (h *promptHandler) listVersions(ctx context.Context, groupID, userID string) ([]*store.Prompt, *sessionFailure) {
	if fail := h.groupAccess(ctx, groupID, userID, "read"); fail != nil {
		return nil, fail
	}
	prompts, err := h.promptRepo.ListByGroup(ctx, groupID)
	if clientCanceled(err) {
		return nil, failSession(statusClientClosed, msgRequestCanceled)
	}
	if err != nil {
		h.logger.Error("list prompts error", "groupID", groupID, "userID", userID, "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return prompts, nil
}

func (h *promptHandler) listVersionsPage(ctx context.Context, groupID, userID string, limit, offset int) ([]*store.Prompt, int, *sessionFailure) {
	if fail := h.groupAccess(ctx, groupID, userID, "read"); fail != nil {
		return nil, 0, fail
	}
	prompts, total, err := h.promptRepo.ListByGroupPage(ctx, groupID, limit, offset)
	if clientCanceled(err) {
		return nil, 0, failSession(statusClientClosed, msgRequestCanceled)
	}
	if err != nil {
		h.logger.Error("list prompts error", "groupID", groupID, "userID", userID, "error", err)
		return nil, 0, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return prompts, total, nil
}

func (h *promptHandler) createVersion(ctx context.Context, groupID, userID, text string) (*store.Prompt, *sessionFailure) {
	if fail := h.groupAccess(ctx, groupID, userID, "write"); fail != nil {
		return nil, fail
	}
	group, err := h.groupRepo.GetByID(ctx, groupID)
	if err != nil || group == nil {
		return nil, failSession(http.StatusNotFound, "prompt group not found")
	}
	maxVer, err := h.promptRepo.MaxVersion(ctx, groupID)
	if err != nil {
		h.logger.Error("read latest prompt version error", "groupID", groupID, "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	prompt := &store.Prompt{
		PromptText:  text,
		GroupID:     groupID,
		UserID:      userID,
		Version:     maxVer + 1,
		Name:        &group.Name,
		Description: group.Description,
		Category:    group.Category,
		Command:     group.Command,
	}
	if err := h.promptRepo.Create(ctx, prompt); err != nil {
		h.logger.Error("create prompt version error", "groupID", groupID, "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return prompt, nil
}

func (h *promptHandler) editVersion(ctx context.Context, promptID, userID, text string) (*store.Prompt, *sessionFailure) {
	prompt, fail := h.promptForAccess(ctx, promptID, userID, "write", "update")
	if fail != nil {
		return nil, fail
	}
	prompt.PromptText = text
	if err := h.promptRepo.Update(ctx, prompt); err != nil {
		h.logger.Error("update prompt error", "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	group, err := h.groupRepo.GetByID(ctx, prompt.GroupID)
	if err != nil {
		h.logger.Warn("fetch group for updated_at refresh", "error", err, "groupID", prompt.GroupID)
	}
	if group != nil {
		if err := h.groupRepo.Update(ctx, group); err != nil {
			h.logger.Warn("refresh group updated_at", "error", err, "groupID", prompt.GroupID)
		}
	}
	return prompt, nil
}

func (h *promptHandler) makeProduction(ctx context.Context, promptID, userID string) (*store.Prompt, *sessionFailure) {
	prompt, fail := h.promptForAccess(ctx, promptID, userID, "write", "promote")
	if fail != nil {
		return nil, fail
	}
	if err := h.groupRepo.SetProductionPrompt(ctx, prompt.GroupID, promptID); err != nil {
		h.logger.Error("set production prompt error", "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return prompt, nil
}

func (h *promptHandler) deleteVersion(ctx context.Context, promptID, userID, actor string, actorKnown bool) *sessionFailure {
	prompt, fail := h.promptForAccess(ctx, promptID, userID, "delete", "delete")
	if fail != nil {
		return fail
	}
	count, err := h.promptRepo.CountPrompts(ctx, prompt.GroupID)
	if clientCanceled(err) {
		return failSession(statusClientClosed, msgRequestCanceled)
	}
	if err != nil {
		h.logger.Error("count prompts in group", "groupID", prompt.GroupID, "error", err)
		return failSession(http.StatusInternalServerError, msgInternalErr)
	}
	if count <= 1 {
		if fail := deleteGroupShares(ctx, h.core, h.logger, prompt.GroupID, userID, actor, actorKnown); fail != nil {
			return fail
		}
		if err = h.groupRepo.Delete(ctx, prompt.GroupID); err != nil {
			h.logger.Error("delete prompt group error", "groupID", prompt.GroupID, "error", err)
			return failSession(http.StatusInternalServerError, msgInternalErr)
		}
		return nil
	}
	group, err := h.groupRepo.GetByID(ctx, prompt.GroupID)
	if err != nil {
		h.logger.Warn("fetch group for production prompt auto-promote", "error", err, "groupID", prompt.GroupID)
	}
	if group != nil && group.ProductionPromptID != nil && *group.ProductionPromptID == promptID {
		latest, latestErr := h.promptRepo.GetLatestExcluding(ctx, prompt.GroupID, promptID)
		if latestErr != nil {
			h.logger.Warn("fetch latest prompt for auto-promote", "error", latestErr, "groupID", prompt.GroupID)
		}
		if latest != nil {
			if err := h.groupRepo.SetProductionPrompt(ctx, prompt.GroupID, latest.ID); err != nil {
				h.logger.Warn("auto-promote production prompt", "error", err, "groupID", prompt.GroupID, "promptID", latest.ID)
			}
		}
	}
	if err := h.promptRepo.Delete(ctx, promptID); err != nil {
		h.logger.Error("delete prompt error", "error", err)
		return failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return nil
}

func (h *promptHandler) handlePromptPatch(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/prompts/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	promptID := parts[0]
	suffix := ""
	if len(parts) > 1 {
		suffix = parts[1]
	}

	switch suffix {
	case "makeProduction":
		r.SetPathValue("id", promptID)
		h.handleMakeProduction(w, r)
	case "":
		r.SetPathValue("id", promptID)
		h.handleUpdate(w, r)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (h *promptHandler) handleListVersions(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	groupID := r.PathValue("id")
	if err := validatePathUUID(groupID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	prompts, fail := h.listVersions(r.Context(), groupID, userID)
	if fail != nil {
		fail.write(w)
		return
	}

	result := make([]PromptResponse, 0, len(prompts))
	for _, p := range prompts {
		result = append(result, promptToResponse(p))
	}

	writeJSON(w, http.StatusOK, unpagedResponse(result))
}

func (h *promptHandler) handleCreateVersion(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	groupID := r.PathValue("id")
	if err := validatePathUUID(groupID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	if fail := h.groupAccess(r.Context(), groupID, userID, "write"); fail != nil {
		fail.write(w)
		return
	}

	var req CreatePromptRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.PromptText == "" || len(req.PromptText) > 10000 {
		writeError(w, http.StatusBadRequest, "promptText is required (1-10000 characters)")
		return
	}

	prompt, fail := h.createVersion(r.Context(), groupID, userID, req.PromptText)
	if fail != nil {
		fail.write(w)
		return
	}

	writeJSON(w, http.StatusCreated, promptToResponse(prompt))
}

func (h *promptHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	promptID := r.PathValue("id")
	if err := validatePathUUID(promptID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	if _, fail := h.promptForAccess(r.Context(), promptID, userID, "write", "update"); fail != nil {
		fail.write(w)
		return
	}

	var req UpdatePromptRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.PromptText == "" || len(req.PromptText) > 10000 {
		writeError(w, http.StatusBadRequest, "promptText is required (1-10000 characters)")
		return
	}

	prompt, fail := h.editVersion(r.Context(), promptID, userID, req.PromptText)
	if fail != nil {
		fail.write(w)
		return
	}

	writeJSON(w, http.StatusOK, promptToResponse(prompt))
}

func (h *promptHandler) handleMakeProduction(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	promptID := r.PathValue("id")
	if err := validatePathUUID(promptID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	prompt, fail := h.makeProduction(r.Context(), promptID, userID)
	if fail != nil {
		fail.write(w)
		return
	}

	writeJSON(w, http.StatusOK, promptToResponse(prompt))
}

func (h *promptHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	promptID := r.PathValue("id")
	if err := validatePathUUID(promptID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	actor, actorKnown := resolveCallerEmail(r)
	if fail := h.deleteVersion(r.Context(), promptID, userID, actor, actorKnown); fail != nil {
		fail.write(w)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
