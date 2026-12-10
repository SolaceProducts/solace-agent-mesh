// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import "testing"

func TestPendingRequestRepo_KeepsTheAnswersReasonUntilTheRequestReopens(t *testing.T) {
	ctx := t.Context()
	repo := NewPendingRequestRepo(openTestDB(t))
	approvers := `{"users":["alice@example.com"]}`
	if err := repo.Insert(ctx, PendingRequest{RequestID: "r1", RequesterAddr: "addr", Approvers: &approvers}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	res := Resolution{Status: "answered", Decision: "declined", AnsweredBy: "alice@example.com", AnswerReason: "wrong recipient"}
	if _, claimed, err := repo.ClaimResolution(ctx, "r1", ApproverSet(approvers), res); err != nil || !claimed {
		t.Fatalf("ClaimResolution = %v, %v", claimed, err)
	}
	if pr, err := repo.Get(ctx, "r1"); err != nil || pr == nil || pr.AnswerReason == nil || *pr.AnswerReason != "wrong recipient" {
		t.Fatalf("stored = %+v (%v), want the reason kept", pr, err)
	}

	if err := repo.Reopen(ctx, "r1", "answered"); err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	if pr, _ := repo.Get(ctx, "r1"); pr == nil || pr.AnswerReason != nil {
		t.Fatalf("reopened = %+v, want the reason cleared with the answer", pr)
	}

	if _, claimed, err := repo.ClaimResolution(ctx, "r1", ApproverSet(approvers), Resolution{Status: "answered", Decision: "approved"}); err != nil || !claimed {
		t.Fatalf("second ClaimResolution = %v, %v", claimed, err)
	}
	if pr, _ := repo.Get(ctx, "r1"); pr == nil || pr.AnswerReason != nil {
		t.Fatalf("stored = %+v, want no reason for an answer that gave none", pr)
	}
}
