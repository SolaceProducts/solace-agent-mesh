// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

type toolsetEventSink interface {
	HandleToolInit(ctx context.Context, prefixedToolName, description string, meta ToolInitMeta)
	HandleToolFailed(ctx context.Context, bundleName, toolName, errMsg string)
	HandleLoadFailed(ctx context.Context, pkgName string, version store.BundleVersion, reason string) bool
	IsCurrentUpload(ctx context.Context, pkgName, contentHash string) bool
}

type DBResourceEventHandler struct {
	skillSvc   *SkillService
	toolSvc    *ToolService
	toolsetSvc toolsetEventSink
	logger     *slog.Logger

	publishRuntimeState func(ctx context.Context)
}

func (h *DBResourceEventHandler) SetRuntimeStatePublisher(publish func(ctx context.Context)) {
	h.publishRuntimeState = publish
}

func NewDBResourceEventHandler(skillSvc *SkillService, toolSvc *ToolService, toolsetSvc toolsetEventSink, logger *slog.Logger) *DBResourceEventHandler {
	return &DBResourceEventHandler{
		skillSvc:   skillSvc,
		toolSvc:    toolSvc,
		toolsetSvc: toolsetSvc,
		logger:     logger,
	}
}

func (h *DBResourceEventHandler) OnToolInit(ctx context.Context, params remotetool.InitParams) {
	h.toolSvc.RecordOwner(ctx, params)
	if !h.announcesCurrentUpload(ctx, params) {
		h.logger.Debug("ignoring a tool announcement from an STR that runs another upload", "tool", params.ToolName, "kind", params.Kind)
		return
	}
	h.toolSvc.UpsertFromInit(ctx, params)

	if h.toolsetSvc == nil || params.Kind == remotetool.BundleKindSkill {
		return
	}

	var paramsJSON *string
	if params.Parameters != nil {
		b, err := json.Marshal(params.Parameters)
		if err != nil {
			h.logger.Warn("failed to marshal init params", "error", err, "tool", params.ToolName)
		} else {
			s := string(b)
			paramsJSON = &s
		}
	}

	var configSchemaJSON *string
	if len(params.ConfigSchema) > 0 {
		b, err := json.Marshal(params.ConfigSchema)
		if err != nil {
			h.logger.Warn("failed to marshal config schema", "error", err, "tool", params.ToolName)
		} else {
			s := string(b)
			configSchemaJSON = &s
		}
	}

	var capabilitiesJSON *string
	if params.Capabilities != nil {
		b, err := json.Marshal(params.Capabilities)
		if err != nil {
			h.logger.Warn("failed to marshal capabilities", "error", err, "tool", params.ToolName)
		} else {
			s := string(b)
			capabilitiesJSON = &s
		}
	}

	var authJSON *string
	if params.Auth != nil {
		b, err := json.Marshal(params.Auth)
		if err != nil {
			h.logger.Warn("failed to marshal tool-declared auth", "error", err, "tool", params.ToolName)
		} else {
			s := string(b)
			authJSON = &s
		}
	}

	h.toolsetSvc.HandleToolInit(ctx, params.ToolName, params.Description, ToolInitMeta{
		Params:           paramsJSON,
		ConfigSchema:     configSchemaJSON,
		Capabilities:     capabilitiesJSON,
		Auth:             authJSON,
		PackageToolNames: params.PackageToolNames,
		TimeoutSeconds:   params.TimeoutSeconds,
		ContentHash:      params.ContentHash,
		Bundle:           params.Bundle,
		PackageComplete:  params.PackageComplete,
	})
}

func (h *DBResourceEventHandler) OnToolFailed(ctx context.Context, params remotetool.FailedDiscoveryParams) {
	if params.Kind != "" && !params.ToolLevel {
		h.onLoadFailed(ctx, params)
		return
	}
	bundleName := params.Bundle
	if bundleName == "" {
		split, _, ok := splitToolName(params.ToolName)
		if !ok {
			return
		}
		bundleName = split
	}
	if h.toolsetSvc != nil && params.Kind != remotetool.BundleKindSkill {
		h.toolsetSvc.HandleToolFailed(ctx, bundleName, params.ToolName, params.ErrorMessage)
	}
	if h.skillSvc != nil && params.Kind != remotetool.BundleKindToolset {
		h.skillSvc.HandleToolFailed(ctx, bundleName, params.ToolName, params.ErrorMessage)
	}
}

const wholeVersionFailureSuffix = "___setup"

func failedBundleName(params remotetool.FailedDiscoveryParams) (string, bool) {
	if params.Bundle != "" {
		return params.Bundle, true
	}
	if name, ok := strings.CutSuffix(params.ToolName, wholeVersionFailureSuffix); ok && name != "" {
		return name, true
	}
	name, _, ok := splitToolName(params.ToolName)
	return name, ok
}

func (h *DBResourceEventHandler) announcesCurrentUpload(ctx context.Context, params remotetool.InitParams) bool {
	if params.ContentHash == "" {
		return true
	}
	bundleName := params.Bundle
	if bundleName == "" {
		split, _, ok := splitToolName(params.ToolName)
		if !ok {
			return false
		}
		bundleName = split
	}
	switch params.Kind {
	case remotetool.BundleKindToolset:
		return h.toolsetSvc != nil && h.toolsetSvc.IsCurrentUpload(ctx, bundleName, params.ContentHash)
	case remotetool.BundleKindSkill:
		return h.skillSvc != nil && h.skillSvc.IsCurrentUpload(ctx, bundleName, params.ContentHash)
	}
	return false
}

func (h *DBResourceEventHandler) onLoadFailed(ctx context.Context, params remotetool.FailedDiscoveryParams) {
	bundleName, ok := failedBundleName(params)
	if !ok {
		return
	}
	version := store.BundleVersion{ContentHash: params.ContentHash, UploadNumber: params.UploadNumber}
	failed := false
	switch params.Kind {
	case remotetool.BundleKindToolset:
		failed = h.toolsetSvc != nil && h.toolsetSvc.HandleLoadFailed(ctx, bundleName, version, params.ErrorMessage)
	case remotetool.BundleKindSkill:
		failed = h.skillSvc != nil && h.skillSvc.HandleLoadFailed(ctx, bundleName, version, params.ErrorMessage)
	default:
		h.logger.Debug("ignoring a failed load report that names no kind", "tool", params.ToolName)
	}
	if failed && h.publishRuntimeState != nil {
		h.publishRuntimeState(ctx)
	}
}

func (h *DBResourceEventHandler) OnToolRemoved(ctx context.Context, toolName string) {
	h.toolSvc.MarkUnavailable(ctx, toolName)
}

func (h *DBResourceEventHandler) OnSkillInit(ctx context.Context, params remotetool.SkillInitParams) {
	if h.skillSvc.UpsertFromInit(ctx, params) && h.publishRuntimeState != nil {
		h.publishRuntimeState(ctx)
	}
}

func (h *DBResourceEventHandler) OnSkillRemoved(ctx context.Context, skillName string) {
	h.skillSvc.MarkUnavailable(ctx, skillName)
}
