// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentlink

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	refusalRecordWindow           = time.Minute
	refusalsRecordedPerPeer       = 5
	refusalsRecordedPerWindow     = 30
	refusalsRecordedPerAgent      = 5
	refusalsRecordedForAllAgents  = 100
	agentsNamedInARefusalSummary  = 10
	maxRefusalPeers               = 256
	peersPastTheTrackedOnes       = ""
	noConfiguredAgent             = ""
	refusalsNotRecorded           = "agent link refused connections with invalid credentials that it did not log or audit one by one"
	auditRefusalsNotRecorded      = "invalid agent credentials, repeated: refusals past the recording limit are not recorded one by one"
	auditSubjectOfUnrecordedCalls = "(not recorded one by one)"
)

type unrecordedRefusals struct {
	count            int
	peers            int
	morePeers        bool
	configuredAgents map[string]int
	since            time.Time
}

func (u unrecordedRefusals) configuredAgentCounts() (mostNamed []string, moreAgents int) {
	names := slices.SortedFunc(maps.Keys(u.configuredAgents), func(a, b string) int {
		return cmp.Or(cmp.Compare(u.configuredAgents[b], u.configuredAgents[a]), cmp.Compare(a, b))
	})
	if len(names) > agentsNamedInARefusalSummary {
		names, moreAgents = names[:agentsNamedInARefusalSummary], len(names)-agentsNamedInARefusalSummary
	}
	mostNamed = make([]string, 0, len(names))
	for _, name := range names {
		mostNamed = append(mostNamed, fmt.Sprintf("%s=%d", name, u.configuredAgents[name]))
	}
	return mostNamed, moreAgents
}

func (u unrecordedRefusals) auditReason() string {
	peers := fmt.Sprintf("%d", u.peers)
	if u.morePeers {
		peers = fmt.Sprintf("more than %d", u.peers)
	}
	reason := fmt.Sprintf("%s: %d refusals from %s peer addresses", auditRefusalsNotRecorded, u.count, peers)
	if counts, more := u.configuredAgentCounts(); len(counts) > 0 {
		reason += "; naming configured agents " + strings.Join(counts, ", ")
		if more > 0 {
			reason += fmt.Sprintf(", and %d more", more)
		}
	}
	return reason
}

type refusalRecorder struct {
	mu                sync.Mutex
	windowStart       time.Time
	recorded          int
	recordedForAgents int
	byPeer            map[string]int
	byAgent           map[string]int
	unrecorded        int
	unrecordedByAgent map[string]int
	unrecordedPeers   map[string]struct{}
	morePeers         bool
}

func (rr *refusalRecorder) records(peer, configuredAgent string, now time.Time) (bool, unrecordedRefusals) {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	past := rr.rollLocked(now)
	if configuredAgent != noConfiguredAgent {
		if rr.byAgent[configuredAgent] >= refusalsRecordedPerAgent || rr.recordedForAgents >= refusalsRecordedForAllAgents {
			rr.leaveUnrecordedLocked(peer, configuredAgent)
			return false, past
		}
		if rr.byAgent == nil {
			rr.byAgent = map[string]int{}
		}
		rr.byAgent[configuredAgent]++
		rr.recordedForAgents++
		return true, past
	}
	tracked := peer
	if _, known := rr.byPeer[peer]; !known && len(rr.byPeer) >= maxRefusalPeers {
		tracked = peersPastTheTrackedOnes
	}
	if rr.recorded >= refusalsRecordedPerWindow || rr.byPeer[tracked] >= refusalsRecordedPerPeer {
		rr.leaveUnrecordedLocked(peer, noConfiguredAgent)
		return false, past
	}
	if rr.byPeer == nil {
		rr.byPeer = map[string]int{}
	}
	rr.byPeer[tracked]++
	rr.recorded++
	return true, past
}

func (rr *refusalRecorder) leaveUnrecordedLocked(peer, configuredAgent string) {
	rr.unrecorded++
	if configuredAgent != noConfiguredAgent {
		if rr.unrecordedByAgent == nil {
			rr.unrecordedByAgent = map[string]int{}
		}
		rr.unrecordedByAgent[configuredAgent]++
	}
	if _, counted := rr.unrecordedPeers[peer]; counted {
		return
	}
	if len(rr.unrecordedPeers) >= maxRefusalPeers {
		rr.morePeers = true
		return
	}
	if rr.unrecordedPeers == nil {
		rr.unrecordedPeers = map[string]struct{}{}
	}
	rr.unrecordedPeers[peer] = struct{}{}
}

func (rr *refusalRecorder) endedWindow(now time.Time) unrecordedRefusals {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return rr.rollLocked(now)
}

func (rr *refusalRecorder) rollLocked(now time.Time) unrecordedRefusals {
	if now.Sub(rr.windowStart) < refusalRecordWindow {
		return unrecordedRefusals{}
	}
	past := unrecordedRefusals{count: rr.unrecorded, peers: len(rr.unrecordedPeers), morePeers: rr.morePeers,
		configuredAgents: rr.unrecordedByAgent, since: rr.windowStart}
	rr.windowStart, rr.recorded, rr.recordedForAgents, rr.byPeer, rr.byAgent = now, 0, 0, nil, nil
	rr.unrecorded, rr.unrecordedByAgent, rr.unrecordedPeers, rr.morePeers = 0, nil, nil, false
	return past
}

func peerAddress(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func (a *Adapter) recordInvalidCredentials(r *http.Request, claimed, configuredAgent string) {
	recorded, past := a.refusals.records(peerAddress(r), configuredAgent, a.now())
	a.reportUnrecordedRefusals(r.Context(), past)
	if !recorded {
		return
	}
	a.auditConnect(r.Context(), claimed, false, "invalid agent credentials")
	a.warnRefused(r, claimed, "invalid credentials")
}

func (a *Adapter) reportUnrecordedRefusals(ctx context.Context, past unrecordedRefusals) {
	if past.count == 0 {
		return
	}
	mostNamed, moreAgents := past.configuredAgentCounts()
	a.logger.Warn(refusalsNotRecorded, "refusals", past.count, "peers", past.peers, "morePeers", past.morePeers,
		"configuredAgents", mostNamed, "moreConfiguredAgents", moreAgents, "windowSeconds", int(refusalRecordWindow/time.Second),
		"recordedPerPeer", refusalsRecordedPerPeer, "recordedPerWindow", refusalsRecordedPerWindow,
		"recordedPerAgent", refusalsRecordedPerAgent, "recordedForAllAgents", refusalsRecordedForAllAgents)
	a.auditConnect(ctx, auditSubjectOfUnrecordedCalls, false, past.auditReason())
}
