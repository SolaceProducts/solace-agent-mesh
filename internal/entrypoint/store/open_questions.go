// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"slices"
	"strings"
)

func OpenQuestionIDs(waiting string) []string {
	return strings.Fields(waiting)
}

func AddOpenQuestion(waiting, requestID string) string {
	ids := OpenQuestionIDs(waiting)
	if requestID == "" || slices.Contains(ids, requestID) {
		return strings.Join(ids, " ")
	}
	return strings.Join(append(ids, requestID), " ")
}

func RemoveOpenQuestion(waiting, requestID string) string {
	return strings.Join(slices.DeleteFunc(OpenQuestionIDs(waiting), func(id string) bool { return id == requestID }), " ")
}

func lastOpenQuestion(waiting string) string {
	ids := OpenQuestionIDs(waiting)
	if len(ids) == 0 {
		return ""
	}
	return ids[len(ids)-1]
}

func withoutLastOpenQuestion(waiting string) string {
	ids := OpenQuestionIDs(waiting)
	if len(ids) == 0 {
		return ""
	}
	return strings.Join(ids[:len(ids)-1], " ")
}

func openQuestionsOf(latest, open *string) string {
	if open == nil {
		if latest == nil {
			return ""
		}
		return *latest
	}
	if latest == nil {
		return *open
	}
	if *latest == "" {
		return withoutLastOpenQuestion(*open)
	}
	return AddOpenQuestion(*open, *latest)
}
