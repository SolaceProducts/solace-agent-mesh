// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

type taskBuilderHandler struct {
	assistant *taskBuilderAssistant
	core      *entrypoint.GatewayCore
	logger    *slog.Logger
}

func newTaskBuilderHandler(core *entrypoint.GatewayCore, logger *slog.Logger) *taskBuilderHandler {
	if core.ScheduledTasks() == nil || !gatewayHasLLM(core) {
		return nil
	}
	return &taskBuilderHandler{
		assistant: &taskBuilderAssistant{logger: logger},
		core:      core,
		logger:    logger,
	}
}

func (h *taskBuilderHandler) requestSpendFor(ctx context.Context, surface string, model generalModel) *llm.SpendAttribution {
	caller, _ := auth.SubjectFromContext(ctx)
	return h.core.RequestSpend(caller, resolveUserIDCtx(ctx, h.core), surface,
		spend.SurfaceTaskBuilder, model.spendKey, model.configID, "")
}

func (h *taskBuilderHandler) converse(ctx context.Context, req *TaskBuilderChatRequest, surface string) (*TaskBuilderChatResponse, *scheduledFailure) {
	if strings.TrimSpace(req.Message) == "" {
		return nil, invalidTaskField("message", "message is required")
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	model := resolveGeneralModel(ctx, h.core)
	resp, err := h.assistant.processMessage(ctx, req, model, h.requestSpendFor(ctx, surface, model))
	if err != nil {
		logAssistantLLMFailure(h.logger, "task builder LLM error", err)
		refusal := entrypoint.BudgetRefusalText(err)
		return &TaskBuilderChatResponse{
			Message:     cmp.Or(refusal, "Something went wrong while processing that. Please try again."),
			TaskUpdates: map[string]any{},
			Confidence:  0.0,
			ReadyToSave: false,
			IsError:     true,
			IsWarning:   refusal != "",
		}, nil
	}
	return resp, nil
}

func (h *taskBuilderHandler) checkConflict(ctx context.Context, req *ValidateConflictRequest, surface string) *ValidateConflictResponse {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	model := resolveGeneralModel(ctx, h.core)
	return h.assistant.validateConflict(ctx, req, model, h.requestSpendFor(ctx, surface, model))
}

func (h *taskBuilderHandler) handleChat(w http.ResponseWriter, r *http.Request) {
	var req TaskBuilderChatRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	resp, fail := h.converse(r.Context(), &req, httputil.ClientSurface(r))
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *taskBuilderHandler) handleGreeting(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.assistant.greeting())
}

func (h *taskBuilderHandler) handleValidateConflict(w http.ResponseWriter, r *http.Request) {
	var req ValidateConflictRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.checkConflict(r.Context(), &req, httputil.ClientSurface(r)))
}
