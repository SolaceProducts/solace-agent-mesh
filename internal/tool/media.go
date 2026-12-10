// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tool

import "errors"

var ErrNoModelConfiguration = errors.New("no chat model configuration by that name")

var ErrModelConfigurationUnavailable = errors.New("model configuration could not be resolved")

type ImageGenerationRequest struct {
	Prompt      string
	ExtraParams map[string]any
}

type ImageEditRequest struct {
	Prompt      string
	Images      []InputImage
	ExtraParams map[string]any
}

type InputImage struct {
	Data     []byte
	MIMEType string
}

type GeneratedImages struct {
	Images []GeneratedImage
	Model  string
}

type GeneratedImage struct {
	Data     []byte
	URL      string
	MIMEType string
}

type TranscriptionRequest struct {
	Audio    []byte
	Filename string
}

type Transcription struct {
	Text  string
	Model string
}
