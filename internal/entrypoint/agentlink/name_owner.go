// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentlink

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/health"
)

const (
	nameOwnerCheckInterval                 = 5 * time.Second
	waitForAnswersToTheGatewaysCardRequest = 2 * time.Second
	nameYieldReportInterval                = time.Minute
	nameInUseProblemPrefix                 = "agent_link:name_in_use:"
	nameInUseDetail                        = "Another agent on the mesh publishes this link agent's name, so the link agent is delivered no tasks. Rename one of the two agents."
	msgNameInUse                           = "another agent on the mesh publishes this agent's name: Agent Mesh delivers this agent no tasks until that agent is gone or one of the two is renamed"
	auditNameInUse                         = "agent name in use by another agent on the mesh"
	yieldedItsName                         = "agent link agent yields its name to another agent on the mesh: it is delivered no tasks and its card is taken down"
	yieldedItsNameAgain                    = "agent link agent yields its name again to the agent it yielded to in the last minute"
	yieldKeepsTheQueueForRequestsInHand    = "agent link agent keeps its request queue until the requests it has handed to its agent are settled: requests for the other agent that the broker already passed to this queue's reader wait until then"
	servesItsNameAgain                     = "agent link agent serves its name again: no other agent on the mesh publishes it"
	noOtherCardsAtFirst                    = "agent link knew no other agent's card when its wait for answers to the gateway's card request ended; a card that arrives later, such as an agent's periodic publish, makes it yield the name then"
)

func (s *agentState) otherPublishersOfItsNameLocked() []string {
	own := s.instanceID()
	var others []string
	for _, id := range s.a.core.AgentRegistry().InstanceIDs(s.cfg.Name) {
		if id != own {
			others = append(others, id)
		}
	}
	slices.Sort(others)
	return others
}

func (s *agentState) yieldsItsName() bool {
	s.mu.Lock()
	others := s.otherPublishersOfItsNameLocked()
	began, ended := len(s.yieldedTo) == 0 && len(others) > 0, len(s.yieldedTo) > 0 && len(others) == 0
	s.yieldedTo = others
	reported := s.yieldReported
	var connected []*conn
	var requestsInHand int
	if began {
		now := s.a.now()
		s.yieldedSince = now
		reported = !slices.Equal(others, s.yieldReportedTo) || now.Sub(s.yieldReportedAt) >= nameYieldReportInterval
		s.yieldReported = reported
		if reported {
			s.yieldReportedTo, s.yieldReportedAt = others, now
		}
		switch inHand := s.inflightLocked(); {
		case !s.dispatching:
		case inHand == 0:
			s.stopDispatch()
			s.dispatching = false
		default:
			requestsInHand = inHand
		}
		for _, c := range s.conns {
			connected = append(connected, c)
		}
	}
	s.mu.Unlock()
	switch {
	case began:
		s.yieldItsName(others, connected, reported, requestsInHand)
	case ended:
		s.serveItsNameAgain(reported)
	}
	return len(others) > 0
}

func (s *agentState) yieldingItsName() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.yieldedTo) > 0
}

func (s *agentState) yieldItsName(others []string, connected []*conn, reported bool, requestsInHand int) {
	if reported {
		s.a.logger.Warn(yieldedItsName, "agentName", s.cfg.Name, "otherInstances", others)
		s.a.auditConnect(s.ctx, s.cfg.Name, false, auditNameInUse)
	} else {
		s.a.logger.Debug(yieldedItsNameAgain, "agentName", s.cfg.Name, "otherInstances", others)
	}
	if requestsInHand > 0 {
		level := slog.LevelDebug
		if reported {
			level = slog.LevelWarn
		}
		s.a.logger.Log(s.ctx, level, yieldKeepsTheQueueForRequestsInHand, "agentName", s.cfg.Name, "inFlight", requestsInHand)
	}
	for _, c := range connected {
		c.sendError(errCodeForbidden, msgNameInUse, "")
	}
	s.requestCardSync()
}

func (s *agentState) serveItsNameAgain(reported bool) {
	if reported {
		s.a.logger.Info(servesItsNameAgain, "agentName", s.cfg.Name)
	} else {
		s.a.logger.Debug(servesItsNameAgain, "agentName", s.cfg.Name)
	}
	s.mu.Lock()
	dispatches := s.keepBound || s.stopped || s.hasConsumerLocked()
	s.mu.Unlock()
	if dispatches {
		s.ensureDispatch()
	}
	s.signalCapacity()
	s.requestCardSync()
	if s.wakeable() && s.cfg.Wake.OnStart {
		s.startListing(true)
	}
}

func (s *agentState) leaveToTheNamesOwner(m *broker.Message) {
	s.givingBack()
	s.giveBack(m)
	s.gaveBack()
}

func (s *agentState) nameInUseProblem() (health.Problem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.yieldedTo) == 0 {
		return health.Problem{}, false
	}
	return health.Problem{ID: nameInUseProblemPrefix + s.cfg.Name, Severity: health.Degraded, Detail: nameInUseDetail, Since: s.yieldedSince}, true
}

func (a *Adapter) HealthProblems() []health.Problem {
	var problems []health.Problem
	for _, s := range a.roster.all() {
		if p, yielding := s.nameInUseProblem(); yielding {
			problems = append(problems, p)
		}
	}
	return problems
}

func (a *Adapter) watchNameOwners(ctx context.Context) {
	t := time.NewTicker(a.nameOwnerCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, s := range a.roster.all() {
				s.yieldsItsName()
			}
		}
	}
}

func (a *Adapter) waitForTheFirstCards(ctx context.Context) {
	if sleepCtx(ctx, a.firstCardsWait) {
		a.endTheWaitForTheFirstCards()
	}
}

func (a *Adapter) endTheWaitForTheFirstCards() {
	a.firstCardsOnce.Do(func() {
		if a.anAgentWaitedForTheFirstCards() && !a.knowsAnotherPublishersCard() {
			a.logger.Info(noOtherCardsAtFirst, "waitSeconds", int(a.firstCardsWait/time.Second))
		}
		close(a.firstCardsWaited)
	})
}

func (a *Adapter) anAgentWaitedForTheFirstCards() bool {
	for _, s := range a.roster.all() {
		if !s.hasAPlatformInstanceName() {
			return true
		}
	}
	return false
}

func (a *Adapter) knowsAnotherPublishersCard() bool {
	registry := a.core.AgentRegistry()
	for _, card := range registry.List() {
		for _, id := range registry.InstanceIDs(card.Name) {
			if id != a2a.LinkAgentInstanceID(card.Name) {
				return true
			}
		}
	}
	return false
}

func (a *Adapter) awaitFirstCards(ctx context.Context) bool {
	select {
	case <-a.firstCardsWaited:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *agentState) hasAPlatformInstanceName() bool {
	_, _, generated := a2a.IDFromInstanceName(s.cfg.Name)
	return generated
}

func (s *agentState) awaitOtherAgentsCards(ctx context.Context) bool {
	if s.hasAPlatformInstanceName() {
		return ctx.Err() == nil
	}
	return s.a.awaitFirstCards(ctx)
}
