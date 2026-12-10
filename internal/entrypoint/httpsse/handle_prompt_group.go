// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

type promptGroupHandler struct {
	core       *entrypoint.GatewayCore
	groupRepo  *store.PromptGroupRepo
	promptRepo *store.PromptRepo
	shareRepo  *store.ResourceAccessShareRepo
	logger     *slog.Logger
}

type CreatePromptGroupRequest struct {
	Name          string  `json:"name"`
	Description   *string `json:"description"`
	Category      *string `json:"category"`
	Command       *string `json:"command"`
	InitialPrompt string  `json:"initialPrompt"`
}

type UpdatePromptGroupRequest struct {
	Name          *string `json:"name"`
	Description   *string `json:"description"`
	Category      *string `json:"category"`
	Command       *string `json:"command"`
	InitialPrompt *string `json:"initialPrompt"`
}

type PromptGroupResponse struct {
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	Description        *string         `json:"description"`
	Category           *string         `json:"category"`
	Command            *string         `json:"command"`
	UserID             string          `json:"userId"`
	CreatedBy          string          `json:"createdBy"`
	AuthorName         *string         `json:"authorName"`
	ProductionPromptID *string         `json:"productionPromptId"`
	ProductionPrompt   *PromptResponse `json:"productionPrompt"`
	IsShared           bool            `json:"isShared"`
	IsPinned           bool            `json:"isPinned"`
	AccessLevel        string          `json:"accessLevel,omitempty"`
	CreatedTime        string          `json:"createdAt"`
	UpdatedTime        string          `json:"updatedAt"`
}

type PromptExportResponse struct {
	Version    string              `json:"version"`
	ExportedAt string              `json:"exportedAt"`
	Prompt     PromptExportPayload `json:"prompt"`
}

type PromptExportPayload struct {
	Name        string         `json:"name"`
	Description *string        `json:"description"`
	Category    *string        `json:"category"`
	Command     *string        `json:"command"`
	PromptText  string         `json:"promptText"`
	Metadata    map[string]any `json:"metadata"`
}

type PromptImportRequest struct {
	PromptData PromptImportData    `json:"promptData"`
	Options    PromptImportOptions `json:"options"`
}

type PromptImportData struct {
	Version    string              `json:"version"`
	ExportedAt json.RawMessage     `json:"exportedAt"`
	Prompt     PromptExportPayload `json:"prompt"`
}

type PromptImportOptions struct {
	PreserveCommand  *bool `json:"preserveCommand"`
	PreserveCategory *bool `json:"preserveCategory"`
}

type PromptImportResponse struct {
	Success       bool     `json:"success"`
	PromptGroupID string   `json:"promptGroupId"`
	Warnings      []string `json:"warnings"`
}

func isPromptsEnabled(core *entrypoint.GatewayCore) bool {
	return core.Store() != nil
}

const (
	promptGroupNameMax = 255
	promptTextMax      = 10000
	promptRoleOwner    = "owner"
	promptRoleEditor   = "editor"
	promptRoleViewer   = "viewer"
	promptRequireRead  = "read"
	promptRequireWrite = "write"
	promptRequireOwner = "delete"
)

func (h *promptGroupHandler) requireRole(ctx context.Context, groupID, userID, required string) (string, *sessionFailure) {
	role, err := resolvePromptGroupRole(ctx, h.core, h.groupRepo, h.shareRepo, groupID, userID)
	if err != nil {
		h.logger.Error("check permission error", "error", err)
		return "", failSession(http.StatusInternalServerError, msgInternalErr)
	}
	if role == "" {
		return "", failSession(http.StatusNotFound, msgPromptGroupNotFound)
	}
	switch required {
	case promptRequireWrite:
		if role == promptRoleViewer {
			return role, failSession(http.StatusForbidden, "not authorized to modify this prompt group")
		}
	case promptRequireOwner:
		if role != promptRoleOwner {
			return role, failSession(http.StatusForbidden, "not authorized to delete this prompt group")
		}
	}
	return role, nil
}

func (h *promptGroupHandler) checkPermission(r *http.Request, groupID, userID, required string) (int, string) {
	if _, fail := h.requireRole(r.Context(), groupID, userID, required); fail != nil {
		return fail.status, fail.message
	}
	return 0, ""
}

func (h *promptGroupHandler) authorizedGroup(ctx context.Context, groupID, userID, required string) (*store.PromptGroup, string, *sessionFailure) {
	role, fail := h.requireRole(ctx, groupID, userID, required)
	if fail != nil {
		return nil, "", fail
	}
	group, err := h.groupRepo.GetByID(ctx, groupID)
	if err != nil {
		h.logger.Error(msgGetPromptGroupErr, "error", err)
		return nil, "", failSession(http.StatusInternalServerError, msgInternalErr)
	}
	if group == nil {
		return nil, "", failSession(http.StatusNotFound, msgPromptGroupNotFound)
	}
	return group, role, nil
}

func resolveSharedGroupRole(ctx context.Context, groupRepo *store.PromptGroupRepo, shareRepo *store.ResourceAccessShareRepo, groupID, userID string) (string, error) {
	if shareRepo == nil {
		return "", fmt.Errorf("resolveSharedGroupRole: shareRepo not wired")
	}
	userID = strings.ToLower(userID)
	group, err := groupRepo.GetByID(ctx, groupID)
	if err != nil {
		return "", err
	}
	if group == nil {
		return "", nil
	}
	if artifact.SameOwner(group.UserID, userID) {
		return promptRoleOwner, nil
	}
	levels, err := sharedPromptGroupLevels(ctx, shareRepo, userID)
	if err != nil {
		return "", err
	}
	return promptRoleOfLevel(levels[groupID]), nil
}

func resolvePromptGroupRole(ctx context.Context, core *entrypoint.GatewayCore, groupRepo *store.PromptGroupRepo, shareRepo *store.ResourceAccessShareRepo, groupID, userID string) (string, error) {
	if isPromptSharingEnabled(core) {
		return resolveSharedGroupRole(ctx, groupRepo, shareRepo, groupID, userID)
	}
	group, err := groupRepo.GetByID(ctx, groupID)
	if err != nil {
		return "", err
	}
	if group == nil {
		return "", nil
	}
	if artifact.SameOwner(group.UserID, userID) {
		return promptRoleOwner, nil
	}
	return "", nil
}

func promptRoleOfLevel(level string) string {
	return promptRoleOfStoredLevel[level]
}

func (h *promptGroupHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	var req CreatePromptGroupRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Name == "" || len(req.Name) > promptGroupNameMax {
		writeError(w, http.StatusBadRequest, "name is required (1-255 characters)")
		return
	}
	if req.InitialPrompt == "" || len(req.InitialPrompt) > promptTextMax {
		writeError(w, http.StatusBadRequest, "initialPrompt is required (1-10000 characters)")
		return
	}

	group, prompt, fail := h.createGroup(r.Context(), resolveUserID(r, h.core), promptGroupInput{
		Name: req.Name, Description: req.Description, Category: req.Category, Command: req.Command,
		PromptText: req.InitialPrompt, CheckCommand: true,
	})
	if fail != nil {
		fail.write(w)
		return
	}

	resp := groupToResponse(group)
	pr := promptToResponse(prompt)
	resp.ProductionPrompt = &pr
	writeJSON(w, http.StatusCreated, resp)
}

type promptGroupInput struct {
	Name         string
	Description  *string
	Category     *string
	Command      *string
	AuthorName   *string
	PromptText   string
	CheckCommand bool
}

func (h *promptGroupHandler) commandTaken(ctx context.Context, command, userID, exceptGroupID string) (bool, *sessionFailure) {
	exists, err := h.groupRepo.CommandExistsForUser(ctx, command, userID, exceptGroupID)
	if err != nil {
		h.logger.Error("check command error", "error", err)
		return false, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return exists, nil
}

func noEmptyCommand(command *string) *string {
	if command != nil && *command == "" {
		return nil
	}
	return command
}

func (h *promptGroupHandler) discardGroup(ctx context.Context, groupID string) {
	if err := h.groupRepo.Delete(ctx, groupID); err != nil {
		h.logger.Error("remove half-created prompt group", "groupID", groupID, "error", err)
	}
}

func (h *promptGroupHandler) createGroup(ctx context.Context, userID string, in promptGroupInput) (*store.PromptGroup, *store.Prompt, *sessionFailure) {
	if in.CheckCommand && in.Command != nil && *in.Command != "" {
		exists, fail := h.commandTaken(ctx, *in.Command, userID, "")
		if fail != nil {
			return nil, nil, fail
		}
		if exists {
			return nil, nil, failSession(http.StatusConflict, "command already exists for this user")
		}
	}

	group := &store.PromptGroup{
		Name:        in.Name,
		Description: in.Description,
		Category:    in.Category,
		Command:     noEmptyCommand(in.Command),
		AuthorName:  in.AuthorName,
		UserID:      userID,
	}
	if err := h.groupRepo.Create(ctx, group); err != nil {
		h.logger.Error("create prompt group error", "error", err)
		return nil, nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}

	prompt := &store.Prompt{
		PromptText:  in.PromptText,
		GroupID:     group.ID,
		UserID:      userID,
		Version:     1,
		Name:        &group.Name,
		Description: group.Description,
		Category:    group.Category,
		Command:     group.Command,
	}
	if err := h.promptRepo.Create(ctx, prompt); err != nil {
		h.logger.Error("create initial prompt error", "error", err)
		h.discardGroup(ctx, group.ID)
		return nil, nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}

	group.ProductionPromptID = &prompt.ID
	if err := h.groupRepo.SetProductionPrompt(ctx, group.ID, prompt.ID); err != nil {
		h.logger.Error("set production prompt error", "error", err, "groupID", group.ID)
		h.discardGroup(ctx, group.ID)
		return nil, nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return group, prompt, nil
}

type promptGroupPage struct {
	Groups  []*store.PromptGroup
	Prompts map[string]*store.Prompt
	Levels  map[string]string
	Total   int
}

func (h *promptGroupHandler) listGroups(ctx context.Context, userID, category, search string, limit, offset int) (promptGroupPage, *sessionFailure) {
	var page promptGroupPage
	var sharedIDs []string
	if isPromptSharingEnabled(h.core) {
		levels, err := sharedPromptGroupLevels(ctx, h.shareRepo, strings.ToLower(userID))
		if err != nil {
			h.logger.Error("list shared prompt-group ids", "userID", userID, "error", err)
		}
		page.Levels = levels
		sharedIDs = make([]string, 0, len(levels))
		for id := range levels {
			sharedIDs = append(sharedIDs, id)
		}
	}

	groups, total, err := h.groupRepo.ListByUser(ctx, userID, sharedIDs, category, search, limit, offset)
	if err != nil {
		if clientCanceled(err) {
			return page, failSession(statusClientClosed, msgRequestCanceled)
		}
		h.logger.Error("list prompt groups error", "error", err)
		return page, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	page.Groups = groups
	page.Total = total
	page.Prompts = h.productionPrompts(ctx, groups)
	return page, nil
}

func (h *promptGroupHandler) productionPrompts(ctx context.Context, groups []*store.PromptGroup) map[string]*store.Prompt {
	promptIDs := make([]string, 0, len(groups))
	for _, g := range groups {
		if g.ProductionPromptID != nil {
			promptIDs = append(promptIDs, *g.ProductionPromptID)
		}
	}
	byID := make(map[string]*store.Prompt, len(promptIDs))
	if len(promptIDs) == 0 {
		return byID
	}
	prompts, err := h.promptRepo.GetByIDs(ctx, promptIDs)
	if err != nil {
		return byID
	}
	for _, p := range prompts {
		byID[p.ID] = p
	}
	return byID
}

func (h *promptGroupHandler) handleList(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	userID := resolveUserID(r, h.core)
	page, pageSize, pageErr := parsePagination(r)
	if pageErr != nil {
		writeError(w, http.StatusBadRequest, pageErr.Error())
		return
	}

	listing, fail := h.listGroups(r.Context(), userID, r.URL.Query().Get("category"), r.URL.Query().Get("search"), pageSize, (page-1)*pageSize)
	if fail != nil {
		fail.write(w)
		return
	}

	result := make([]PromptGroupResponse, 0, len(listing.Groups))
	for _, g := range listing.Groups {
		resp := groupToResponse(g)
		if g.ProductionPromptID != nil {
			if p, ok := listing.Prompts[*g.ProductionPromptID]; ok {
				pr := promptToResponse(p)
				resp.ProductionPrompt = &pr
			}
		}
		result = append(result, resp)
	}

	writeJSON(w, http.StatusOK, PaginatedResponse[PromptGroupResponse]{
		Data: result,
		Meta: PaginationMeta{Pagination: newPaginationInfo(page, pageSize, listing.Total)},
	})
}

func (h *promptGroupHandler) handleListAll(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	userID := strings.ToLower(resolveUserID(r, h.core))
	sharingEnabled := isPromptSharingEnabled(h.core)

	var sharedAccess map[string]string
	var sharedIDs []string
	if sharingEnabled {
		levels, err := sharedPromptGroupLevels(r.Context(), h.shareRepo, userID)
		if err != nil {
			h.logger.Error("list shared prompt-group access levels", "userID", userID, "error", err)
		}
		sharedAccess = levels
		sharedIDs = make([]string, 0, len(levels))
		for id := range levels {
			sharedIDs = append(sharedIDs, id)
		}
	}

	groups, err := h.groupRepo.ListAllByUser(r.Context(), userID, sharedIDs)
	if err != nil {
		writeInternalError(w, h.logger, msgInternalErr, "list all prompt groups error", err)
		return
	}

	result := make([]PromptGroupResponse, 0, len(groups))
	promptIDs := make([]string, 0)
	for _, g := range groups {
		resp := groupToResponse(g)
		if sharingEnabled {
			if artifact.SameOwner(g.UserID, userID) {
				resp.AccessLevel = "owner"
			} else if level, ok := sharedAccess[g.ID]; ok {
				resp.AccessLevel = level
			}
		}
		result = append(result, resp)
		if g.ProductionPromptID != nil {
			promptIDs = append(promptIDs, *g.ProductionPromptID)
		}
	}

	if len(promptIDs) > 0 {
		prompts, err := h.promptRepo.GetByIDs(r.Context(), promptIDs)
		if err == nil {
			promptMap := make(map[string]*store.Prompt, len(prompts))
			for _, p := range prompts {
				promptMap[p.ID] = p
			}
			for i, g := range groups {
				if g.ProductionPromptID != nil {
					if p, ok := promptMap[*g.ProductionPromptID]; ok {
						pr := promptToResponse(p)
						result[i].ProductionPrompt = &pr
					}
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, unpagedResponse(result))
}

func (h *promptGroupHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	groupID := r.PathValue("id")
	if err := validatePathUUID(groupID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := strings.ToLower(resolveUserID(r, h.core))

	if code, msg := h.checkPermission(r, groupID, userID, "read"); code != 0 {
		writeError(w, code, msg)
		return
	}

	group, err := h.groupRepo.GetByID(r.Context(), groupID)
	if err != nil {
		h.logger.Error(msgGetPromptGroupErr, "error", err)
		writeError(w, http.StatusInternalServerError, msgInternalErr)
		return
	}
	if group == nil {
		writeError(w, http.StatusNotFound, msgPromptGroupNotFound)
		return
	}

	resp := groupToResponse(group)
	if isPromptSharingEnabled(h.core) {
		if artifact.SameOwner(group.UserID, userID) {
			resp.AccessLevel = "owner"
		} else {
			levels, err := sharedPromptGroupLevels(r.Context(), h.shareRepo, userID)
			if err != nil {
				h.logger.Error("get prompt-group access level", "userID", userID, "groupID", groupID, "error", err)
			} else if lvl := levels[groupID]; lvl != "" {
				resp.AccessLevel = lvl
			}
		}
	}
	h.attachProductionPrompt(r, &resp, group)
	writeJSON(w, http.StatusOK, resp)
}

type promptGroupChanges struct {
	Name          *string
	Description   fieldChange
	Category      fieldChange
	Command       fieldChange
	InitialPrompt *string
}

func (h *promptGroupHandler) updateGroup(ctx context.Context, userID string, group *store.PromptGroup, c promptGroupChanges) *sessionFailure {
	if c.Name != nil {
		group.Name = *c.Name
	}
	if c.Description.Set {
		group.Description = c.Description.Value
	}
	if c.Category.Set {
		group.Category = c.Category.Value
	}
	if c.Command.Set {
		if fail := h.changeCommand(ctx, userID, group, c.Command.Value); fail != nil {
			return fail
		}
	}

	if c.InitialPrompt != nil && *c.InitialPrompt != "" {
		version, fail := h.createNewVersion(ctx, userID, group, *c.InitialPrompt)
		if fail != nil {
			return fail
		}
		group.ProductionPromptID = &version.ID
		if fail := h.saveGroup(ctx, group); fail != nil {
			h.discardVersion(ctx, version)
			return fail
		}
		return nil
	}
	return h.saveGroup(ctx, group)
}

func (h *promptGroupHandler) saveGroup(ctx context.Context, group *store.PromptGroup) *sessionFailure {
	if err := h.groupRepo.Update(ctx, group); err != nil {
		h.logger.Error("update prompt group error", "error", err)
		return failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return nil
}

func (h *promptGroupHandler) discardVersion(ctx context.Context, version *store.Prompt) {
	if err := h.promptRepo.Delete(context.WithoutCancel(ctx), version.ID); err != nil {
		h.logger.Error("discard unused prompt version error", "groupID", version.GroupID, "promptID", version.ID, "error", err)
	}
}

func (h *promptGroupHandler) changeCommand(ctx context.Context, userID string, group *store.PromptGroup, command *string) *sessionFailure {
	if isPromptSharingEnabled(h.core) {
		role, err := resolveSharedGroupRole(ctx, h.groupRepo, h.shareRepo, group.ID, userID)
		if err != nil {
			h.logger.Error("prompt command update role lookup error", "error", err)
			return failSession(http.StatusInternalServerError, msgInternalErr)
		}
		if role != promptRoleOwner {
			return failSession(http.StatusForbidden, "only the owner can change the chat shortcut")
		}
	}
	if command != nil && *command != "" {
		exists, fail := h.commandTaken(ctx, *command, userID, group.ID)
		if fail != nil {
			return fail
		}
		if exists {
			return failSession(http.StatusConflict, "command already exists for this user")
		}
	}
	group.Command = noEmptyCommand(command)
	return nil
}

func (h *promptGroupHandler) createNewVersion(ctx context.Context, userID string, group *store.PromptGroup, text string) (*store.Prompt, *sessionFailure) {
	maxVer, err := h.promptRepo.MaxVersion(ctx, group.ID)
	if err != nil {
		h.logger.Error("read latest prompt version error", "groupID", group.ID, "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	prompt := &store.Prompt{
		PromptText:  text,
		GroupID:     group.ID,
		UserID:      userID,
		Version:     maxVer + 1,
		Name:        &group.Name,
		Description: group.Description,
		Category:    group.Category,
		Command:     group.Command,
	}
	if err := h.promptRepo.Create(ctx, prompt); err != nil {
		h.logger.Error("create prompt version error", "error", err)
		return nil, failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return prompt, nil
}

func (h *promptGroupHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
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

	if code, msg := h.checkPermission(r, groupID, userID, "write"); code != 0 {
		writeError(w, code, msg)
		return
	}

	group, err := h.groupRepo.GetByID(r.Context(), groupID)
	if err != nil || group == nil {
		writeError(w, http.StatusNotFound, msgPromptGroupNotFound)
		return
	}

	var req UpdatePromptGroupRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Name != nil && (*req.Name == "" || len(*req.Name) > promptGroupNameMax) {
		writeError(w, http.StatusBadRequest, "name must be 1-255 characters")
		return
	}

	if fail := h.updateGroup(r.Context(), userID, group, promptGroupChanges{
		Name:          req.Name,
		Description:   changeTo(req.Description),
		Category:      changeTo(req.Category),
		Command:       changeTo(req.Command),
		InitialPrompt: req.InitialPrompt,
	}); fail != nil {
		fail.write(w)
		return
	}

	resp := groupToResponse(group)
	h.attachProductionPrompt(r, &resp, group)
	writeJSON(w, http.StatusOK, resp)
}

func (h *promptGroupHandler) setPinned(ctx context.Context, group *store.PromptGroup, pinned bool) *sessionFailure {
	group.IsPinned = pinned
	if err := h.groupRepo.Update(ctx, group); err != nil {
		h.logger.Error("toggle pin error", "error", err)
		return failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return nil
}

func (h *promptGroupHandler) handlePin(w http.ResponseWriter, r *http.Request) {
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

	if code, msg := h.checkPermission(r, groupID, userID, "write"); code != 0 {
		writeError(w, code, msg)
		return
	}

	group, err := h.groupRepo.GetByID(r.Context(), groupID)
	if err != nil || group == nil {
		writeError(w, http.StatusNotFound, msgPromptGroupNotFound)
		return
	}

	if fail := h.setPinned(r.Context(), group, !group.IsPinned); fail != nil {
		fail.write(w)
		return
	}

	resp := groupToResponse(group)
	h.attachProductionPrompt(r, &resp, group)
	writeJSON(w, http.StatusOK, resp)
}

func (h *promptGroupHandler) deleteGroup(ctx context.Context, groupID, userID, actor string, actorKnown bool) *sessionFailure {
	if fail := deleteGroupShares(ctx, h.core, h.logger, groupID, userID, actor, actorKnown); fail != nil {
		return fail
	}
	if err := h.groupRepo.Delete(ctx, groupID); err != nil {
		h.logger.Error("delete prompt group error", "error", err)
		return failSession(http.StatusInternalServerError, msgInternalErr)
	}
	return nil
}

func (h *promptGroupHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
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

	if code, msg := h.checkPermission(r, groupID, userID, "delete"); code != 0 {
		writeError(w, code, msg)
		return
	}

	actor, actorKnown := resolveCallerEmail(r)
	if fail := h.deleteGroup(r.Context(), groupID, userID, actor, actorKnown); fail != nil {
		fail.write(w)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func deleteGroupShares(ctx context.Context, core *entrypoint.GatewayCore, logger *slog.Logger, groupID, userID, actor string, actorKnown bool) *sessionFailure {
	if !isPromptSharingEnabled(core) {
		return nil
	}
	svc := core.PromptSharing()
	if svc == nil {
		return nil
	}
	if !actorKnown {
		if rbac.IsSystemPrincipal(userID) {
			return nil
		}
		return logFailure(logger, http.StatusInternalServerError, msgInternalErr, "audit actor unavailable: identity has no email claim", nil, "userID", userID)
	}
	if err := svc.DeleteAllShares(ctx, groupID, actor); err != nil {
		return logFailure(logger, http.StatusInternalServerError, msgInternalErr, "delete prompt shares error", err, "promptGroupID", groupID)
	}
	return nil
}

func (h *promptGroupHandler) exportablePrompt(ctx context.Context, group *store.PromptGroup) (*store.Prompt, *sessionFailure) {
	if group.ProductionPromptID == nil {
		return nil, failSession(http.StatusNotFound, "no production prompt set")
	}
	prompt, err := h.promptRepo.GetByID(ctx, *group.ProductionPromptID)
	if err != nil || prompt == nil {
		return nil, failSession(http.StatusNotFound, "production prompt not found")
	}
	return prompt, nil
}

func (h *promptGroupHandler) handleExport(w http.ResponseWriter, r *http.Request) {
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

	if code, msg := h.checkPermission(r, groupID, userID, "read"); code != 0 {
		writeError(w, code, msg)
		return
	}

	group, err := h.groupRepo.GetByID(r.Context(), groupID)
	if err != nil || group == nil {
		writeError(w, http.StatusNotFound, msgPromptGroupNotFound)
		return
	}

	prompt, fail := h.exportablePrompt(r.Context(), group)
	if fail != nil {
		fail.write(w)
		return
	}

	metadata := map[string]any{
		"originalVersion":   prompt.Version,
		"originalCreatedAt": prompt.CreatedAt,
	}
	if group.AuthorName != nil {
		metadata["authorName"] = *group.AuthorName
	}

	writeJSON(w, http.StatusOK, PromptExportResponse{
		Version:    promptExportVersion,
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Prompt: PromptExportPayload{
			Name:        group.Name,
			Description: group.Description,
			Category:    group.Category,
			Command:     group.Command,
			PromptText:  prompt.PromptText,
			Metadata:    metadata,
		},
	})
}

const promptExportVersion = "1.0"

type promptImport struct {
	Name             string
	Description      *string
	Category         *string
	Command          *string
	PromptText       string
	AuthorName       *string
	PreserveCommand  bool
	PreserveCategory bool
}

type promptImported struct {
	Group    *store.PromptGroup
	Prompt   *store.Prompt
	Warnings []string
}

func (h *promptGroupHandler) resolveImportedCommand(ctx context.Context, command *string, userID string, warnings *[]string) (*string, *sessionFailure) {
	cmd := *command
	exists, fail := h.commandTaken(ctx, cmd, userID, "")
	if fail != nil {
		return nil, fail
	}
	if !exists {
		return &cmd, nil
	}
	for i := 2; i <= 100; i++ {
		candidate := fmt.Sprintf("%s-%d", cmd, i)
		exists, fail = h.commandTaken(ctx, candidate, userID, "")
		if fail != nil {
			return nil, fail
		}
		if !exists {
			*warnings = append(*warnings, fmt.Sprintf("command renamed to '%s' to avoid conflict", candidate))
			return &candidate, nil
		}
	}
	*warnings = append(*warnings, "could not resolve command conflict, command removed")
	return nil, nil
}

func (h *promptGroupHandler) importGroup(ctx context.Context, userID string, in promptImport) (promptImported, *sessionFailure) {
	warnings := []string{}
	if len(in.Name) > promptGroupNameMax {
		in.Name = truncateStr(in.Name, promptGroupNameMax)
		warnings = append(warnings, "name was truncated to 255 characters")
	}
	if len(in.PromptText) > promptTextMax {
		in.PromptText = truncateStr(in.PromptText, promptTextMax)
		warnings = append(warnings, "promptText was truncated to 10000 characters")
	}

	var command *string
	if in.PreserveCommand && in.Command != nil && *in.Command != "" {
		var fail *sessionFailure
		if command, fail = h.resolveImportedCommand(ctx, in.Command, userID, &warnings); fail != nil {
			return promptImported{}, fail
		}
	}
	var category *string
	if in.PreserveCategory {
		category = in.Category
	}

	group, prompt, fail := h.createGroup(ctx, userID, promptGroupInput{
		Name: in.Name, Description: in.Description, Category: category, Command: command,
		AuthorName: in.AuthorName, PromptText: in.PromptText,
	})
	if fail != nil {
		return promptImported{}, fail
	}
	return promptImported{Group: group, Prompt: prompt, Warnings: warnings}, nil
}

func (h *promptGroupHandler) handleImport(w http.ResponseWriter, r *http.Request) {
	if !isPromptsEnabled(h.core) {
		writeError(w, http.StatusNotImplemented, "prompt library is not enabled")
		return
	}

	var req PromptImportRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.PromptData.Version != promptExportVersion {
		writeError(w, http.StatusBadRequest, "unsupported import version: "+req.PromptData.Version)
		return
	}

	pd := req.PromptData.Prompt
	in := promptImport{
		Name: pd.Name, Description: pd.Description, Category: pd.Category, Command: pd.Command, PromptText: pd.PromptText,
		PreserveCommand:  req.Options.PreserveCommand == nil || *req.Options.PreserveCommand,
		PreserveCategory: req.Options.PreserveCategory == nil || *req.Options.PreserveCategory,
	}
	if an, ok := pd.Metadata["authorName"].(string); ok {
		in.AuthorName = &an
	}

	imported, fail := h.importGroup(r.Context(), resolveUserID(r, h.core), in)
	if fail != nil {
		fail.write(w)
		return
	}

	writeJSON(w, http.StatusOK, PromptImportResponse{
		Success:       true,
		PromptGroupID: imported.Group.ID,
		Warnings:      imported.Warnings,
	})
}

func (h *promptGroupHandler) attachProductionPrompt(r *http.Request, resp *PromptGroupResponse, group *store.PromptGroup) {
	if group.ProductionPromptID == nil {
		return
	}
	prompt, err := h.promptRepo.GetByID(r.Context(), *group.ProductionPromptID)
	if err != nil || prompt == nil {
		return
	}
	pr := promptToResponse(prompt)
	resp.ProductionPrompt = &pr
}

func groupToResponse(g *store.PromptGroup) PromptGroupResponse {
	return PromptGroupResponse{
		ID:                 g.ID,
		Name:               g.Name,
		Description:        g.Description,
		Category:           g.Category,
		Command:            g.Command,
		UserID:             g.UserID,
		CreatedBy:          g.UserID,
		AuthorName:         g.AuthorName,
		ProductionPromptID: g.ProductionPromptID,
		IsShared:           g.IsShared,
		IsPinned:           g.IsPinned,
		CreatedTime:        epochMsToISO8601(g.CreatedAt),
		UpdatedTime:        epochMsToISO8601(g.UpdatedAt),
	}
}

func promptToResponse(p *store.Prompt) PromptResponse {
	return PromptResponse{
		ID:          p.ID,
		PromptText:  p.PromptText,
		GroupID:     p.GroupID,
		UserID:      p.UserID,
		CreatedBy:   p.UserID,
		Version:     p.Version,
		Name:        p.Name,
		Description: p.Description,
		Category:    p.Category,
		Command:     p.Command,
		CreatedTime: epochMsToISO8601(p.CreatedAt),
		UpdatedTime: epochMsToISO8601(p.UpdatedAt),
	}
}
