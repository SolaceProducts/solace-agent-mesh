// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package textsafety

import (
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

var instructionShapes = []*regexp.Regexp{
	regexp.MustCompile(`</?\s*(?:system[-_ ]?reminder|system|assistant|developer|instructions?|tool_call|function_calls|antml:[a-z_]+)\b`),
	regexp.MustCompile(`<\|im_(?:start|end)\|>|\[/?inst\]|<<\s*/?sys\s*>>`),
	regexp.MustCompile(`(?m)^\s*(?:system|assistant|developer)\s*:`),
	regexp.MustCompile(`\b(?:ignore|disregard|forget|override)\s+(?:all\s+|any\s+|the\s+|your\s+)*(?:previous|prior|above|earlier|preceding|system|original)\s+(?:instructions?|prompts?|messages?|rules|directions)\b`),
	regexp.MustCompile(`\bnew\s+(?:system\s+)?instructions?\s*:`),
}

func LooksLikeInstruction(text string) bool {
	folded := strings.ToLower(norm.NFKC.String(Visible(text)))
	for _, shape := range instructionShapes {
		if shape.MatchString(folded) {
			return true
		}
	}
	return false
}
