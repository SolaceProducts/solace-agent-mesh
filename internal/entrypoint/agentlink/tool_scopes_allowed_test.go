// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentlink

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

func TestConfigReadsTheToolScopesAnAgentMayName(t *testing.T) {
	t.Parallel()
	cfg, err := ParseConfig(configWith(map[string]any{"allowed_tool_scopes": []any{"tool:claims:*", "agent:claims:use", "tool:claims:*"}}))
	if err != nil {
		t.Fatal(err)
	}
	agent := cfg.Agents[agentName]
	if !slices.Equal(agent.AllowedToolScopes, []string{"tool:claims:*", "agent:claims:use"}) {
		t.Fatalf("allowed tool scopes %v", agent.AllowedToolScopes)
	}
	for scope, want := range map[string]bool{
		"tool:claims:pay":  true,
		"tool:claims:read": true,
		"agent:claims:use": true,
		"tool:billing:pay": false,
		"tool:*:pay":       false,
		"agent:claims:run": false,
		"*":                false,
	} {
		if got := agent.allowsToolScope(scope); got != want {
			t.Errorf("allowsToolScope(%q) = %v, want %v", scope, got, want)
		}
	}

	unrestricted, err := ParseConfig(configWith(nil))
	if err != nil {
		t.Fatal(err)
	}
	if agent := unrestricted.Agents[agentName]; agent.restrictsToolScopes() || !agent.allowsToolScope("tool:billing:pay") {
		t.Fatal("an agent with no allowed_tool_scopes may name any tool scope, as before the setting existed")
	}
}

func TestConfigRefusesAllowedToolScopesThatAreNotScopes(t *testing.T) {
	t.Parallel()
	tooMany := make([]any, maxAllowedToolScopes+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("tool:claims:verb%d", i)
	}
	for name, value := range map[string]any{
		"not a list":         "tool:claims:*",
		"not a string":       []any{7},
		"empty":              []any{""},
		"two segments":       []any{"tool:claims"},
		"four segments":      []any{"tool:claims:pay:now"},
		"a space":            []any{"tool:claims:pay now"},
		"too long":           []any{"tool:claims:" + strings.Repeat("a", maxAllowedToolScopeBytes)},
		"more than the most": tooMany,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseConfig(configWith(map[string]any{"allowed_tool_scopes": value}))
			if err == nil || !strings.Contains(err.Error(), "allowed_tool_scopes") {
				t.Fatalf("err %v", err)
			}
		})
	}
}

func describeWithToolScopes(scopes ...string) map[string]any {
	required := make([]any, len(scopes))
	for i, scope := range scopes {
		required[i] = scope
	}
	return map[string]any{"type": typeDescribe, "agent": map[string]any{"tools": []any{
		map[string]any{"name": "pay_claim", "requiredScopes": required}}}}
}

func TestADescriptionNamingAToolScopeOutsideTheAgentsAllowedOnesIsRefused(t *testing.T) {
	logs := captureLogs(t)
	audit := &authEvents{}
	r := newRigWith(t, map[string]any{"allowed_tool_scopes": []any{"agent:claims:*"}}, append(rbacTools(), runtime.WithAuditLogger(audit))...)
	c := r.connect()

	c.send(describeWithToolScopes("agent:claims:use", "agent:billing:use"))
	refused := c.next(typeError)
	if refused.Frame != typeDescribe || refused.Code != errCodeForbidden ||
		!strings.HasPrefix(refused.Message, msgToolScopesNotAllowed) || !strings.HasSuffix(refused.Message, "agent:billing:use") {
		t.Fatalf("refusal %s", refused.Raw)
	}
	c.send(describeWithToolScopes("agent:claims:use", "agent:billing:use"))
	c.next(typeError)
	if n := logs.count(refusedToolScopesOutside); n != 1 {
		t.Fatalf("the same refused description was logged %d times, want once", n)
	}
	if n := audit.failures(auditToolScopesRefused); n != 1 {
		t.Fatalf("the same refused description was audited %d times, want once", n)
	}

	c.send(map[string]any{"type": typeConsume})
	if consume := c.next(typeError); consume.Frame != typeConsume {
		t.Fatalf("a consume after a refused description: %s", consume.Raw)
	}
	r.submit("T1", "tok:alice:T1", nil)
	c.quiet()

	c.send(describeWithToolScopes("agent:claims:use", "agent:claims:run"))
	task := c.next(typeTask)
	if task.TaskID != "T1" || !slices.Equal(task.Task.GrantedToolScopes, []string{"agent:claims:use"}) {
		t.Fatalf("task %s", task.Raw)
	}
}

func TestAnAgentWithNoAllowedToolScopesMayNameAnyScopeAsBefore(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, nil, rbacTools()...)
	c := r.connect()
	c.send(describeWithToolScopes("agent:claims:use", "agent:billing:use"))
	r.startConsuming(c, agentName)
	if f := r.taskOn(c, "T1", nil); !slices.Equal(f.Task.GrantedToolScopes, []string{"agent:claims:use"}) {
		t.Fatalf("granted %s", f.Raw)
	}
}

func TestAScopeRefusalAfterAnAcceptedDescriptionIsLoggedAgain(t *testing.T) {
	logs := captureLogs(t)
	r := newRigWith(t, map[string]any{"allowed_tool_scopes": []any{"agent:claims:*"}}, rbacTools()...)
	c := r.connect()
	cards := r.listen(a2a.DiscoveryAgentCardsTopic(testNS))

	c.send(describeWithToolScopes("agent:billing:use"))
	c.next(typeError)
	c.send(describeWithToolScopes("agent:claims:use"))
	cardsPublishedFor(t, cards, false)
	c.send(describeWithToolScopes("agent:billing:use"))
	c.next(typeError)
	if n := logs.count(refusedToolScopesOutside); n != 2 {
		t.Fatalf("a refusal, an accepted description and the same refusal again were logged %d times, want twice", n)
	}
}

func TestScopeRefusalsThatAlternateAreLoggedABoundedNumberOfTimesAndTheRestCounted(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	s := &agentState{}
	billing, payments := []string{"agent:billing:use"}, []string{"agent:payments:use"}
	logged := 0
	for i := range 4 * scopeRefusalsLoggedInOne {
		outside := billing
		if i%2 == 1 {
			outside = payments
		}
		if logs, _ := s.recordsToolScopeRefusalLocked(outside, start); logs {
			logged++
		}
	}
	if logged != scopeRefusalsLoggedInOne {
		t.Fatalf("alternating refusals were logged %d times in one window, want %d", logged, scopeRefusalsLoggedInOne)
	}
	refunds := []string{"agent:refunds:use"}
	for range 2 {
		if logs, _ := s.recordsToolScopeRefusalLocked(refunds, start); logs {
			t.Fatal("a refusal past the most logged in one window was logged")
		}
	}
	logs, notLogged := s.recordsToolScopeRefusalLocked(refunds, start.Add(scopeRefusalLogWindow))
	const paymentsRefusalsPastTheMostLogged = 8
	if want := paymentsRefusalsPastTheMostLogged + 2; !logs || notLogged != want {
		t.Fatalf("scopes whose refusals were never logged, refused again in a new window: logged %v carrying %d refusals not logged, want true and %d",
			logs, notLogged, want)
	}
	if logs, _ := s.recordsToolScopeRefusalLocked(refunds, start.Add(scopeRefusalLogWindow)); logs {
		t.Fatal("a refusal of the scopes whose refusal was logged last was logged again")
	}
	if logs, notLogged := s.recordsToolScopeRefusalLocked(billing, start.Add(scopeRefusalLogWindow)); !logs || notLogged != 0 {
		t.Fatalf("a refusal of other scopes in the new window: logged %v carrying %d refusals not logged, want true and 0", logs, notLogged)
	}
}

func TestScopeRefusalsPastTheMostRecordedInAMinuteAreCountedOnceWithNoLaterRefusal(t *testing.T) {
	const refusals = 4 * scopeRefusalsLoggedInOne
	logs := captureAllLogs(t)
	audit := &authEvents{}
	r := newRigWith(t, map[string]any{"allowed_tool_scopes": []any{"agent:claims:*"}}, append(rbacTools(), runtime.WithAuditLogger(audit))...)
	c := r.connect()
	for i := range refusals {
		c.send(describeWithToolScopes(fmt.Sprintf("agent:billing:verb%d", i)))
		c.next(typeError)
	}
	if n := audit.failures(auditToolScopesRefused); n != scopeRefusalsLoggedInOne {
		t.Fatalf("%d refused descriptions in one minute wrote %d audit events, want %d", refusals, n, scopeRefusalsLoggedInOne)
	}
	if n := countLines(logs.all(), "WARN", refusedToolScopesOutside); n != scopeRefusalsLoggedInOne {
		t.Fatalf("%d refused descriptions in one minute wrote %d warnings, want %d", refusals, n, scopeRefusalsLoggedInOne)
	}

	r.adapter.sweepOnce(time.Now())
	if summaries := audit.failuresStarting(auditScopeRefusalsRepeated); len(summaries) != 0 {
		t.Fatalf("the refusals past the limit were summarised before their minute ended: %v", summaries)
	}
	r.adapter.sweepOnce(time.Now().Add(scopeRefusalLogWindow))
	r.adapter.sweepOnce(time.Now().Add(2 * scopeRefusalLogWindow))
	notRecorded := refusals - scopeRefusalsLoggedInOne
	summaries := audit.failuresStarting(auditScopeRefusalsRepeated)
	if want := fmt.Sprintf("%s: %d refusals", auditScopeRefusalsRepeated, notRecorded); len(summaries) != 1 || summaries[0] != want {
		t.Fatalf("summary audit events %v, want one %q", summaries, want)
	}
	logged := logs.all()
	if n := countLines(logged, "WARN", scopeRefusalsNotRecorded); n != 1 {
		t.Fatalf("the refusals past the limit were reported %d times, want once:\n%s", n, logged)
	}
	for _, want := range []string{"agentName=" + agentName, fmt.Sprintf("refusals=%d", notRecorded),
		fmt.Sprintf("recordedPerWindow=%d", scopeRefusalsLoggedInOne), "windowSeconds=60"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("the report does not carry %s:\n%s", want, logged)
		}
	}
	if n := audit.count(); n != scopeRefusalsLoggedInOne+2 {
		t.Fatalf("%d refused descriptions wrote %d audit events, want the accepted connection, %d refusals and one summary", refusals, n, scopeRefusalsLoggedInOne)
	}
}

func TestScopeRefusalsPastTheLimitAreCountedOnceWhenALaterRefusalIsRecordedFirst(t *testing.T) {
	const pastTheLimit = 3
	logs := captureAllLogs(t)
	audit := &authEvents{}
	var sinceStart atomic.Int64
	start := time.Now()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), authn: fakeAuth{}, opts: []runtime.Option{runtime.WithAuditLogger(audit)},
		agents: []any{claimsAgent(map[string]any{"allowed_tool_scopes": []any{"agent:claims:*"}})},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) {
			a.now = func() time.Time { return start.Add(time.Duration(sinceStart.Load())) }
		}})
	c := r.connect()
	for i := range scopeRefusalsLoggedInOne + pastTheLimit {
		c.send(describeWithToolScopes(fmt.Sprintf("agent:billing:verb%d", i)))
		c.next(typeError)
	}

	sinceStart.Store(int64(scopeRefusalLogWindow))
	c.send(describeWithToolScopes("agent:payments:use"))
	c.next(typeError)
	r.adapter.sweepOnce(start.Add(2 * scopeRefusalLogWindow))
	summaries := audit.failuresStarting(auditScopeRefusalsRepeated)
	if want := fmt.Sprintf("%s: %d refusals", auditScopeRefusalsRepeated, pastTheLimit); len(summaries) != 1 || summaries[0] != want {
		t.Fatalf("summary audit events %v, want one %q", summaries, want)
	}
	if n := countLines(logs.all(), "WARN", scopeRefusalsNotRecorded); n != 1 {
		t.Fatalf("the refusals past the limit were reported %d times, want once", n)
	}
	if n := audit.failures(auditToolScopesRefused); n != scopeRefusalsLoggedInOne+1 {
		t.Fatalf("the refusals recorded one by one wrote %d audit events, want %d", n, scopeRefusalsLoggedInOne+1)
	}
}

func TestScopeRefusalsPastTheLimitAreReportedWhenTheirAgentEndsBeforeTheMinuteDoes(t *testing.T) {
	const pastTheLimit = 3
	claimsOnly := map[string]any{"allowed_tool_scopes": []any{"agent:claims:*"}}
	for name, ends := range map[string]func(t *testing.T, l *linkRig){
		"removed from its entrypoint": func(_ *testing.T, l *linkRig) { l.reconfigure(linkAgent(billingDesk)) },
		"restarted with a new token": func(_ *testing.T, l *linkRig) {
			l.reconfigure(linkAgent(agentName, claimsOnly, withToken("link-token-replaced")), linkAgent(billingDesk))
		},
		"its entrypoint stops": func(t *testing.T, l *linkRig) {
			if err := l.adapter.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureAllLogs(t)
			audit := &authEvents{}
			l := newLinkRig(t, linkPlan{agents: []map[string]any{linkAgent(agentName, claimsOnly), linkAgent(billingDesk)},
				opts: append(rbacTools(), runtime.WithAuditLogger(audit))})
			c := l.connectAs(agentName, tokenOf(agentName))
			for i := range scopeRefusalsLoggedInOne + pastTheLimit {
				c.send(describeWithToolScopes(fmt.Sprintf("agent:billing:verb%d", i)))
				c.next(typeError)
			}
			if summaries := audit.failuresStarting(auditScopeRefusalsRepeated); len(summaries) != 0 {
				t.Fatalf("the refusals past the limit were summarised while their agent was still served: %v", summaries)
			}

			ends(t, l)
			summaries := audit.failuresStarting(auditScopeRefusalsRepeated)
			if want := fmt.Sprintf("%s: %d refusals", auditScopeRefusalsRepeated, pastTheLimit); len(summaries) != 1 || summaries[0] != want {
				t.Fatalf("summary audit events %v, want one %q", summaries, want)
			}
			l.adapter.sweepOnce(time.Now().Add(2 * scopeRefusalLogWindow))
			if again := audit.failuresStarting(auditScopeRefusalsRepeated); len(again) != 1 {
				t.Fatalf("a later sweep summarised the same refusals again: %v", again)
			}
			logged := logs.all()
			if n := countLines(logged, "WARN", scopeRefusalsNotRecorded); n != 1 {
				t.Fatalf("the refusals past the limit were reported %d times, want once:\n%s", n, logged)
			}
			if want := fmt.Sprintf("refusals=%d", pastTheLimit); !strings.Contains(logged, want) {
				t.Fatalf("the report does not carry %s:\n%s", want, logged)
			}
		})
	}
}

func TestATaskIsGrantedOnlyTheToolScopesTheAgentMayName(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, map[string]any{"allowed_tool_scopes": []any{"agent:claims:*"}}, rbacTools()...)
	holdsBoth := &auth.Identity{UserID: "alice", Scopes: []string{"agent:claims:use", "agent:billing:use"}}
	granted := r.adapter.agent(agentName).grantedToolScopes(t.Context(), holdsBoth, []string{"agent:claims:use", "agent:billing:use"})
	if !slices.Equal(granted, []string{"agent:claims:use"}) {
		t.Fatalf("granted %v to a user who holds both scopes, want only the one the agent may name", granted)
	}
}
