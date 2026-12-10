// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package notify

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/notify/store"
)

func TestApproverSet_ADeclineCarriesItsReasonToTheRequesterTheRecordAndTheOtherApprovers(t *testing.T) {
	h := newApproverHarness(t, true)
	const requestID = "hil-approval-declined-with-reason"
	sink := requesterSink(t, h.brk, "reason-sink", a2a.NotifyResponseTopic(h.ns, "ops-agent", requestID))
	publishApproverRequest(t, h, newApproverSetRequest(h.ns, requestID, &a2a.NotifyApprovers{UserIDs: []string{aliceLogin, bobLogin}}))
	aliceRow := h.promptRow(t, aliceLogin, requestID)
	h.promptRow(t, bobLogin, requestID)

	body := `{"status":"answered","data":{"approved":false},"reason":"  wrong\nrecipient\u200b "}`
	if rr := h.respond(aliceLogin, aliceRow.ID, body); rr.Code != http.StatusNoContent {
		t.Fatalf("alice respond = %d, body=%s", rr.Code, rr.Body.String())
	}

	got := sink(3 * time.Second)
	if got == nil || got.Reason != "wrong recipient" {
		t.Fatalf("routed = %+v, want the cleaned reason passed on", got)
	}
	if pr := mustPending(t, h, requestID); pr.AnswerReason == nil || *pr.AnswerReason != "wrong recipient" {
		t.Errorf("stored reason = %v, want it kept with the answer", pr.AnswerReason)
	}
	told := func() bool {
		return slices.ContainsFunc(h.inbox(t, bobLogin), func(n NotificationDTO) bool {
			return n.Title == "Approval request answered" && strings.Contains(n.Body, `Declined by `) && strings.Contains(n.Body, `: "wrong recipient"`)
		})
	}
	deadline := time.Now().Add(3 * time.Second)
	for !told() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !told() {
		t.Error("bob was not told why alice declined")
	}
}

func TestApproverSet_ARedeliveredCountedDeclineTellsTheOtherApproversItsReason(t *testing.T) {
	h := newApproverHarness(t, true)
	const requestID = "hil-approval-redelivered-reason"
	publishApproverRequest(t, h, newApproverSetRequest(h.ns, requestID, &a2a.NotifyApprovers{UserIDs: []string{aliceLogin, bobLogin}}))
	waitPending(t, h.core, requestID)
	pr := mustPending(t, h, requestID)
	if _, claimed, err := h.core.pending.ClaimResolution(t.Context(), requestID, store.ApproverSet(*pr.Approvers), store.Resolution{
		Status: "answered", Decision: a2a.NotifyOutcomeDeclined, AnsweredBy: aliceLogin, AnsweredByName: "Alice Smith", AnsweredVia: "slack", AnswerReason: "wrong recipient",
	}); err != nil || !claimed {
		t.Fatalf("claim the row as the pod that then died: claimed %v, err %v", claimed, err)
	}
	declined := a2a.UserInputResponseData{RequestID: requestID, Status: "answered", Data: map[string]any{"approved": false}, Reason: "wrong recipient"}

	d := h.dispatchAs(t, requestID, mustPending(t, h, requestID), declined, true)

	if !d.acked.Load() {
		t.Fatal("the redelivered answer was not acknowledged")
	}
	told := func() bool {
		return slices.ContainsFunc(h.inbox(t, bobLogin), func(n NotificationDTO) bool {
			return n.Title == msgResolvedTitle && n.Body == `Declined by Alice Smith: "wrong recipient".`
		})
	}
	for deadline := time.Now().Add(3 * time.Second); !told() && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	if !told() {
		t.Errorf("bob was not told why alice declined: %+v", h.inbox(t, bobLogin))
	}
}

func TestApproverSet_ALateAnswererIsToldTheReasonTheFirstApproverGave(t *testing.T) {
	h := newApproverHarness(t, true)
	deliveries := h.slackDeliveries(t)
	const requestID = "hil-approval-late-reason"
	sink := requesterSink(t, h.brk, "late-reason-sink", a2a.NotifyResponseTopic(h.ns, "ops-agent", requestID))
	publishApproverRequest(t, h, newApproverSetRequest(h.ns, requestID, &a2a.NotifyApprovers{UserIDs: []string{aliceLogin, bobLogin}}))
	aliceRow := h.promptRow(t, aliceLogin, requestID)
	if rr := h.respond(aliceLogin, aliceRow.ID, `{"status":"answered","data":{"approved":false},"reason":"wrong recipient"}`); rr.Code != http.StatusNoContent {
		t.Fatalf("alice respond = %d, body=%s", rr.Code, rr.Body.String())
	}
	if got := sink(3 * time.Second); got == nil {
		t.Fatal("alice's answer was not routed")
	}

	h.publishReply(t, a2a.UserInputResponseData{RequestID: requestID, Status: "answered", Data: map[string]any{"approved": true}},
		map[string]string{a2a.PropUserID: bobLogin, a2a.PropChannel: "slack", a2a.PropNotifyCard: clickCard("U-bob")})

	refusal := outcomes(t, deliveries, 1)[0].PromptOutcome.Refusal
	if !strings.HasPrefix(refusal, msgAnswerTooLate+"Declined by ") || !strings.HasSuffix(refusal, `: "wrong recipient".`) {
		t.Errorf("bob was told %q, want the late-answer refusal to carry alice's reason", refusal)
	}
}

func TestApproverSet_AReasonOverTheLimitIsRefusedAndNothingIsAnswered(t *testing.T) {
	h := newApproverHarness(t, true)
	const requestID = "hil-approval-long-reason"
	sink := requesterSink(t, h.brk, "long-reason-sink", a2a.NotifyResponseTopic(h.ns, "ops-agent", requestID))
	publishApproverRequest(t, h, newApproverSetRequest(h.ns, requestID, &a2a.NotifyApprovers{UserIDs: []string{aliceLogin}}))
	row := h.promptRow(t, aliceLogin, requestID)

	long := strings.Repeat("é", a2a.HILAnswerReasonMaxRunes+1)
	rr := h.respond(aliceLogin, row.ID, `{"status":"answered","data":{"approved":false},"reason":"`+long+`"}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "at most 500 characters") {
		t.Fatalf("respond = %d, body=%s; want 400 naming the limit", rr.Code, rr.Body.String())
	}
	if extra := sink(300 * time.Millisecond); extra != nil {
		t.Errorf("a refused answer reached the requester: %+v", extra)
	}
}

func TestApproverSet_OnlyADecisionKeepsAReason(t *testing.T) {
	h := newApproverHarness(t, true)
	const requestID = "hil-approval-cancel-with-reason"
	sink := requesterSink(t, h.brk, "cancel-reason-sink", a2a.NotifyResponseTopic(h.ns, "ops-agent", requestID))
	publishApproverRequest(t, h, newApproverSetRequest(h.ns, requestID, &a2a.NotifyApprovers{UserIDs: []string{aliceLogin}}))
	row := h.promptRow(t, aliceLogin, requestID)

	if rr := h.respond(aliceLogin, row.ID, `{"status":"cancelled","reason":"not mine"}`); rr.Code != http.StatusNoContent {
		t.Fatalf("respond = %d, body=%s", rr.Code, rr.Body.String())
	}
	if got := sink(3 * time.Second); got == nil || got.Status != "cancelled" || got.Reason != "" {
		t.Fatalf("routed = %+v, want a cancellation with no reason", got)
	}
	if pr := mustPending(t, h, requestID); pr.AnswerReason != nil {
		t.Errorf("stored reason = %q, want none for a cancellation", *pr.AnswerReason)
	}
}

func TestSingleRecipient_AReasonIsNeverPassedOn(t *testing.T) {
	h := newApproverHarness(t, true)
	const requestID = "hil-single-with-reason"
	sink := requesterSink(t, h.brk, "single-reason-sink", a2a.NotifyResponseTopic(h.ns, "ops-agent", requestID))
	req := newApproverSetRequest(h.ns, requestID, &a2a.NotifyApprovers{UserIDs: []string{aliceLogin}})
	req.Approvers = nil
	publishApproverRequest(t, h, req)
	waitPending(t, h.core, requestID)

	h.publishReply(t, a2a.UserInputResponseData{RequestID: requestID, Status: "answered", Data: map[string]any{"approved": false}, Reason: "because"}, nil)

	if got := sink(3 * time.Second); got == nil || got.Status != "answered" || got.Reason != "" {
		t.Fatalf("routed = %+v, want the answer without a reason", got)
	}
}

func TestSingleRecipient_TheInboxDoesNotPassOnAReason(t *testing.T) {
	h := newApproverHarness(t, true)
	const requestID = "hil-single-inbox-reason"
	sink := requesterSink(t, h.brk, "single-inbox-sink", a2a.NotifyResponseTopic(h.ns, "ops-agent", requestID))
	req := newApproverSetRequest(h.ns, requestID, &a2a.NotifyApprovers{UserIDs: []string{aliceLogin}})
	req.Approvers = nil
	publishApproverRequest(t, h, req)
	row := h.promptRow(t, aliceLogin, requestID)

	long := strings.Repeat("x", a2a.HILAnswerReasonMaxRunes+1)
	if rr := h.respond(aliceLogin, row.ID, `{"status":"answered","data":{"approved":true},"reason":"`+long+`"}`); rr.Code != http.StatusNoContent {
		t.Fatalf("respond = %d, body=%s", rr.Code, rr.Body.String())
	}
	if got := sink(3 * time.Second); got == nil || got.Reason != "" {
		t.Fatalf("routed = %+v, want no reason on a single-recipient answer", got)
	}
}

func TestOutcomeText_QuotesTheReasonOnlyForADecision(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		outcome, name, reason, want string
	}{
		"approved with a reason": {outcome: a2a.NotifyOutcomeApproved, name: "Alice", reason: `ship it "now"`, want: `Approved by Alice: "ship it \"now\""`},
		"declined with a reason": {outcome: a2a.NotifyOutcomeDeclined, name: "Alice", reason: "wrong recipient", want: `Declined by Alice: "wrong recipient"`},
		"declined with none":     {outcome: a2a.NotifyOutcomeDeclined, name: "Alice", want: "Declined by Alice"},
		"cancelled ignores it":   {outcome: a2a.NotifyOutcomeCancelled, name: "Alice", reason: "not mine", want: "Cancelled by Alice"},
		"answered ignores it":    {outcome: a2a.NotifyOutcomeAnswered, reason: "x", want: "Answered"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := outcomeText(tc.outcome, tc.name, tc.reason); got != tc.want {
				t.Errorf("outcomeText = %q, want %q", got, tc.want)
			}
		})
	}
}
