// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentlink

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

func TestTheRefusalRecorderBoundsWhatOnePeerAndAllPeersCanHaveRecorded(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	t.Run("one peer", func(t *testing.T) {
		t.Parallel()
		var rr refusalRecorder
		recorded := 0
		for range 3 * refusalsRecordedPerPeer {
			if ok, _ := rr.records("192.0.2.10", noConfiguredAgent, start); ok {
				recorded++
			}
		}
		if recorded != refusalsRecordedPerPeer {
			t.Fatalf("recorded %d refusals of one peer, want %d", recorded, refusalsRecordedPerPeer)
		}
		if ok, _ := rr.records("192.0.2.11", noConfiguredAgent, start); !ok {
			t.Fatal("another peer's first refusal was not recorded")
		}
	})
	t.Run("all peers together", func(t *testing.T) {
		t.Parallel()
		var rr refusalRecorder
		recorded := 0
		for i := range 4 * refusalsRecordedPerWindow {
			if ok, _ := rr.records(fmt.Sprintf("198.51.100.%d", i), noConfiguredAgent, start); ok {
				recorded++
			}
		}
		if recorded != refusalsRecordedPerWindow {
			t.Fatalf("recorded %d refusals in one window, want %d", recorded, refusalsRecordedPerWindow)
		}
	})
	t.Run("peers past the tracked ones share one allowance", func(t *testing.T) {
		t.Parallel()
		rr := refusalRecorder{windowStart: start, byPeer: map[string]int{}}
		for i := range maxRefusalPeers {
			rr.byPeer[fmt.Sprintf("peer-%d", i)] = 0
		}
		recorded := 0
		for i := range 3 * refusalsRecordedPerPeer {
			if ok, _ := rr.records(fmt.Sprintf("untracked-%d", i), noConfiguredAgent, start); ok {
				recorded++
			}
		}
		if recorded != refusalsRecordedPerPeer || len(rr.byPeer) != maxRefusalPeers+1 {
			t.Fatalf("recorded %d refusals of untracked peers in a table of %d, want %d in %d", recorded, len(rr.byPeer),
				refusalsRecordedPerPeer, maxRefusalPeers+1)
		}
	})
	t.Run("a new window reports what the last one left unrecorded", func(t *testing.T) {
		t.Parallel()
		var rr refusalRecorder
		for range refusalsRecordedPerPeer + 7 {
			rr.records("192.0.2.10", noConfiguredAgent, start)
		}
		if past := rr.endedWindow(start.Add(refusalRecordWindow - time.Second)); past.count != 0 {
			t.Fatalf("the window was reported before it ended: %+v", past)
		}
		past := rr.endedWindow(start.Add(refusalRecordWindow))
		if past.count != 7 {
			t.Fatalf("unrecorded refusals of the ended window = %d, want 7", past.count)
		}
		if ok, again := rr.records("192.0.2.10", noConfiguredAgent, start.Add(refusalRecordWindow)); !ok || again.count != 0 {
			t.Fatalf("the first refusal of a new window: recorded %v, reported again %+v", ok, again)
		}
	})
}

func TestAFloodNamingNoConfiguredAgentLeavesAGuessAtAConfiguredAgentsTokenRecorded(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	var rr refusalRecorder
	for i := range 4 * refusalsRecordedPerWindow {
		rr.records(fmt.Sprintf("198.51.100.%d", i), noConfiguredAgent, start)
	}
	for i := range refusalsRecordedPerAgent {
		if ok, _ := rr.records("198.51.100.7", "claims-assistant", start); !ok {
			t.Fatalf("guess %d at a configured agent's token was not recorded after a flood naming no configured agent", i+1)
		}
	}
	for range 3 {
		if ok, _ := rr.records("203.0.113.9", "claims-assistant", start); ok {
			t.Fatal("a guess past the configured agent's own allowance was recorded")
		}
	}
	if ok, _ := rr.records("203.0.113.9", "billing-desk", start); !ok {
		t.Fatal("the first guess at another configured agent's token was not recorded")
	}

	past := rr.endedWindow(start.Add(refusalRecordWindow))
	if want := 3*refusalsRecordedPerWindow + 3; past.count != want {
		t.Fatalf("unrecorded refusals = %d, want %d", past.count, want)
	}
	if want := 3*refusalsRecordedPerWindow + 1; past.peers != want || past.morePeers {
		t.Fatalf("peers of the unrecorded refusals = %d (more: %v), want %d", past.peers, past.morePeers, want)
	}
	if got, more := past.configuredAgentCounts(); !slices.Equal(got, []string{"claims-assistant=3"}) || more != 0 {
		t.Fatalf("configured agents named by unrecorded refusals = %v and %d more", got, more)
	}
	reason := past.auditReason()
	for _, want := range []string{auditRefusalsNotRecorded, fmt.Sprintf("%d refusals", past.count), fmt.Sprintf("%d peer addresses", past.peers), "claims-assistant=3"} {
		if !strings.Contains(reason, want) {
			t.Fatalf("the audit reason %q does not carry %q", reason, want)
		}
	}
}

func TestGuessesAtManyConfiguredAgentsAreRecordedUpToOneAllowanceForAllOfThem(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	const agents = 3 * refusalsRecordedForAllAgents / refusalsRecordedPerAgent
	var rr refusalRecorder
	recorded := 0
	for i := range agents {
		for range refusalsRecordedPerAgent {
			if ok, _ := rr.records("203.0.113.9", fmt.Sprintf("agent-%03d", i), start); ok {
				recorded++
			}
		}
	}
	if recorded != refusalsRecordedForAllAgents {
		t.Fatalf("recorded %d guesses at %d configured agents in one window, want %d", recorded, agents, refusalsRecordedForAllAgents)
	}
	if ok, _ := rr.records("198.51.100.7", noConfiguredAgent, start); !ok {
		t.Fatal("a refusal naming no configured agent was not recorded after the configured agents' allowance was used up")
	}

	past := rr.endedWindow(start.Add(refusalRecordWindow))
	if want := agents*refusalsRecordedPerAgent - refusalsRecordedForAllAgents; past.count != want {
		t.Fatalf("unrecorded refusals = %d, want %d", past.count, want)
	}
	if ok, _ := rr.records("203.0.113.9", "agent-000", start.Add(refusalRecordWindow)); !ok {
		t.Fatal("a guess in the next window was not recorded")
	}
}

func TestTheRefusalSummaryNamesTheMostGuessedConfiguredAgentsAndCountsTheRest(t *testing.T) {
	t.Parallel()
	named := map[string]int{}
	for i := range agentsNamedInARefusalSummary + 4 {
		named[fmt.Sprintf("agent-%02d", i)] = i + 1
	}
	past := unrecordedRefusals{count: 500, peers: 3, configuredAgents: named}

	mostNamed, more := past.configuredAgentCounts()
	if len(mostNamed) != agentsNamedInARefusalSummary || more != 4 {
		t.Fatalf("the summary names %d agents and counts %d more, want %d and 4", len(mostNamed), more, agentsNamedInARefusalSummary)
	}
	if mostNamed[0] != "agent-13=14" || mostNamed[agentsNamedInARefusalSummary-1] != "agent-04=5" {
		t.Fatalf("the summary does not lead with the most guessed agents: %v", mostNamed)
	}
	reason := past.auditReason()
	if !strings.HasPrefix(reason, auditRefusalsNotRecorded+": 500 refusals from 3 peer addresses; naming configured agents agent-13=14, ") ||
		!strings.HasSuffix(reason, "agent-04=5, and 4 more") || strings.Contains(reason, "agent-03=") {
		t.Fatalf("audit reason %q", reason)
	}

	guessedOnce, inNameOrder := map[string]int{}, []string{}
	for i := range agentsNamedInARefusalSummary + 4 {
		guessedOnce[fmt.Sprintf("agent-%02d", i)] = 1
		if i < agentsNamedInARefusalSummary {
			inNameOrder = append(inNameOrder, fmt.Sprintf("agent-%02d=1", i))
		}
	}
	tied := unrecordedRefusals{count: len(guessedOnce), peers: 1, configuredAgents: guessedOnce}
	if got, more := tied.configuredAgentCounts(); !slices.Equal(got, inNameOrder) || more != 4 {
		t.Fatalf("agents guessed equally often = %v and %d more, want the first %d in name order and 4 more", got, more, agentsNamedInARefusalSummary)
	}
}

func TestTheUnrecordedRefusalsCountTheirPeersUpToTheTrackedOnes(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	var rr refusalRecorder
	for i := range refusalsRecordedPerWindow + maxRefusalPeers + 40 {
		rr.records(fmt.Sprintf("peer-%d", i), noConfiguredAgent, start)
	}
	past := rr.endedWindow(start.Add(refusalRecordWindow))
	if past.peers != maxRefusalPeers || !past.morePeers {
		t.Fatalf("peers = %d (more: %v), want %d and more", past.peers, past.morePeers, maxRefusalPeers)
	}
	if reason := past.auditReason(); !strings.Contains(reason, fmt.Sprintf("more than %d peer addresses", maxRefusalPeers)) {
		t.Fatalf("the audit reason %q does not say there were more peers than it counted", reason)
	}
}

func (a *authEvents) failuresStarting(reason string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var reasons []string
	for _, e := range a.events {
		if !e.Success && strings.HasPrefix(e.Reason, reason) {
			reasons = append(reasons, e.Reason)
		}
	}
	return reasons
}

func countLines(logged, level, message string) int {
	n := 0
	for _, line := range strings.Split(logged, "\n") {
		if strings.Contains(line, "level="+level) && strings.Contains(line, `msg="`+message+`"`) {
			n++
		}
	}
	return n
}

func TestAFloodOfInvalidCredentialsIsRefusedWithABoundedNumberOfLogLinesAndAuditEvents(t *testing.T) {
	const flood = 200
	logs := captureAllLogs(t)
	audit := &authEvents{}
	r := newRigWith(t, nil, runtime.WithAuditLogger(audit))
	for i := range flood {
		header := credentials(agentName, fmt.Sprintf("wrong-token-%d", i))
		header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i%250))
		if c, resp := r.guardDial(header); c != nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: client %v response %v", i, c != nil, resp)
		}
	}
	if n := len(refusalLogs(t, logs)); n != refusalsRecordedPerPeer {
		t.Fatalf("%d invalid connects from one peer wrote %d refusal log lines, want %d", flood, n, refusalsRecordedPerPeer)
	}
	if n := audit.failures("invalid agent credentials"); n != refusalsRecordedPerPeer {
		t.Fatalf("%d invalid connects from one peer wrote %d audit events, want %d", flood, n, refusalsRecordedPerPeer)
	}

	c := r.connect()
	r.consume(c)
	r.taskOn(c, "T1", nil)

	r.adapter.sweepOnce(time.Now().Add(refusalRecordWindow))
	r.adapter.sweepOnce(time.Now().Add(2 * refusalRecordWindow))
	logged := logs.all()
	if n := countLines(logged, "WARN", refusalsNotRecorded); n != 1 {
		t.Fatalf("the unrecorded refusals were reported %d times, want once:\n%s", n, logged)
	}
	if want := fmt.Sprintf("refusals=%d", flood-refusalsRecordedPerPeer); !strings.Contains(logged, want) {
		t.Fatalf("the report does not carry %s", want)
	}
	for _, want := range []string{"peers=1", fmt.Sprintf("%s=%d", agentName, flood-refusalsRecordedPerAgent),
		"moreConfiguredAgents=0", fmt.Sprintf("recordedForAllAgents=%d", refusalsRecordedForAllAgents)} {
		if !strings.Contains(logged, want) {
			t.Fatalf("the report does not carry %s:\n%s", want, logged)
		}
	}
	summaries := audit.failuresStarting(auditRefusalsNotRecorded)
	if len(summaries) != 1 {
		t.Fatalf("the unrecorded refusals were audited %d times, want once", len(summaries))
	}
	for _, want := range []string{fmt.Sprintf("%d refusals from 1 peer addresses", flood-refusalsRecordedPerAgent),
		fmt.Sprintf("%s=%d", agentName, flood-refusalsRecordedPerAgent)} {
		if !strings.Contains(summaries[0], want) {
			t.Fatalf("the audit event %q does not carry %q", summaries[0], want)
		}
	}
	requireNoCredentialsLogged(t, logged, "wrong-token-0", digest("wrong-token-0"))
}
