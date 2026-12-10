// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"slices"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

const exportTestTimeout = 10 * time.Second

func exportCall(edit func(*SpendLedgerEntry)) SpendLedgerEntry {
	return rollupCall(func(e *SpendLedgerEntry) {
		e.Cost = &spend.Cost{UncachedInput: 1_000, Output: 200}
		if edit != nil {
			edit(e)
		}
	})
}

func hostedBy(t *testing.T, db *DB, provider string, entries ...SpendLedgerEntry) {
	t.Helper()
	details := make([]SpendLedgerDetail, len(entries))
	for i := range entries {
		details[i] = SpendLedgerDetail{ID: entries[i].ID, ResolvedModelName: new("served-m"), ResolvedModelProvider: new(provider)}
	}
	if _, err := NewSpendLedgerRepo(db).InsertDetails(t.Context(), details); err != nil {
		t.Fatalf("file details: %v", err)
	}
}

func exportDay(t *testing.T, db *DB, day int64) SpendExportDay {
	t.Helper()
	got, err := NewSpendExportRepo(db).Day(t.Context(), day, exportTestTimeout)
	if err != nil {
		t.Fatalf("export day: %v", err)
	}
	return got
}

func TestSpendExportRepo_DayGroupsEachBucketByRate(t *testing.T) {
	db := TestDB(t)
	userID := idgen.New()
	seedUserWithID(t, db, userID)
	sameGroup := []SpendLedgerEntry{
		exportCall(func(e *SpendLedgerEntry) { e.UserSub, e.UserID = nil, new(userID) }),
		exportCall(func(e *SpendLedgerEntry) { e.UserSub, e.UserID = nil, new(userID) }),
	}
	repriced := exportCall(func(e *SpendLedgerEntry) {
		e.UserSub, e.UserID = nil, new(userID)
		e.OutputTokens, e.CacheReadTokens = 0, 40
		e.Cost = &spend.Cost{UncachedInput: 1_500, CacheRead: 80}
	})
	nextDay := exportCall(func(e *SpendLedgerEntry) { e.CompletedTime = rollupTestDay + SpendRollupDayMillis })
	all := append(slices.Clone(sameGroup), repriced, nextDay)
	fileCalls(t, db, all...)
	hostedBy(t, db, "bedrock", all...)

	got := exportDay(t, db, rollupTestDay)

	type key struct {
		bucket SpendBucket
		rate   int64
	}
	want := map[key]struct{ calls, tokens, cost int64 }{
		{SpendBucketUncachedInput, 10}: {2, 200, 2_000},
		{SpendBucketUncachedInput, 15}: {1, 100, 1_500},
		{SpendBucketOutput, 20}:        {2, 20, 400},
		{SpendBucketCacheRead, 2}:      {1, 40, 80},
	}
	if len(got.Rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(got.Rows), len(want), got.Rows)
	}
	for _, row := range got.Rows {
		w, ok := want[key{row.Bucket, row.Rate}]
		if !ok {
			t.Errorf("unexpected row %s at rate %d", row.Bucket, row.Rate)
			continue
		}
		if row.Calls != w.calls || row.Tokens != w.tokens || row.Cost != w.cost {
			t.Errorf("%s at rate %d: calls %d tokens %d cost %d, want %+v", row.Bucket, row.Rate, row.Calls, row.Tokens, row.Cost, w)
		}
		if row.Host != "bedrock" || row.ServedModel != "served-m" || !row.UserKnown || row.UserID == nil || *row.UserID != userID {
			t.Errorf("%s at rate %d: host %q served %q user known %v id %v", row.Bucket, row.Rate, row.Host, row.ServedModel, row.UserKnown, row.UserID)
		}
	}
	if got.Excluded != (SpendExportExcluded{}) {
		t.Errorf("excluded = %+v, want none", got.Excluded)
	}
}

func TestSpendExportRepo_DayLeavesOutAndCountsUnpricedAndUnhostedCalls(t *testing.T) {
	db := TestDB(t)
	hosted := exportCall(nil)
	unpriced := exportCall(func(e *SpendLedgerEntry) { e.Cost = nil })
	noDetails := exportCall(nil)
	noProvider := exportCall(nil)
	fileCalls(t, db, hosted, unpriced, noDetails, noProvider)
	hostedBy(t, db, "openai", hosted, unpriced)
	if _, err := NewSpendLedgerRepo(db).InsertDetails(t.Context(), []SpendLedgerDetail{{ID: noProvider.ID, ResolvedModelName: new("served-m")}}); err != nil {
		t.Fatalf("file details: %v", err)
	}

	got := exportDay(t, db, rollupTestDay)

	var calls int64
	for _, row := range got.Rows {
		calls += row.Calls
		if row.UserKnown {
			t.Errorf("a call filed by identity name reads as a known user: %+v", row)
		}
	}
	if len(got.Rows) != 2 || calls != 2 {
		t.Errorf("got %d rows summing %d bucket-calls, want only the hosted call's 2 buckets: %+v", len(got.Rows), calls, got.Rows)
	}
	want := SpendExportExcluded{UnpricedCalls: 1, NoHostCalls: 2, NoHostCost: 2 * 1_200}
	if got.Excluded != want {
		t.Errorf("excluded = %+v, want %+v", got.Excluded, want)
	}
}

func TestSpendExportRepo_EmptyDayHasNoRows(t *testing.T) {
	db := TestDB(t)
	got := exportDay(t, db, rollupTestDay)
	if got.Rows == nil || len(got.Rows) != 0 || got.Excluded != (SpendExportExcluded{}) {
		t.Errorf("empty day = %+v, want an empty, non-nil row list and no exclusions", got)
	}
}

func TestSpendExportRepo_DayRefusesAnInexactRate(t *testing.T) {
	db := TestDB(t)
	call := exportCall(func(e *SpendLedgerEntry) { e.Cost = &spend.Cost{UncachedInput: 1_001, Output: 200} })
	fileCalls(t, db, call)
	hostedBy(t, db, "openai", call)
	if _, err := NewSpendExportRepo(db).Day(t.Context(), rollupTestDay, exportTestTimeout); err == nil {
		t.Fatal("a cost that is not rate × tokens was exported")
	}
}

func TestSpendExportRepo_DayRefusesATimeThatIsNotMidnight(t *testing.T) {
	db := TestDB(t)
	if _, err := NewSpendExportRepo(db).Day(t.Context(), rollupTestDay+1, exportTestTimeout); err == nil {
		t.Fatal("a day not starting at a UTC midnight was read")
	}
}

func TestSpendExportRepo_FileCostPlusNoHostCostIsTheDashboardTotal(t *testing.T) {
	db := TestDB(t)
	secondDay := rollupTestDay + SpendRollupDayMillis
	hosted := []SpendLedgerEntry{
		exportCall(nil),
		exportCall(func(e *SpendLedgerEntry) {
			e.CompletedTime = secondDay + 60_000
			e.AgentName, e.RootKind, e.RootName = nil, new("workflow"), new("triage")
			e.EntrypointName = new("web-ui")
			e.CacheReadTokens, e.CacheWriteTokens = 300, 40
			e.Cost = &spend.Cost{UncachedInput: 1_000, Output: 200, CacheRead: 300, CacheWrite: 480}
		}),
		exportCall(func(e *SpendLedgerEntry) {
			e.CompletedTime = secondDay + 120_000
			e.Cost = &spend.Cost{UncachedInput: 1_200, Output: 250}
		}),
	}
	unhosted := exportCall(func(e *SpendLedgerEntry) { e.CompletedTime = secondDay + 180_000 })
	unpriced := exportCall(func(e *SpendLedgerEntry) { e.Cost = nil })
	fileCalls(t, db, append(slices.Clone(hosted), unhosted, unpriced)...)
	hostedBy(t, db, "anthropic", append(slices.Clone(hosted), unpriced)...)
	rollups := NewSpendRollupRepo(db)
	refreshDay(t, rollups, rollupTestDay, true)
	refreshDay(t, rollups, secondDay, true)

	var fileCost, noHostCost, unpricedCalls int64
	for _, day := range []int64{rollupTestDay, secondDay} {
		got := exportDay(t, db, day)
		for _, row := range got.Rows {
			fileCost += row.Cost
		}
		noHostCost += got.Excluded.NoHostCost
		unpricedCalls += got.Excluded.UnpricedCalls
	}
	totals, err := NewSpendUsageRepo(db, nil).Totals(t.Context(), UsageSubject{}, rollupTestDay, secondDay+SpendRollupDayMillis)
	if err != nil {
		t.Fatalf("dashboard totals: %v", err)
	}
	if fileCost == 0 || noHostCost == 0 {
		t.Fatalf("file cost %d and no-host cost %d must both be non-zero for the check to mean anything", fileCost, noHostCost)
	}
	if fileCost+noHostCost != totals.Cost {
		t.Errorf("file cost %d + no-host cost %d = %d, dashboard total %d", fileCost, noHostCost, fileCost+noHostCost, totals.Cost)
	}
	if unpricedCalls != totals.UnpricedCalls {
		t.Errorf("export left out %d unpriced calls, dashboard counts %d", unpricedCalls, totals.UnpricedCalls)
	}
}

func TestSpendExportRepo_ACallByConfigIDAloneIsLabelledWithTheModelTheDashboardShows(t *testing.T) {
	db := TestDB(t)
	configID := idgen.New()
	call := exportCall(func(e *SpendLedgerEntry) { e.ModelName, e.ModelConfigID = nil, new(configID) })
	fileCalls(t, db, call)
	if _, err := NewSpendLedgerRepo(db).InsertDetails(t.Context(), []SpendLedgerDetail{{
		ID: call.ID, ModelKey: new(configID), ResolvedModelName: new("served-m"), ResolvedModelProvider: new("bedrock"),
	}}); err != nil {
		t.Fatalf("file details: %v", err)
	}

	got := exportDay(t, db, rollupTestDay)

	if len(got.Rows) == 0 {
		t.Fatal("no rows")
	}
	for _, row := range got.Rows {
		if row.ModelLabel == nil || *row.ModelLabel != "served-m" {
			t.Errorf("%s: model label %v, want the resolved model name served-m", row.Bucket, row.ModelLabel)
		}
	}
}
