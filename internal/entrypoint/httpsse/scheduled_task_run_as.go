// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

const (
	runAsKey    = "runAs"
	runAsColumn = "run_as"
	enabledKey  = "enabled"
)

const msgRunAsVerifyFailed = "runAs could not be verified; try again"

func requestAuthor(ctx context.Context) *auth.Subject {
	author, _ := auth.SubjectFromContext(ctx)
	return author
}

func (h *scheduledTaskHandler) checkRunAsWrite(ctx context.Context, runAs string) *scheduledFailure {
	err := h.service.CheckRunAsWrite(ctx, requestAuthor(ctx), runAs)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, entrypoint.ErrRunAsForbidden):
		return failTask(http.StatusForbidden, err.Error())
	case errors.Is(err, entrypoint.ErrRunAsDisabled),
		errors.Is(err, entrypoint.ErrRunAsUnresolvable),
		errors.Is(err, entrypoint.ErrRunAsUnknownPrincipal),
		errors.Is(err, entrypoint.ErrRunAsPlatformTooOld),
		errors.Is(err, auth.ErrInvalidScheduledRunAs):
		return invalidTaskField(runAsKey, err.Error())
	default:
		h.logger.Warn("scheduled task runAs verification failed", "error", err)
		return failTask(http.StatusServiceUnavailable, msgRunAsVerifyFailed)
	}
}

func (h *scheduledTaskHandler) createRunAs(ctx context.Context, runAs *string) (*string, *scheduledFailure) {
	if runAs == nil || *runAs == "" {
		return nil, nil
	}
	if fail := h.checkRunAsWrite(ctx, *runAs); fail != nil {
		return nil, fail
	}
	return runAs, nil
}

func (h *scheduledTaskHandler) applyRunAsUpdate(ctx context.Context, task *store.ScheduledTask, raw map[string]json.RawMessage, fields map[string]any) *scheduledFailure {
	rawRunAs, present := raw[runAsKey]
	if present {
		var runAs *string
		if err := json.Unmarshal(rawRunAs, &runAs); err != nil {
			return invalidTaskField(runAsKey, "runAs must be a string or null")
		}
		if runAs == nil || *runAs == "" {
			fields[runAsColumn] = nil
			return nil
		}
		if fail := h.checkRunAsWrite(ctx, *runAs); fail != nil {
			return fail
		}
		fields[runAsColumn] = runAs
		return nil
	}
	if !editsBeyondEnabled(raw) {
		return nil
	}
	if err := entrypoint.CheckRunAsTaskEdit(requestAuthor(ctx), task); err != nil {
		return failTask(http.StatusForbidden, err.Error())
	}
	return nil
}

func editsBeyondEnabled(raw map[string]json.RawMessage) bool {
	for key := range raw {
		if key != enabledKey {
			return true
		}
	}
	return false
}
