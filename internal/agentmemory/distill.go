// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
)

type ProposalAction string

const (
	ProposeAdd       ProposalAction = "add"
	ProposeUpdate    ProposalAction = "update"
	ProposeSupersede ProposalAction = "supersede"
	ProposeNoop      ProposalAction = "noop"
)

type Proposal struct {
	Action  ProposalAction
	Scope   ScopeKind
	Kind    Kind
	Content string
	ID      string
	OldText string
}

var ErrPassSuperseded = errors.New("agentmemory: the distillation pass was overtaken by a change to its session")

type ApplyResult struct {
	Added, Updated, Superseded, Skipped, Refused, Failed int
	Stopped                                              bool
	Err                                                  error
}

func (h *Handle) Apply(ctx context.Context, proposals []Proposal) ApplyResult {
	var res ApplyResult
	for _, p := range proposals {
		var err error
		switch p.Action {
		case ProposeAdd:
			var created bool
			_, _, created, err = h.addTo(ctx, p.Scope, p.Kind, p.Content)
			if err == nil && created {
				res.Added++
			}
		case ProposeUpdate:
			_, _, err = h.Patch(ctx, p.ID, p.OldText, p.Content)
			if err == nil {
				res.Updated++
			}
		case ProposeSupersede:
			_, err = h.Supersede(ctx, p.ID, p.Kind, p.Content)
			if errors.Is(err, ErrNotYourNote) {
				var created bool
				_, _, created, err = h.addTo(ctx, ScopeProject, p.Kind, p.Content)
				if err == nil && created {
					res.Added++
				}
			} else if err == nil {
				res.Superseded++
			}
		default:
			res.Skipped++
			continue
		}
		if errors.Is(err, ErrPassSuperseded) {
			res.Stopped = true
			return res
		}
		if _, guardFailed := errors.AsType[*guardFailedError](err); guardFailed {
			res.Failed++
			if res.Err == nil {
				res.Err = err
			}
			return res
		}
		switch {
		case err == nil:
		case isRefusal(err):
			res.Refused++
			h.logger.DebugContext(ctx, "agent memory proposal refused", "action", string(p.Action),
				"scope", string(p.Scope), "reason", refusalReason(err))
		default:
			res.Failed++
			if res.Err == nil {
				res.Err = err
			}
		}
	}
	return res
}

var refusals = []error{
	ErrInvalidKind, ErrEmptyContent, ErrContentTooLong, ErrSensitiveContent, ErrInstructionContent,
	ErrSpanNotFound, ErrSpanAmbiguous, ErrHumanAuthored, ErrNoProject, ErrInvalidScope, ErrNotFound,
	ErrDuplicate, ErrErased, ErrScreenRefused, ErrTooManyProposals, ErrNotYourNote, ErrRejectedBefore, ErrToolResultTask,
}

func isRefusal(err error) bool {
	if _, full := errors.AsType[*FullError](err); full {
		return true
	}
	return slices.ContainsFunc(refusals, func(known error) bool { return errors.Is(err, known) })
}

func refusalReason(err error) string {
	for _, known := range refusals {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "memory is full"
}

type Distiller interface {
	DistillSession(ctx context.Context, w Watermark) error
}

type distillers struct {
	mu       sync.Mutex
	byName   map[string]Distiller
	hosted   map[string]any
	unhosted string
}

func (s *Service) RegisterHosted(agentName string, owner any) {
	s.distill.mu.Lock()
	defer s.distill.mu.Unlock()
	if s.distill.hosted == nil {
		s.distill.hosted = map[string]any{}
	}
	s.distill.hosted[agentName] = owner
}

func (s *Service) UnregisterHosted(agentName string, owner any) {
	s.distill.mu.Lock()
	defer s.distill.mu.Unlock()
	if s.distill.hosted[agentName] == owner {
		delete(s.distill.hosted, agentName)
	}
}

func (s *Service) HostsAgent(agentName string) (hosted, distills bool) {
	s.distill.mu.Lock()
	defer s.distill.mu.Unlock()
	_, hosted = s.distill.hosted[agentName]
	_, distills = s.distill.byName[agentName]
	return hosted, distills
}

func (s *Service) hostedAgents() []string {
	s.distill.mu.Lock()
	defer s.distill.mu.Unlock()
	names := map[string]bool{}
	for name := range s.distill.byName {
		names[name] = true
	}
	for name := range s.distill.hosted {
		names[name] = true
	}
	return slices.Sorted(maps.Keys(names))
}

func (s *Service) RegisterDistiller(agentName string, d Distiller) {
	s.distill.mu.Lock()
	defer s.distill.mu.Unlock()
	if s.distill.byName == nil {
		s.distill.byName = map[string]Distiller{}
	}
	s.distill.byName[agentName] = d
}

func (s *Service) UnregisterDistiller(agentName string, d Distiller) {
	s.distill.mu.Lock()
	defer s.distill.mu.Unlock()
	if s.distill.byName[agentName] == d {
		delete(s.distill.byName, agentName)
	}
}

func (s *Service) registeredDistillers() map[string]Distiller {
	s.distill.mu.Lock()
	defer s.distill.mu.Unlock()
	return maps.Clone(s.distill.byName)
}

const DistillIdle = 30 * time.Minute

const distillBatch = 20

const distillSessionTimeout = 5 * time.Minute

func (s *Service) DistillDue(ctx context.Context) (int, error) {
	byName := s.registeredDistillers()
	now := s.now()
	s.reportUnhostedAgents(ctx, s.hostedAgents(), now)
	if len(byName) == 0 {
		return 0, nil
	}
	due, err := s.store.DueSessions(ctx, slices.Sorted(maps.Keys(byName)), now.Add(-DistillIdle), now, distillBatch)
	if err != nil {
		return 0, err
	}
	handled, failed, deferred := 0, 0, 0
	for _, w := range due {
		err := s.distillOne(ctx, byName[w.AgentName], w)
		if ctx.Err() != nil {
			return handled, ctx.Err()
		}
		handled++
		switch {
		case err == nil:
		case errors.Is(err, ErrDistillDeferred):
			deferred++
			s.recordDistillFailure(ctx, w, err)
		default:
			failed++
			s.recordDistillFailure(ctx, w, err)
		}
	}
	if deferred > 0 {
		s.logger.InfoContext(ctx, "agent memory sessions not distilled yet; trying again later", "deferred", deferred, "due", len(due))
	}
	if failed > 0 && failed == len(due)-deferred {
		return len(due), fmt.Errorf("agent memory: every one of %d due sessions failed to distill", failed)
	}
	return len(due), nil
}

func (s *Service) HasDueSessionsOfUnhostedAgents(ctx context.Context) bool {
	now := s.now()
	names, err := s.store.DueAgentsOutside(ctx, s.hostedAgents(), now.Add(-DistillIdle), now)
	if err != nil {
		s.logger.WarnContext(ctx, "agent memory could not check for due sessions of agents not started yet; distilling without waiting", "error", err)
		return false
	}
	return len(names) > 0
}

func (s *Service) reportUnhostedAgents(ctx context.Context, hosted []string, now time.Time) {
	names, err := s.store.DueAgentsOutside(ctx, hosted, now.Add(-DistillIdle), now)
	if err != nil {
		s.logger.WarnContext(ctx, "agent memory could not check for sessions of agents this process does not host", "error", err)
		return
	}
	key := strings.Join(names, ",")
	s.distill.mu.Lock()
	changed := key != s.distill.unhosted
	s.distill.unhosted = key
	s.distill.mu.Unlock()
	switch {
	case len(names) == 0:
	case changed:
		s.logger.WarnContext(ctx, "agent memory sessions are due for agents this process does not host; they stay undistilled until an AWE process that hosts them leads",
			"agents", names)
	default:
		s.logger.DebugContext(ctx, "agent memory sessions are still due for agents this process does not host", "agents", names)
	}
}

func (s *Service) distillOne(ctx context.Context, d Distiller, w Watermark) (err error) {
	ctx, cancel := context.WithTimeout(ctx, s.distillTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			s.logger.ErrorContext(ctx, "agent memory distiller panicked", "agentName", w.AgentName, "sessionID", w.SessionID,
				"panic", fmt.Sprintf("%T", r), "stack", string(debug.Stack()))
			err = fmt.Errorf("agent memory: the distiller panicked (%T)", r)
		}
	}()
	return d.DistillSession(ctx, w)
}

func (s *Service) recordDistillFailure(ctx context.Context, w Watermark, cause error) {
	now := s.now()
	attempts := w.Attempts + 1
	next := now.Add(distillBackoff(attempts))
	if errors.Is(cause, ErrDistillDeferred) {
		attempts, next = w.Attempts, now.Add(DistillDeferral)
	}
	if err := s.store.RecordDistillAttempt(ctx, w.Key(), attempts, now, next); err != nil {
		s.logger.WarnContext(ctx, "agent memory distill attempt not recorded",
			"agentName", w.AgentName, "sessionID", w.SessionID, "error", err)
	}
	if errors.Is(cause, ErrDistillDeferred) {
		return
	}
	if attempts >= MaxDistillAttempts {
		s.logger.ErrorContext(ctx, "agent memory session not distilled; giving up until the session is used again",
			"agentName", w.AgentName, "sessionID", w.SessionID, "attempts", attempts, "error", cause)
		return
	}
	s.logger.WarnContext(ctx, "agent memory session not distilled",
		"agentName", w.AgentName, "sessionID", w.SessionID, "attempts", attempts, "error", cause)
}

func (s *Service) Sweep(ctx context.Context) (int, error) {
	n, err := s.store.Sweep(ctx, s.now())
	if err == nil && n > 0 {
		s.logger.DebugContext(ctx, "agent memory swept", "entries", n)
	}
	return n, err
}

func (s *Service) ForSession(ctx context.Context, w Watermark, cfg Config, startedAt time.Time) (*Handle, error) {
	h, err := s.forUser(ctx, w.UserID, w.AgentName, cfg, Source{
		SessionID: w.SessionID, ProjectID: w.ProjectID, StartedAt: startedAt,
	})
	if h == nil || err != nil {
		return nil, err
	}
	return h.WithOrigin(OriginBackground), nil
}

func (h *Handle) Related(ctx context.Context, text string, limit int) ([]Entry, error) {
	entries, err := h.readable(ctx, h.svc.now())
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e Entry) bool {
		return e.Scope.Kind == ScopeAgent || h.writtenByAnotherMember(e) || !e.AutomaticContext()
	})
	if len(entries) <= limit {
		return entries, nil
	}
	hits := rank(entries, memoryTokens(text), 0)
	return hits[:min(len(hits), limit)], nil
}
