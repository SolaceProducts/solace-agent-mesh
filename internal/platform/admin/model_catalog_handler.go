// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"log/slog"
	"net/http"
	"strings"

	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/modelcatalog"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const (
	modelCatalogEntrySuffix = "/modelCatalog/entry"
	msgCatalogNoEntry       = "The model catalog has no entry for this model"
	msgCatalogQueryInvalid  = "Validation failed"
)

var modelCatalogScopes = []string{rbac.ScopeModelConfigCreate, rbac.ScopeModelConfigUpdate}

type ModelCatalogEntryResponse struct {
	DataAsOf       Timestamp             `json:"dataAsOf"`
	CatalogModelID string                `json:"catalogModelId"`
	Pricing        *platpkg.ModelPricing `json:"pricing"`
	MaxInputTokens *int                  `json:"maxInputTokens"`
}

type modelCatalogHandler struct {
	catalog *modelcatalog.Service
}

func registerBundledModelCatalogRoute(mux *http.ServeMux, logger *slog.Logger) {
	catalog, err := modelcatalog.Bundled()
	if err != nil {
		logError(logger, "bundled model catalog unreadable, price suggestions are off", "error", err)
		return
	}
	registerModelCatalogRoute(mux, catalog)
}

func registerModelCatalogRoute(mux *http.ServeMux, catalog *modelcatalog.Service) {
	h := &modelCatalogHandler{catalog: catalog}
	platpkg.HandleWebUIRoute(mux, http.MethodGet, modelCatalogEntrySuffix, requireAnyOfScope(modelCatalogScopes, h.handleEntry))
}

func (h *modelCatalogHandler) handleEntry(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	provider, modelName, modelType := query.Get("provider"), query.Get("modelName"), query.Get("modelType")
	if problems := catalogQueryProblems(provider, modelName, modelType); problems != nil {
		handleServiceError(w, &ValidationError{Message: msgCatalogQueryInvalid, Details: problems})
		return
	}
	entry, ok := h.catalog.Lookup(provider, modelName, modelType == platpkg.ModelTypeDecision)
	if !ok {
		writeError(w, http.StatusNotFound, msgCatalogNoEntry)
		return
	}
	writeJSON(w, http.StatusOK, toModelCatalogEntryResponse(entry))
}

func catalogQueryProblems(provider, modelName, modelType string) map[string][]string {
	problems := map[string][]string{}
	if provider == "" {
		problems["provider"] = []string{"required"}
	}
	if strings.TrimSpace(modelName) == "" {
		problems["modelName"] = []string{"required"}
	}
	if modelType != "" && modelType != platpkg.ModelTypeChat && modelType != platpkg.ModelTypeDecision {
		problems["modelType"] = []string{"must be chat or decision"}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

func toModelCatalogEntryResponse(entry modelcatalog.Entry) ModelCatalogEntryResponse {
	out := ModelCatalogEntryResponse{CatalogModelID: entry.CatalogModelID}
	if !entry.DataAsOf.IsZero() {
		out.DataAsOf = ToTimestamp(entry.DataAsOf.UnixMilli())
	}
	if p := entry.Pricing; p != nil {
		input, output := p.Input, p.Output
		out.Pricing = &platpkg.ModelPricing{Input: &input, Output: &output, CacheRead: p.CacheRead, CacheWrite: p.CacheWrite}
	}
	if entry.MaxInputTokens > 0 {
		limit := entry.MaxInputTokens
		out.MaxInputTokens = &limit
	}
	return out
}
