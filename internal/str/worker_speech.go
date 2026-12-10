// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/awe/bindings"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

const toolConfigSpeechModelKey = "model"

var (
	errNoSpeechModelConfiguration = errors.New("no model configuration for speech")
	errSpeechModelUnavailable     = errors.New("speech model configuration could not be resolved")
)

type toolSpeechFunc func(ctx context.Context, componentName string, inv *remotetool.InvokeParams, req *llm.SpeechRequest) (*llm.SpeechResponse, error)

func (w *Worker) synthesizeForTool(ctx context.Context, componentName string, inv *remotetool.InvokeParams, req *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	attribution := invocationSpend(inv)
	alias := operatorChosenSpeechModel(inv)
	gate := w.svc.BudgetGate()
	if err := spend.CheckBudget(gate, toolCallSpend(attribution, componentName, alias, "")); err != nil {
		return nil, err
	}
	if alias == "" {
		return nil, errNoSpeechModelConfiguration
	}
	publisher := w.spendPublisher()
	client, configID, err := w.resolveToolLLMClient(ctx, alias, nil, publisher != nil && attribution != nil)
	if err != nil {
		switch {
		case isNoModelConfiguration(err):
			w.logSpeechModelFallback(componentName, inv, alias, err)
			return nil, fmt.Errorf("%w: %q", errNoSpeechModelConfiguration, alias)
		case ctx.Err() != nil:
			return nil, err
		}
		w.speechLogger(componentName, inv).Warn("speech model configuration could not be resolved; a tool with its own key falls back to it",
			"alias", alias, "error", llm.SanitizeErrorText(err))
		return nil, fmt.Errorf("%w: %q: %w", errSpeechModelUnavailable, alias, err)
	}
	if publisher != nil && attribution == nil {
		w.noteMissingSpend(componentName, inv)
	}
	media, err := llm.AsMediaClient(spend.NewMeteredClient(client, "", publisher, gate))
	if err != nil {
		return nil, err
	}
	req.Spend = toolCallSpend(attribution, componentName, alias, configID)
	return media.Synthesize(ctx, req)
}

func (w *Worker) speechLogger(componentName string, inv *remotetool.InvokeParams) *slog.Logger {
	var traceID, taskID string
	if inv != nil {
		traceID, taskID = inv.TraceID, inv.TaskID
	}
	return w.logger.With("traceID", traceID, "taskID", taskID, "tool", componentName)
}

func (w *Worker) logSpeechModelFallback(componentName string, inv *remotetool.InvokeParams, alias string, err error) {
	logger := w.speechLogger(componentName, inv)
	if errors.Is(err, bindings.ErrNotChatModel) {
		logger.Warn("speech model names a model configuration that is not a chat model; the tool falls back to its own key", "alias", alias)
		return
	}
	logger.Debug("speech model names no model configuration; the tool falls back to its own key", "alias", alias, "error", err)
}

func operatorChosenSpeechModel(inv *remotetool.InvokeParams) string {
	if inv == nil {
		return ""
	}
	model, _ := inv.ToolConfig[toolConfigSpeechModelKey].(string)
	return strings.TrimSpace(model)
}

func isNoModelConfiguration(err error) bool {
	return errors.Is(err, errNoBindingsRegistry) ||
		errors.Is(err, bindings.ErrAliasUnbound) ||
		errors.Is(err, bindings.ErrNotChatModel)
}
