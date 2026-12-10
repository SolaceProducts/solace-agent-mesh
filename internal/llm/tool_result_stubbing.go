// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"slices"
	"strings"

	"github.com/maximhq/bifrost/core/schemas"
)

const geminiToolResultStubBatchBytes = 24 * 1024

type promptPriceTier struct {
	modelPattern   string
	boundaryTokens int
}

var promptPriceTiers = []promptPriceTier{
	{modelPattern: "haiku-5-5", boundaryTokens: 100_000},
}

func PromptPriceTierTokens(model string) int {
	normalized := strings.ReplaceAll(strings.ToLower(model), ".", "-")
	for _, tier := range promptPriceTiers {
		if strings.Contains(normalized, tier.modelPattern) {
			return tier.boundaryTokens
		}
	}
	return 0
}

func ToolResultStubBatchBytes(provider, model string) int {
	if schemas.ModelProvider(provider) == schemas.Gemini || isGeminiModel(model) {
		return geminiToolResultStubBatchBytes
	}
	return 0
}

func isGeminiModel(model string) bool {
	return slices.Contains(strings.FieldsFunc(strings.ToLower(model), isModelIDSeparator), "gemini")
}
