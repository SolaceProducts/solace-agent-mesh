// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

const jsonContentType = "application/json"

func (h *promptGroupHandler) chatV2Routes() []apicontract.Route {
	return chatv2.PromptGroupRoutes(chatv2.Deps{
		CreatePromptGroup: h.createChatPromptGroup,
		ImportPromptGroup: h.importChatPromptGroup,
		ListPromptGroups:  h.listChatPromptGroups,
		GetPromptGroup:    h.getChatPromptGroup,
		UpdatePromptGroup: h.updateChatPromptGroup,
		DeletePromptGroup: h.deleteChatPromptGroup,
		PinPromptGroup:    h.pinChatPromptGroup,
		ExportPromptGroup: h.exportChatPromptGroup,
	})
}

func (h *promptGroupHandler) callerID(ctx context.Context) string {
	return resolveUserIDCtx(ctx, h.core)
}

func (h *promptGroupHandler) requireLibrary() error {
	if !isPromptsEnabled(h.core) {
		return &apicontract.CallerError{Status: http.StatusNotImplemented, Message: "prompt library is not enabled"}
	}
	return nil
}

func promptGroupFailure(fail *sessionFailure) error {
	if fail.status == http.StatusNotFound || fail.status == http.StatusForbidden {
		return chatv2.PromptGroupNotFound()
	}
	return fail.asError()
}

func chatPromptOf(p *store.Prompt) chatv2.Prompt {
	return chatv2.Prompt{
		ID:          p.ID,
		Type:        "prompt",
		GroupID:     p.GroupID,
		Version:     p.Version,
		PromptText:  p.PromptText,
		UserID:      p.UserID,
		Name:        p.Name,
		Description: p.Description,
		Category:    p.Category,
		Command:     p.Command,
		CreatedTime: apicontract.Instant(p.CreatedAt),
		UpdatedTime: apicontract.Instant(p.UpdatedAt),
	}
}

func chatPromptGroupOf(g *store.PromptGroup, production *store.Prompt, accessLevel string) chatv2.PromptGroup {
	out := chatv2.PromptGroup{
		ID:          g.ID,
		Type:        "promptGroup",
		Name:        g.Name,
		Description: g.Description,
		Category:    g.Category,
		Command:     g.Command,
		UserID:      g.UserID,
		AuthorName:  g.AuthorName,
		IsShared:    g.IsShared,
		IsPinned:    g.IsPinned,
		CreatedTime: apicontract.Instant(g.CreatedAt),
		UpdatedTime: apicontract.Instant(g.UpdatedAt),
	}
	if production != nil {
		p := chatPromptOf(production)
		out.ProductionPrompt = &p
	}
	if accessLevel != "" {
		out.AccessLevel = &accessLevel
	}
	return out
}

func (h *promptGroupHandler) accessLevelOf(g *store.PromptGroup, userID string, levels map[string]string) string {
	if !isPromptSharingEnabled(h.core) {
		return ""
	}
	if artifact.SameOwner(g.UserID, userID) {
		return chatv2.PromptAccessOwner
	}
	return levels[g.ID]
}

func (h *promptGroupHandler) chatGroupWithPrompt(ctx context.Context, g *store.PromptGroup, accessLevel string) chatv2.PromptGroup {
	var production *store.Prompt
	if g.ProductionPromptID != nil {
		production, _ = h.promptRepo.GetByID(ctx, *g.ProductionPromptID)
	}
	return chatPromptGroupOf(g, production, accessLevel)
}

func promptTextProblems(details map[string][]string, field, text string) {
	if strings.TrimSpace(text) == "" || countUserText(text) > promptTextMax {
		details[field] = []string{"must be 1-10000 characters"}
	}
}

func promptNameProblems(details map[string][]string, name string) {
	if strings.TrimSpace(name) == "" || countUserText(name) > promptGroupNameMax {
		details["name"] = []string{"must be 1-255 characters"}
	}
}

func validationFailed(details map[string][]string) error {
	return &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed, Details: details}
}

func (h *promptGroupHandler) createChatPromptGroup(ctx context.Context, req chatv2.CreatePromptGroupRequest) (chatv2.PromptGroup, error) {
	if err := h.requireLibrary(); err != nil {
		return chatv2.PromptGroup{}, err
	}
	details := map[string][]string{}
	promptNameProblems(details, req.Name)
	promptTextProblems(details, "initialPrompt", req.InitialPrompt)
	if len(details) > 0 {
		return chatv2.PromptGroup{}, validationFailed(details)
	}
	userID := h.callerID(ctx)
	group, prompt, fail := h.createGroup(ctx, userID, promptGroupInput{
		Name: req.Name, Description: req.Description, Category: req.Category, Command: req.Command,
		PromptText: req.InitialPrompt, CheckCommand: true,
	})
	if fail != nil {
		return chatv2.PromptGroup{}, fail.asError()
	}
	return chatPromptGroupOf(group, prompt, h.accessLevelOf(group, userID, nil)), nil
}

func (h *promptGroupHandler) listChatPromptGroups(ctx context.Context, req chatv2.ListPromptGroupsRequest) (apicontract.List[chatv2.PromptGroup], error) {
	none := apicontract.List[chatv2.PromptGroup]{}
	if err := h.requireLibrary(); err != nil {
		return none, err
	}
	userID := h.callerID(ctx)
	listing, fail := h.listGroups(ctx, userID, req.Category, req.Search, req.Page.Size, (req.Page.Number-1)*req.Page.Size)
	if fail != nil {
		return none, fail.asError()
	}
	items := make([]chatv2.PromptGroup, 0, len(listing.Groups))
	for _, g := range listing.Groups {
		var production *store.Prompt
		if g.ProductionPromptID != nil {
			production = listing.Prompts[*g.ProductionPromptID]
		}
		items = append(items, chatPromptGroupOf(g, production, h.accessLevelOf(g, userID, listing.Levels)))
	}
	return apicontract.List[chatv2.PromptGroup]{Items: items, Total: listing.Total}, nil
}

var storedLevelOfRole = invertLevels(promptRoleOfStoredLevel)

func invertLevels(levelToRole map[string]string) map[string]string {
	out := make(map[string]string, len(levelToRole))
	for level, role := range levelToRole {
		out[role] = level
	}
	return out
}

func (h *promptGroupHandler) roleLevel(role string) string {
	if !isPromptSharingEnabled(h.core) {
		return ""
	}
	if level, ok := storedLevelOfRole[role]; ok {
		return level
	}
	return role
}

func (h *promptGroupHandler) getChatPromptGroup(ctx context.Context, req apicontract.IDRequest) (chatv2.PromptGroup, error) {
	if err := h.requireLibrary(); err != nil {
		return chatv2.PromptGroup{}, err
	}
	group, role, fail := h.authorizedGroup(ctx, req.ID, h.callerID(ctx), promptRequireRead)
	if fail != nil {
		return chatv2.PromptGroup{}, promptGroupFailure(fail)
	}
	return h.chatGroupWithPrompt(ctx, group, h.roleLevel(role)), nil
}

func (h *promptGroupHandler) updateChatPromptGroup(ctx context.Context, req chatv2.UpdatePromptGroupRequest) (chatv2.PromptGroup, error) {
	if err := h.requireLibrary(); err != nil {
		return chatv2.PromptGroup{}, err
	}
	details := map[string][]string{}
	name, _ := apicontract.RequiredPatch(details, "name", req.Name)
	if name != nil {
		promptNameProblems(details, *name)
	}
	initial, _ := apicontract.RequiredPatch(details, "initialPrompt", req.InitialPrompt)
	if initial != nil {
		promptTextProblems(details, "initialPrompt", *initial)
	}
	if len(details) > 0 {
		return chatv2.PromptGroup{}, validationFailed(details)
	}
	userID := h.callerID(ctx)
	group, role, fail := h.authorizedGroup(ctx, req.ID, userID, promptRequireWrite)
	if fail != nil {
		return chatv2.PromptGroup{}, promptGroupFailure(fail)
	}
	if fail := h.updateGroup(ctx, userID, group, promptGroupChanges{
		Name:          name,
		Description:   changeOf(req.Description),
		Category:      changeOf(req.Category),
		Command:       changeOf(req.Command),
		InitialPrompt: initial,
	}); fail != nil {
		return chatv2.PromptGroup{}, fail.asError()
	}
	return h.chatGroupWithPrompt(ctx, group, h.roleLevel(role)), nil
}

func (h *promptGroupHandler) deleteChatPromptGroup(ctx context.Context, req apicontract.IDRequest) (struct{}, error) {
	if err := h.requireLibrary(); err != nil {
		return struct{}{}, err
	}
	userID := h.callerID(ctx)
	if _, _, fail := h.authorizedGroup(ctx, req.ID, userID, promptRequireOwner); fail != nil {
		return struct{}{}, promptGroupFailure(fail)
	}
	actor, actorKnown := callerEmailCtx(ctx)
	return struct{}{}, h.deleteGroup(ctx, req.ID, userID, actor, actorKnown).asError()
}

const msgFieldRequired = "is required"

func (h *promptGroupHandler) pinChatPromptGroup(ctx context.Context, req chatv2.PromptGroupPinRequest) (chatv2.PromptGroup, error) {
	if err := h.requireLibrary(); err != nil {
		return chatv2.PromptGroup{}, err
	}
	if req.Pinned == nil {
		return chatv2.PromptGroup{}, invalidField("pinned", msgFieldRequired)
	}
	group, role, fail := h.authorizedGroup(ctx, req.ID, h.callerID(ctx), promptRequireWrite)
	if fail != nil {
		return chatv2.PromptGroup{}, promptGroupFailure(fail)
	}
	if fail := h.setPinned(ctx, group, *req.Pinned); fail != nil {
		return chatv2.PromptGroup{}, fail.asError()
	}
	return h.chatGroupWithPrompt(ctx, group, h.roleLevel(role)), nil
}

func (h *promptGroupHandler) exportChatPromptGroup(ctx context.Context, req apicontract.IDRequest) (apicontract.FileResponse, error) {
	if err := h.requireLibrary(); err != nil {
		return apicontract.FileResponse{}, err
	}
	group, _, fail := h.authorizedGroup(ctx, req.ID, h.callerID(ctx), promptRequireRead)
	if fail != nil {
		return apicontract.FileResponse{}, promptGroupFailure(fail)
	}
	prompt, fail := h.exportablePrompt(ctx, group)
	if fail != nil {
		return apicontract.FileResponse{}, fail.asError()
	}
	doc, err := json.MarshalIndent(chatv2.PromptExport{
		Version:    chatv2.PromptExportVersion,
		ExportedAt: apicontract.Instant(time.Now().UnixMilli()),
		Prompt: chatv2.PromptExportBody{
			Name: group.Name, Description: group.Description, Category: group.Category, Command: group.Command,
			PromptText: prompt.PromptText,
			Metadata: chatv2.PromptExportMetadata{
				OriginalVersion: prompt.Version, OriginalCreatedTime: apicontract.Instant(prompt.CreatedAt), AuthorName: group.AuthorName,
			},
		},
	}, "", "  ")
	if err != nil {
		h.logger.Error("marshal prompt export error", "error", err)
		return apicontract.FileResponse{}, fail500()
	}
	return apicontract.FileResponse{
		ContentType: jsonContentType, Filename: promptExportFilename(group.Name), Size: int64(len(doc)),
		Body: io.NopCloser(bytes.NewReader(doc)),
	}, nil
}

func promptExportFilename(groupName string) string {
	return fmt.Sprintf("prompt_%s.json", strings.ReplaceAll(groupName, " ", "_"))
}

func (h *promptGroupHandler) importChatPromptGroup(ctx context.Context, req chatv2.ImportPromptGroupRequest) (chatv2.PromptImportResult, error) {
	if err := h.requireLibrary(); err != nil {
		return chatv2.PromptImportResult{}, err
	}
	doc := req.PromptData
	if doc.Version != chatv2.PromptExportVersion {
		return chatv2.PromptImportResult{}, invalidField("promptData.version", "unsupported version "+doc.Version+", only "+chatv2.PromptExportVersion+" is read")
	}
	details := map[string][]string{}
	if strings.TrimSpace(doc.Prompt.Name) == "" {
		details["promptData.prompt.name"] = []string{msgFieldRequired}
	}
	if strings.TrimSpace(doc.Prompt.PromptText) == "" {
		details["promptData.prompt.promptText"] = []string{msgFieldRequired}
	}
	if len(details) > 0 {
		return chatv2.PromptImportResult{}, validationFailed(details)
	}
	userID := h.callerID(ctx)
	imported, fail := h.importGroup(ctx, userID, promptImport{
		Name: doc.Prompt.Name, Description: doc.Prompt.Description, Category: doc.Prompt.Category, Command: doc.Prompt.Command,
		PromptText: doc.Prompt.PromptText, AuthorName: doc.Prompt.Metadata.AuthorName,
		PreserveCommand:  req.PreserveCommand == nil || *req.PreserveCommand,
		PreserveCategory: req.PreserveCategory == nil || *req.PreserveCategory,
	})
	if fail != nil {
		return chatv2.PromptImportResult{}, fail.asError()
	}
	return chatv2.PromptImportResult{
		PromptGroup: chatPromptGroupOf(imported.Group, imported.Prompt, h.accessLevelOf(imported.Group, userID, nil)),
		Warnings:    imported.Warnings,
	}, nil
}
