// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import "github.com/SolaceProducts/solace-agent-mesh/internal/llm"

const genAIProviderOther = "_OTHER"

var semconvProviderNames = map[string]string{
	"azure":          "azure.ai.openai",
	"bedrock":        "aws.bedrock",
	"bedrock_mantle": "aws.bedrock",
	"gemini":         "gcp.gemini",
	"mistral":        "mistral_ai",
	"vertex":         "gcp.vertex_ai",
	"xai":            "x_ai",
}

func genAIProviderName(provider string) string {
	label := llm.ProviderLabel(provider)
	switch label {
	case "":
		return ""
	case llm.ProviderOther:
		return genAIProviderOther
	}
	if name, ok := semconvProviderNames[label]; ok {
		return name
	}
	return label
}
