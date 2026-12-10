// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type directCredential struct {
	name  string
	value string
}

func directAPIRefusal(toolCtx *tool.Context, credentials ...directCredential) *tool.Result {
	for _, c := range credentials {
		if c.value == "" {
			return tool.Error(fmt.Sprintf("'%s' configuration is missing in tool_config.", c.name))
		}
	}
	return spendBudgetRefusal(toolCtx)
}

func spendBudgetRefusal(toolCtx *tool.Context) *tool.Result {
	if toolCtx == nil || toolCtx.CheckSpendBudget == nil {
		return nil
	}
	if err := toolCtx.CheckSpendBudget(); err != nil {
		return tool.Error(err.Error())
	}
	return nil
}

func fallsBackToDirectAPI(toolCtx *tool.Context, toolName, model string, err error, hasOwnKey bool) bool {
	switch {
	case errors.Is(err, tool.ErrNoModelConfiguration):
		return true
	case errors.Is(err, tool.ErrModelConfigurationUnavailable) && hasOwnKey:
		slog.Default().With("logger_name", toolName, "traceID", toolTraceID(toolCtx)).Warn(
			"model configuration could not be resolved; calling the provider with the tool's own key",
			"model", model, "error", llm.SanitizeErrorText(err))
		return true
	}
	return false
}
