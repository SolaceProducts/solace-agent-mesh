// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package a2a

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanAnswerReason_KeepsOneVisibleLineOfAtMostTheLimit(t *testing.T) {
	long := strings.Repeat("é", HILAnswerReasonMaxRunes+3)
	for name, tc := range map[string]struct{ in, want string }{
		"plain text":                 {in: "wrong recipient", want: "wrong recipient"},
		"lines and tabs collapse":    {in: "  wrong\n\trecipient \r\n", want: "wrong recipient"},
		"invisible text is gone":     {in: "wrong\u200b \u202erecipient", want: "wrong recipient"},
		"only invisible text":        {in: "\u200b\u2060", want: ""},
		"NUL becomes a space":        {in: "wrong\u0000recipient", want: "wrong recipient"},
		"ESC becomes a space":        {in: "wrong\u001b[31mrecipient", want: "wrong [31mrecipient"},
		"DEL becomes a space":        {in: "wrong\u007frecipient", want: "wrong recipient"},
		"C1 control becomes a space": {in: "wrong\u009brecipient", want: "wrong recipient"},
		"only controls":              {in: "\u0000\u0007\u009b", want: ""},
		"exactly the limit stays":    {in: long[:2*HILAnswerReasonMaxRunes], want: long[:2*HILAnswerReasonMaxRunes]},
		"over the limit is clipped":  {in: long, want: long[:2*HILAnswerReasonMaxRunes]},
	} {
		t.Run(name, func(t *testing.T) {
			if got := CleanAnswerReason(tc.in); got != tc.want {
				t.Errorf("CleanAnswerReason(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAnswerReasonTooLong_CountsTheCleanedRunes(t *testing.T) {
	limit := strings.Repeat("é", HILAnswerReasonMaxRunes)
	if AnswerReasonTooLong(limit + "\n\n   \u200b") {
		t.Error("a reason at the limit once cleaned was called too long")
	}
	if !AnswerReasonTooLong(limit + "x") {
		t.Error("a reason one rune over the limit was accepted")
	}
	if utf8.RuneCountInString(CleanAnswerReason(limit+"x")) != HILAnswerReasonMaxRunes {
		t.Error("the clipped reason is not exactly the limit")
	}
}

func TestUserInputResponseData_ReasonIsOptionalOnTheWire(t *testing.T) {
	without, err := json.Marshal(UserInputResponseData{RequestID: "r1", Status: "answered"})
	if err != nil || strings.Contains(string(without), "reason") {
		t.Errorf("payload = %s (%v), want no reason key when there is none", without, err)
	}
	var got UserInputResponseData
	if err := json.Unmarshal([]byte(`{"request_id":"r1","status":"answered","reason":"not now"}`), &got); err != nil || got.RequestID != "r1" || got.Reason != "not now" {
		t.Errorf("got %+v (%v), want the reason read", got, err)
	}
}
