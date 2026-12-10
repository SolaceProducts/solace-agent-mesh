// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestAgentMemoryConfigIsHeldToTheRangesTheAWEEnforces(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		raw       string
		wantInMsg string
	}{
		{"negative maxEntries", `{"agentMemory":{"maxEntries":-1}}`, "below minimum"},
		{"negative digestMaxChars", `{"agentMemory":{"digestMaxChars":-5}}`, "below minimum"},
		{"negative maxTotalChars", `{"agentMemory":{"maxTotalChars":-1}}`, "below minimum"},
		{"negative maxEntryChars", `{"agentMemory":{"maxEntryChars":-1}}`, "below minimum"},
		{"negative recallLimit", `{"agentMemory":{"recallLimit":-1}}`, "below minimum"},
		{"negative searchMinScore", `{"agentMemory":{"searchMinScore":-0.1}}`, "below minimum"},
		{"minConfidence above 1", `{"agentMemory":{"decision":{"modelAlias":"jev","minConfidence":2}}}`, "above maximum"},
		{"minConfidence below 0", `{"agentMemory":{"decision":{"modelAlias":"jev","minConfidence":-0.5}}}`, "below minimum"},
		{"decision without a model alias", `{"agentMemory":{"decision":{"screenSaves":true}}}`, "modelAlias"},
		{"maxEntries above the cap", `{"agentMemory":{"maxEntries":1000000001}}`, "above maximum"},
		{"digestMaxChars above the cap", `{"agentMemory":{"digestMaxChars":1000000001}}`, "above maximum"},
		{"maxTotalChars above the cap", `{"agentMemory":{"maxTotalChars":1000000001}}`, "value 1000000001 is above maximum 1000000000"},
		{"maxEntryChars above the cap", `{"agentMemory":{"maxEntryChars":1000000001}}`, "value 1000000001 is above maximum 1000000000"},
		{"recallLimit above the cap", `{"agentMemory":{"recallLimit":1000000001}}`, "above maximum"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := validateAdditionalConfigurationsTier2(json.RawMessage(tc.raw), nil, true)
			ve, ok := errors.AsType[*ValidationError](err)
			if !ok {
				t.Fatalf("validate %s = %v, want a ValidationError", tc.raw, err)
			}
			if !containsAnyDetail(ve, tc.wantInMsg) {
				t.Errorf("validate %s details = %#v, want one containing %q", tc.raw, ve.Details, tc.wantInMsg)
			}
		})
	}
}

func TestAgentMemoryConfigInsideTheRangesIsAccepted(t *testing.T) {
	t.Parallel()
	raw := `{"agentMemory":{"enabled":true,"maxEntries":50,"recallLimit":0,"searchMinScore":0,"decision":{"modelAlias":"jev","minConfidence":1}}}`
	atTheCap := `{"agentMemory":{"digestMaxChars":1000000000,"maxEntries":1000000000,"maxTotalChars":1000000000,"maxEntryChars":1000000000,"recallLimit":1000000000}}`
	if _, err := validateAdditionalConfigurationsTier2(json.RawMessage(atTheCap), nil, true); err != nil {
		t.Errorf("validate %s = %v, want the cap itself accepted", atTheCap, err)
	}
	if _, err := validateAdditionalConfigurationsTier2(json.RawMessage(raw), nil, true); err != nil {
		t.Errorf("validate %s = %v, want it accepted", raw, err)
	}
}

func TestAgentMemoryConfigTheAgentWouldRefuseIsRefusedHereInBothModes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		raw       string
		wantInMsg string
	}{
		{"an empty model alias", `{"agentMemory":{"decision":{"modelAlias":""}}}`, "must not be empty"},
		{"a blank model alias", `{"agentMemory":{"decision":{"modelAlias":"   "}}}`, "must not be empty"},
		{"an unknown memory key", `{"agentMemory":{"writeApproval":true}}`, "agentMemory.writeApproval"},
		{"an unknown decision key", `{"agentMemory":{"decision":{"modelAlias":"jev","strict":true}}}`, "agentMemory.decision.strict"},
		{"an unknown pipeline key", `{"agentMemory":{"pipeline":{"nightly":true}}}`, "agentMemory.pipeline.nightly"},
	}
	for _, tc := range cases {
		for _, strict := range []bool{true, false} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, err := validateAdditionalConfigurationsTier2(json.RawMessage(tc.raw), nil, strict)
				ve, ok := errors.AsType[*ValidationError](err)
				if !ok {
					t.Fatalf("validate %s (strict=%v) = %v, want a ValidationError", tc.raw, strict, err)
				}
				if !containsAnyDetail(ve, tc.wantInMsg) {
					t.Errorf("validate %s details = %#v, want one containing %q", tc.raw, ve.Details, tc.wantInMsg)
				}
			})
		}
	}
}

func TestAnUnknownKeyOutsideAgentMemoryStillOnlyWarnsWhenNotStrict(t *testing.T) {
	t.Parallel()
	warnings, err := validateAdditionalConfigurationsTier2(json.RawMessage(`{"somethingNew":1}`), nil, false)
	if err != nil || len(warnings) != 1 {
		t.Errorf("validate an unknown top-level key = %v, %v; want one warning and no error", warnings, err)
	}
}
