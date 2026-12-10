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
)

func (h *promptHandler) chatV2Routes() []apicontract.Route {
	return chatv2.PromptRoutes(chatv2.Deps{
		ListPromptGroupPrompts: h.listChatPromptGroupPrompts,
		CreatePrompt:           h.createChatPrompt,
		UpdatePrompt:           h.updateChatPrompt,
		MakePromptProduction:   h.makeChatPromptProduction,
		DeletePrompt:           h.deleteChatPrompt,
	})
}

func (h *promptHandler) requireLibrary() error {
	if !isPromptsEnabled(h.core) {
		return &apicontract.CallerError{Status: http.StatusNotImplemented, Message: "prompt library is not enabled"}
	}
	return nil
}

func promptFailure(fail *sessionFailure) error {
	if fail.status == http.StatusNotFound || fail.status == http.StatusForbidden {
		return chatv2.PromptNotFound()
	}
	return fail.asError()
}

func groupAccessFailure(fail *sessionFailure) error {
	if fail.status == http.StatusNotFound || fail.status == http.StatusForbidden {
		return chatv2.PromptGroupNotFound()
	}
	return fail.asError()
}

func (h *promptHandler) listChatPromptGroupPrompts(ctx context.Context, req chatv2.ListPromptGroupPromptsRequest) (apicontract.List[chatv2.Prompt], error) {
	none := apicontract.List[chatv2.Prompt]{}
	if err := h.requireLibrary(); err != nil {
		return none, err
	}
	prompts, total, fail := h.listVersionsPage(ctx, req.ID, resolveUserIDCtx(ctx, h.core), req.Page.Size, (req.Page.Number-1)*req.Page.Size)
	if fail != nil {
		return none, groupAccessFailure(fail)
	}
	items := make([]chatv2.Prompt, 0, len(prompts))
	for _, p := range prompts {
		items = append(items, chatPromptOf(p))
	}
	return apicontract.List[chatv2.Prompt]{Items: items, Total: total}, nil
}

func promptTextDetails(text string) map[string][]string {
	details := map[string][]string{}
	promptTextProblems(details, "promptText", text)
	return details
}

func (h *promptHandler) createChatPrompt(ctx context.Context, req chatv2.CreatePromptRequest) (chatv2.Prompt, error) {
	if err := h.requireLibrary(); err != nil {
		return chatv2.Prompt{}, err
	}
	if details := promptTextDetails(req.PromptText); len(details) > 0 {
		return chatv2.Prompt{}, validationFailed(details)
	}
	prompt, fail := h.createVersion(ctx, req.ID, resolveUserIDCtx(ctx, h.core), req.PromptText)
	if fail != nil {
		return chatv2.Prompt{}, groupAccessFailure(fail)
	}
	return chatPromptOf(prompt), nil
}

func (h *promptHandler) updateChatPrompt(ctx context.Context, req chatv2.UpdatePromptRequest) (chatv2.Prompt, error) {
	if err := h.requireLibrary(); err != nil {
		return chatv2.Prompt{}, err
	}
	if details := promptTextDetails(req.PromptText); len(details) > 0 {
		return chatv2.Prompt{}, validationFailed(details)
	}
	prompt, fail := h.editVersion(ctx, req.ID, resolveUserIDCtx(ctx, h.core), req.PromptText)
	if fail != nil {
		return chatv2.Prompt{}, promptFailure(fail)
	}
	return chatPromptOf(prompt), nil
}

func (h *promptHandler) makeChatPromptProduction(ctx context.Context, req apicontract.IDRequest) (chatv2.Prompt, error) {
	if err := h.requireLibrary(); err != nil {
		return chatv2.Prompt{}, err
	}
	prompt, fail := h.makeProduction(ctx, req.ID, resolveUserIDCtx(ctx, h.core))
	if fail != nil {
		return chatv2.Prompt{}, promptFailure(fail)
	}
	return chatPromptOf(prompt), nil
}

func (h *promptHandler) deleteChatPrompt(ctx context.Context, req apicontract.IDRequest) (struct{}, error) {
	if err := h.requireLibrary(); err != nil {
		return struct{}{}, err
	}
	actor, actorKnown := callerEmailCtx(ctx)
	if fail := h.deleteVersion(ctx, req.ID, resolveUserIDCtx(ctx, h.core), actor, actorKnown); fail != nil {
		return struct{}{}, promptFailure(fail)
	}
	return struct{}{}, nil
}
