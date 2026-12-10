// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func withExtraAppConfigLookups(t *testing.T, lookups ...extraAppConfigLookup) {
	t.Helper()
	saved := withheldExtraAppConfigs
	withheldExtraAppConfigs = lookups
	t.Cleanup(func() { withheldExtraAppConfigs = saved })
}

func deployedAgents(t *testing.T, h *e2eHarness, names ...string) []string {
	t.Helper()
	ids := make([]string, 0, len(names))
	for _, name := range names {
		id := h.createAgent(name, "You help with testing. Answer questions about system behavior.")
		h.deploy(id)
		h.waitForInstance(h.agentInstanceName(id), 5*time.Second)
		ids = append(ids, id)
	}
	return ids
}

func listedSyncStatuses(t *testing.T, h *e2eHarness) map[string]*string {
	t.Helper()
	page, err := h.agentSvc.ListPaginated(h.ctx, 1, 20, "")
	if err != nil {
		t.Fatalf("list the agents: %v", err)
	}
	out := map[string]*string{}
	for _, resp := range page.Data {
		out[resp.ID] = resp.SyncStatus
	}
	return out
}

func TestAnAgentListLooksUpExtraConfigOncePerPageAndKeepsOrdinaryAgentsInSync(t *testing.T) {
	h := setupE2E(t, nil)
	ids := deployedAgents(t, h, "sync_status_plain_one", "sync_status_plain_two", "sync_status_plain_three")
	var calls int
	var asked []string
	withExtraAppConfigLookups(t, func(_ context.Context, _ *store.DB, agentIDs []string) (map[string]map[string]any, error) {
		calls++
		asked = append(asked, agentIDs...)
		return nil, nil
	})

	statuses := listedSyncStatuses(t, h)

	if calls != 1 {
		t.Errorf("the lookup ran %d times for one page of agents, want 1", calls)
	}
	for _, id := range ids {
		if got := statuses[id]; got == nil || *got != "in_sync" {
			t.Errorf("agent %s sync status = %v, want in_sync", id, got)
		}
	}
	if len(asked) != len(ids) {
		t.Errorf("the lookup was asked about %v, want the %d deployed agents", asked, len(ids))
	}
}

func TestAnAgentListLeavesSyncStatusOutAndWarnsOnceWhenTheExtraConfigCannotBeRead(t *testing.T) {
	h := setupE2E(t, nil)
	ids := deployedAgents(t, h, "sync_status_failing_one", "sync_status_failing_two")
	var logs bytes.Buffer
	h.agentSvc.logger = slog.New(slog.NewTextHandler(&logs, nil))
	var calls int
	withExtraAppConfigLookups(t, func(context.Context, *store.DB, []string) (map[string]map[string]any, error) {
		calls++
		return nil, errors.New("the lookup is down")
	})

	statuses := listedSyncStatuses(t, h)

	for _, id := range ids {
		if got, ok := statuses[id]; !ok || got != nil {
			t.Errorf("agent %s sync status = %v (listed %v), want it left out", id, got, ok)
		}
	}
	if calls != 1 {
		t.Errorf("the lookup ran %d times, want 1", calls)
	}
	if got := strings.Count(logs.String(), "could not work out the extra config"); got != 1 {
		t.Errorf("logged %d warnings for the page, want 1: %s", got, logs.String())
	}
	resp, err := h.agentSvc.GetByID(h.ctx, ids[0])
	if err != nil || resp.SyncStatus != nil {
		t.Errorf("read one agent = %+v (%v), want it served without a sync status", resp, err)
	}
}
