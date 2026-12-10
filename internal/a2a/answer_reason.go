// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package a2a

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolaceProducts/solace-agent-mesh/internal/textsafety"
)

func AnswerReasonTooLong(reason string) bool {
	return utf8.RuneCountInString(answerReasonLine(reason)) > HILAnswerReasonMaxRunes
}

func CleanAnswerReason(reason string) string {
	runes := []rune(answerReasonLine(reason))
	if len(runes) <= HILAnswerReasonMaxRunes {
		return string(runes)
	}
	return string(runes[:HILAnswerReasonMaxRunes])
}

func answerReasonLine(reason string) string {
	return strings.Join(strings.Fields(strings.Map(controlToSpace, textsafety.Visible(reason))), " ")
}

func controlToSpace(r rune) rune {
	if unicode.IsControl(r) {
		return ' '
	}
	return r
}
