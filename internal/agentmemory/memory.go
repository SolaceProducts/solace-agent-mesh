// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"context"
	"errors"
	"slices"
	"time"
)

type ScopeKind string

const (
	ScopeUser    ScopeKind = "user"
	ScopeProject ScopeKind = "project"
	ScopeAgent   ScopeKind = "agent"
)

type Scope struct {
	Kind ScopeKind
	ID   string
}

type Kind string

const (
	KindProfile    Kind = "profile"
	KindPreference Kind = "preference"
	KindFact       Kind = "fact"
	KindProcedure  Kind = "procedure"
	KindCorrection Kind = "correction"
)

var Kinds = []Kind{KindCorrection, KindPreference, KindProfile, KindFact, KindProcedure}

func (k Kind) Valid() bool { return slices.Contains(Kinds, k) }

type Origin string

const (
	OriginUserTurn   Origin = "user_turn"
	OriginToolResult Origin = "tool_result"
	OriginBackground Origin = "background"
	OriginHumanEdit  Origin = "human_edit"
)

type CreatorType string

const (
	CreatorHuman CreatorType = "human"
	CreatorAgent CreatorType = "agent"
)

type ReviewState string

const (
	ReviewNone     ReviewState = "none"
	ReviewPending  ReviewState = "pending"
	ReviewApproved ReviewState = "approved"
	ReviewRejected ReviewState = "rejected"
)

var origins = []Origin{OriginUserTurn, OriginToolResult, OriginBackground, OriginHumanEdit}

func (s ScopeKind) valid() bool {
	return s == ScopeUser || s == ScopeProject || s == ScopeAgent
}

func validateNew(scope Scope, e NewEntry) (NewEntry, error) {
	switch {
	case !scope.Kind.valid() || scope.ID == "",
		!e.Kind.Valid(),
		!slices.Contains(origins, e.Origin),
		e.CreatorType != CreatorHuman && e.CreatorType != CreatorAgent,
		e.AuthorID == "":
		return NewEntry{}, ErrInvalidEntry
	}
	want := ReviewNone
	if scope.Kind == ScopeAgent {
		want = ReviewPending
	}
	if e.ReviewState != "" && e.ReviewState != want {
		return NewEntry{}, ErrInvalidEntry
	}
	e.ReviewState = want
	return e, nil
}

func validateReview(scope Scope, from, to ReviewState) error {
	pendingDecided := from == ReviewPending && (to == ReviewApproved || to == ReviewRejected)
	approvedRevoked := from == ReviewApproved && to == ReviewRejected
	if scope.Kind != ScopeAgent || (!pendingDecided && !approvedRevoked) {
		return ErrInvalidEntry
	}
	return nil
}

func (r ReviewState) readable() bool { return r == "" || r == ReviewNone || r == ReviewApproved }

type Entry struct {
	ID              string
	Scope           Scope
	AgentName       string
	Kind            Kind
	Content         string
	ContentHash     string
	Origin          Origin
	SourceSessionID string
	SourceTaskID    string
	CreatorType     CreatorType
	AuthorID        string
	ProvenanceAt    time.Time
	ReviewState     ReviewState
	Version         int
	SupersededBy    string
	UseCount        int
	LastUsedAt      time.Time
	ExpiresAt       time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type NewEntry struct {
	AgentName       string
	Kind            Kind
	Content         string
	Origin          Origin
	SourceSessionID string
	SourceTaskID    string
	CreatorType     CreatorType
	AuthorID        string
	ProvenanceAt    time.Time
	ReviewState     ReviewState
	ExpiresAt       time.Time
}

type Usage struct {
	Entries int
	Chars   int
}

var (
	ErrNotFound       = errors.New("agentmemory: entry not found")
	ErrOptimisticLock = errors.New("agentmemory: entry changed concurrently")
	ErrErased         = errors.New("agentmemory: the author's memory was erased or turned off")
	ErrDuplicate      = errors.New("agentmemory: an entry with this content already exists")
)

type WatermarkStore interface {
	TouchSession(ctx context.Context, w Watermark) error
	DueSessions(ctx context.Context, agentNames []string, idleBefore, now time.Time, limit int) ([]Watermark, error)
	UserSessions(ctx context.Context, q SessionQuery) ([]Watermark, error)
	AdvanceWatermark(ctx context.Context, key WatermarkKey, from, to, at time.Time) (bool, error)
	SkipSessionThrough(ctx context.Context, sessionID, userID string, through time.Time) (moved bool, err error)
	GetWatermark(ctx context.Context, key WatermarkKey) (Watermark, error)
	DeleteWatermark(ctx context.Context, key WatermarkKey) error
	RecordDistillAttempt(ctx context.Context, key WatermarkKey, attempts int, at, next time.Time) error
}

type PatchWriter struct {
	AuthorID  string
	StartedAt time.Time
	Origin    Origin
}

type PurgeResult struct {
	Deleted int
	Authors []string
}

type Store interface {
	Add(ctx context.Context, scope Scope, e NewEntry) (entry Entry, created bool, err error)
	Get(ctx context.Context, scope Scope, id string) (Entry, error)
	Patch(ctx context.Context, scope Scope, id string, version int, content string, by PatchWriter) (Entry, error)
	Delete(ctx context.Context, scope Scope, id string) ([]Entry, error)
	ListLive(ctx context.Context, scope Scope, agentName string, now time.Time) ([]Entry, error)
	Usage(ctx context.Context, scope Scope, now time.Time) (Usage, error)
	MarkUsed(ctx context.Context, scope Scope, ids []string, at time.Time) error
	Supersede(ctx context.Context, scope Scope, id string, version int, e NewEntry) (Entry, error)
	List(ctx context.Context, scope Scope, now time.Time) ([]Entry, error)
	ListByReview(ctx context.Context, kind ScopeKind, state ReviewState) ([]Entry, error)
	CountPending(ctx context.Context, agentName, authorID string) (int, error)
	PurgeProject(ctx context.Context, projectID string) (PurgeResult, error)
	SetReview(ctx context.Context, scope Scope, id string, version int, from, to ReviewState) (Entry, error)

	Settings(ctx context.Context, userID string) (UserSettings, error)
	SetDisabled(ctx context.Context, userID string, disabled bool, at time.Time) error
	Erase(ctx context.Context, userID string, at time.Time) (int, error)
	Sweep(ctx context.Context, now time.Time) (int, error)

	RecordAudit(ctx context.Context, ev AuditEvent) error
	ListAudit(ctx context.Context, subjectUserID string, limit int) ([]AuditEvent, error)

	TouchSession(ctx context.Context, w Watermark) error
	DueSessions(ctx context.Context, agentNames []string, idleBefore, now time.Time, limit int) ([]Watermark, error)
	DueAgentsOutside(ctx context.Context, agentNames []string, idleBefore, now time.Time) ([]string, error)
	UserSessions(ctx context.Context, q SessionQuery) ([]Watermark, error)
	AdvanceWatermark(ctx context.Context, key WatermarkKey, from, to, at time.Time) (bool, error)
	SkipSessionThrough(ctx context.Context, sessionID, userID string, through time.Time) (moved bool, err error)
	GetWatermark(ctx context.Context, key WatermarkKey) (Watermark, error)
	DeleteWatermark(ctx context.Context, key WatermarkKey) error
	RecordDistillAttempt(ctx context.Context, key WatermarkKey, attempts int, at, next time.Time) error

	Close() error
}
