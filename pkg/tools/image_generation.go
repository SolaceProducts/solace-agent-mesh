// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	generatedViaModelConfiguration = "model_configuration"
	generatedViaDirectAPI          = "direct_api"
	imageRequestTimeout            = 60 * time.Second
	maxGeneratedImageBytes         = 50 * 1024 * 1024
)

type generatedImage struct {
	data  []byte
	url   string
	model string
	via   string
}

func (t *CreateImageFromDescriptionTool) generate(ctx context.Context, toolCtx *tool.Context, modelName, prompt string, extraParams map[string]any) (*generatedImage, *tool.Result) {
	if toolCtx != nil && toolCtx.InternalGenerateImage != nil {
		res, err := toolCtx.InternalGenerateImage(ctx, modelName, tool.ImageGenerationRequest{Prompt: prompt, ExtraParams: extraParams})
		if err == nil {
			return firstGeneratedImage(res)
		}
		if !fallsBackToDirectAPI(toolCtx, t.Name(), modelName, err, configString(t.config, "api_key") != "") {
			return nil, tool.Error("API error generating image: "+llm.SanitizeErrorText(err), llmErrorCode(err))
		}
	}
	return t.generateDirect(ctx, toolCtx, stripProviderPrefix(modelName), prompt, extraParams)
}

func firstGeneratedImage(res *tool.GeneratedImages) (*generatedImage, *tool.Result) {
	if len(res.Images) == 0 {
		return nil, tool.Error("Image generation API did not return valid image data.")
	}
	first := res.Images[0]
	return &generatedImage{data: first.Data, url: first.URL, model: res.Model, via: generatedViaModelConfiguration}, nil
}

func (t *CreateImageFromDescriptionTool) generateDirect(ctx context.Context, toolCtx *tool.Context, modelName, prompt string, extraParams map[string]any) (*generatedImage, *tool.Result) {
	apiKey := configString(t.config, "api_key")
	apiBase := configString(t.config, "api_base")
	if refused := directAPIRefusal(toolCtx, directCredential{"api_key", apiKey}, directCredential{"api_base", apiBase}); refused != nil {
		return nil, refused
	}

	payload := map[string]any{"model": modelName, "prompt": prompt}
	for k, v := range extraParams {
		payload[k] = v
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, tool.Error(fmt.Sprintf("failed to marshal request: %v", err))
	}
	apiURL := strings.TrimRight(apiBase, "/") + "/v1/images/generations"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(body))
	if err != nil {
		return nil, tool.Error(fmt.Sprintf("failed to create request: %v", err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := (&http.Client{Timeout: imageRequestTimeout}).Do(req)
	if err != nil {
		return nil, tool.Error(fmt.Sprintf("Request error generating image: %v", err))
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxGeneratedImageBytes))
	if err != nil {
		return nil, tool.Error(fmt.Sprintf("failed to read image API response: %v", err))
	}
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("API error generating image: HTTP %d", resp.StatusCode)
		if text := providerErrorText(respBody); text != "" {
			msg += ": " + text
		}
		return nil, tool.Error(msg, tool.WithErrorCode(imageAPIErrorCode(resp.StatusCode, respBody)))
	}

	var respData struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if unmarshalErr := json.Unmarshal(respBody, &respData); unmarshalErr != nil || len(respData.Data) == 0 {
		return nil, tool.Error("Image generation API did not return valid image data.")
	}
	first := respData.Data[0]
	out := &generatedImage{url: first.URL, model: modelName, via: generatedViaDirectAPI}
	if first.B64JSON != "" {
		out.data, err = base64.StdEncoding.DecodeString(first.B64JSON)
		if err != nil {
			return nil, tool.Error(fmt.Sprintf("Failed to decode base64 image data: %v", err))
		}
	}
	return out, nil
}

func (g *generatedImage) bytes(ctx context.Context) ([]byte, *tool.Result) {
	if len(g.data) > 0 {
		return g.data, nil
	}
	if g.url == "" {
		return nil, tool.Error("No valid image data (URL or b64_json) found in response.")
	}
	if !IsSafeURL(g.url, false) {
		return nil, tool.Error("image URL returned by API points to a non-public address")
	}
	imgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, g.url, nil)
	if err != nil {
		return nil, tool.Error(fmt.Sprintf("failed to create image fetch request: %v", err))
	}
	imgResp, err := newSSRFSafeClient(imageRequestTimeout, false).Do(imgReq)
	if err != nil {
		return nil, tool.Error(fmt.Sprintf("Request error fetching image: %v", err))
	}
	defer func() { _ = imgResp.Body.Close() }()
	if imgResp.StatusCode != http.StatusOK {
		return nil, tool.Error(fmt.Sprintf("HTTP error fetching image: %d", imgResp.StatusCode),
			tool.WithErrorCode(tool.HTTPFailureCode(imgResp.StatusCode)))
	}
	data, err := io.ReadAll(io.LimitReader(imgResp.Body, maxGeneratedImageBytes))
	if err != nil {
		return nil, tool.Error(fmt.Sprintf("failed to read image response body: %v", err))
	}
	if len(data) == 0 {
		return nil, tool.Error("Failed to retrieve image bytes.")
	}
	return data, nil
}
