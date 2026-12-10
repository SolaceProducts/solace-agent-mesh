// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"context"
	"errors"
	"log/slog"
	"unicode/utf8"
)

var ErrNotPending = errors.New("agentmemory: entry is not waiting for review")

type UserView struct {
	Entries  []Entry
	Settings UserSettings
	Usage    Usage
	Limits   Config
}

func (s *Service) UserMemory(ctx context.Context, userID string, limits Config) (UserView, error) {
	scope := Scope{Kind: ScopeUser, ID: userID}
	now := s.now()
	entries, err := s.store.List(ctx, scope, now)
	if err != nil {
		return UserView{}, err
	}
	settings, err := s.store.Settings(ctx, userID)
	if err != nil {
		return UserView{}, err
	}
	usage, err := s.store.Usage(ctx, scope, now)
	if err != nil {
		return UserView{}, err
	}
	return UserView{Entries: entries, Settings: settings, Usage: usage, Limits: limits.WithDefaults()}, nil
}

func (s *Service) AddByPerson(ctx context.Context, userID string, limits Config, kind Kind, content string) (Entry, error) {
	if !kind.Valid() {
		return Entry{}, ErrInvalidKind
	}
	limits = limits.WithDefaults()
	clean, err := screen(content, limits.MaxEntryChars)
	if err != nil {
		return Entry{}, err
	}
	scope := Scope{Kind: ScopeUser, ID: userID}
	usage, err := s.store.Usage(ctx, scope, s.now())
	if err != nil {
		return Entry{}, err
	}
	if full := limits.overflow(usage, 1, utf8.RuneCountInString(clean)); full != nil {
		return Entry{}, full
	}
	entry, created, err := s.store.Add(ctx, scope, s.personEntry(userID, kind, clean))
	if err != nil {
		return Entry{}, err
	}
	if created {
		s.personAudit(ctx, userID, AuditAdd, entry)
		return entry, nil
	}
	if entry.CreatorType == CreatorHuman {
		return entry, nil
	}
	next, err := s.store.Supersede(ctx, scope, entry.ID, entry.Version, s.personEntry(userID, kind, clean))
	if err != nil {
		return Entry{}, err
	}
	s.personAudit(ctx, userID, AuditSupersede, entry)
	s.personAudit(ctx, userID, AuditAdd, next)
	return next, nil
}

func (s *Service) personEntry(userID string, kind Kind, content string) NewEntry {
	return NewEntry{
		Kind: kind, Content: content, Origin: OriginHumanEdit, CreatorType: CreatorHuman,
		AuthorID: userID, ProvenanceAt: s.now(),
	}
}

func (s *Service) personAudit(ctx context.Context, userID string, action AuditAction, entry Entry) {
	s.recordAudit(ctx, AuditEvent{
		ActorType: ActorHuman, ActorID: userID, Action: action, EntryID: entry.ID, Scope: entry.Scope,
		SubjectUserID: userID, Origin: entry.Origin,
	})
}

func (s *Service) EditByPerson(ctx context.Context, userID string, limits Config, id string, version int, kind Kind, content string) (Entry, error) {
	scope := Scope{Kind: ScopeUser, ID: userID}
	old, err := s.store.Get(ctx, scope, id)
	if err != nil {
		return Entry{}, err
	}
	if old.SupersededBy != "" {
		return Entry{}, ErrOptimisticLock
	}
	if kind == "" {
		kind = old.Kind
	}
	if !kind.Valid() {
		return Entry{}, ErrInvalidKind
	}
	limits = limits.WithDefaults()
	clean, err := screen(content, limits.MaxEntryChars)
	if err != nil {
		return Entry{}, err
	}
	usage, err := s.store.Usage(ctx, scope, s.now())
	if err != nil {
		return Entry{}, err
	}
	if full := limits.growthOverflow(usage, old.Content, clean); full != nil {
		return Entry{}, full
	}
	next, err := s.store.Supersede(ctx, scope, id, version, s.personEntry(userID, kind, clean))
	if err != nil {
		return Entry{}, err
	}
	s.skipSessionsOf(ctx, s.logger, changeEdit, id, []Entry{old})
	s.personAudit(ctx, userID, AuditSupersede, old)
	s.personAudit(ctx, userID, AuditAdd, next)
	return next, nil
}

func (s *Service) DeleteByPerson(ctx context.Context, userID, id string) error {
	scope := Scope{Kind: ScopeUser, ID: userID}
	entry, err := s.store.Get(ctx, scope, id)
	if err != nil {
		return err
	}
	removed, err := s.store.Delete(ctx, scope, id)
	if err != nil {
		return err
	}
	s.skipSessionsOf(ctx, s.logger, changeDelete, id, removed)
	s.personAudit(ctx, userID, AuditDelete, entry)
	return nil
}

type sessionOfNote struct {
	sessionID, authorID string
}

const (
	changeDelete = "delete"
	changeEdit   = "edit"
	changeForget = "forget"
)

func (s *Service) skipSessionsOf(ctx context.Context, logger *slog.Logger, change, changedID string, removed []Entry) {
	skipped := map[sessionOfNote]bool{}
	for _, entry := range removed {
		source := sessionOfNote{sessionID: entry.SourceSessionID, authorID: entry.AuthorID}
		if source.sessionID == "" || source.authorID == "" || skipped[source] {
			continue
		}
		skipped[source] = true
		through := s.now()
		moved, err := s.store.SkipSessionThrough(ctx, source.sessionID, source.authorID, through)
		if err != nil {
			logger.WarnContext(ctx, "agent memory session not skipped, so the note may be learned again",
				"change", change, "entryID", changedID, "sessionID", source.sessionID, "error", err)
			continue
		}
		if moved {
			logger.DebugContext(ctx, "agent memory session skipped",
				"change", change, "entryID", changedID, "sessionID", source.sessionID, "through", through)
		}
	}
}

func (s *Service) SetEnabled(ctx context.Context, userID string, enabled bool) error {
	if err := s.store.SetDisabled(ctx, userID, !enabled, s.now()); err != nil {
		return err
	}
	action := AuditEnable
	if !enabled {
		action = AuditDisable
	}
	s.recordAudit(ctx, AuditEvent{ActorType: ActorHuman, ActorID: userID, Action: action, SubjectUserID: userID})
	return nil
}

func (s *Service) Erase(ctx context.Context, userID string) (int, error) {
	return s.store.Erase(ctx, userID, s.now())
}

func (s *Service) AuditTrail(ctx context.Context, userID string, limit int) ([]AuditEvent, error) {
	return s.store.ListAudit(ctx, userID, limit)
}

func (s *Service) ProjectMemory(ctx context.Context, projectID string) ([]Entry, error) {
	return s.store.List(ctx, Scope{Kind: ScopeProject, ID: projectID}, s.now())
}

func (s *Service) DeleteProjectEntry(ctx context.Context, actorID, projectID, id string) error {
	scope := Scope{Kind: ScopeProject, ID: projectID}
	entry, err := s.store.Get(ctx, scope, id)
	if err != nil {
		return err
	}
	removed, err := s.store.Delete(ctx, scope, id)
	if err != nil {
		return err
	}
	s.skipSessionsOf(ctx, s.logger, changeDelete, id, removed)
	s.recordAudit(ctx, AuditEvent{
		ActorType: ActorHuman, ActorID: actorID, Action: AuditDelete, EntryID: id, Scope: scope,
		SubjectUserID: entry.AuthorID, Origin: entry.Origin,
	})
	return nil
}

func (s *Service) PurgeProject(ctx context.Context, actorID, projectID string) (int, error) {
	scope := Scope{Kind: ScopeProject, ID: projectID}
	purged, err := s.store.PurgeProject(ctx, projectID)
	if err != nil {
		return 0, err
	}
	for _, author := range purged.Authors {
		s.recordAudit(ctx, AuditEvent{ActorType: ActorHuman, ActorID: actorID, Action: AuditDelete, Scope: scope, SubjectUserID: author})
	}
	return purged.Deleted, nil
}

func (s *Service) PendingKnowledge(ctx context.Context) ([]Entry, error) {
	return s.store.ListByReview(ctx, ScopeAgent, ReviewPending)
}

func (s *Service) Knowledge(ctx context.Context) ([]Entry, error) {
	pending, err := s.store.ListByReview(ctx, ScopeAgent, ReviewPending)
	if err != nil {
		return nil, err
	}
	approved, err := s.store.ListByReview(ctx, ScopeAgent, ReviewApproved)
	if err != nil {
		return nil, err
	}
	return append(pending, approved...), nil
}

func (s *Service) AgentKnowledge(ctx context.Context, agentName string) ([]Entry, error) {
	return s.store.List(ctx, Scope{Kind: ScopeAgent, ID: agentName}, s.now())
}

func (s *Service) ReviewKnowledge(ctx context.Context, reviewerID string, limits Config, agentName, id string, version int, approve bool) (Entry, error) {
	return s.reviewKnowledge(ctx, reviewerID, &limits, agentName, id, version, approve)
}

func (s *Service) ReviewHostedKnowledge(ctx context.Context, reviewerID, agentName, id string, version int, approve bool) (Entry, error) {
	limits, hosted := s.LimitsFor(agentName)
	if !hosted && approve {
		return Entry{}, ErrLimitsUnknown
	}
	if !hosted {
		return s.reviewKnowledge(ctx, reviewerID, nil, agentName, id, version, approve)
	}
	return s.reviewKnowledge(ctx, reviewerID, &limits, agentName, id, version, approve)
}

func (s *Service) reviewKnowledge(ctx context.Context, reviewerID string, limits *Config, agentName, id string, version int, approve bool) (Entry, error) {
	scope := Scope{Kind: ScopeAgent, ID: agentName}
	entry, err := s.store.Get(ctx, scope, id)
	if err != nil {
		return Entry{}, err
	}
	if entry.Version != version {
		return Entry{}, ErrOptimisticLock
	}
	revoking := entry.ReviewState == ReviewApproved && !approve
	if entry.ReviewState != ReviewPending && !revoking {
		return Entry{}, ErrNotPending
	}
	state, action := ReviewApproved, AuditApprove
	switch {
	case !approve && revoking:
		state, action = ReviewRejected, AuditRevoke
	case !approve:
		state, action = ReviewRejected, AuditReject
	}
	if approve && limits != nil {
		usage, usageErr := s.store.Usage(ctx, scope, s.now())
		if usageErr != nil {
			return Entry{}, usageErr
		}
		if full := limits.WithDefaults().overflow(usage, 1, utf8.RuneCountInString(entry.Content)); full != nil {
			return Entry{}, full
		}
	}
	reviewed, err := s.store.SetReview(ctx, scope, id, version, entry.ReviewState, state)
	if err != nil {
		return Entry{}, err
	}
	s.recordAudit(ctx, AuditEvent{
		ActorType: ActorHuman, ActorID: reviewerID, Action: action, EntryID: id, Scope: scope,
		SubjectUserID: entry.AuthorID, Origin: entry.Origin, SourceTaskID: entry.SourceTaskID,
	})
	return reviewed, nil
}
