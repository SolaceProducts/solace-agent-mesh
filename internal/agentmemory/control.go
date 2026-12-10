// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import "time"

type UserSettings struct {
	UserID    string
	Disabled  bool
	ErasedAt  time.Time
	UpdatedAt time.Time
}

type ActorType string

const (
	ActorAgent ActorType = "agent"
	ActorHuman ActorType = "human"
)

type AuditAction string

const (
	AuditAdd       AuditAction = "add"
	AuditPatch     AuditAction = "patch"
	AuditSupersede AuditAction = "supersede"
	AuditDelete    AuditAction = "delete"
	AuditApprove   AuditAction = "approve"
	AuditReject    AuditAction = "reject"
	AuditRevoke    AuditAction = "revoke"
	AuditErase     AuditAction = "erase"
	AuditDisable   AuditAction = "disable"
	AuditEnable    AuditAction = "enable"
)

type AuditEvent struct {
	ID            string
	At            time.Time
	ActorType     ActorType
	ActorID       string
	Action        AuditAction
	EntryID       string
	Scope         Scope
	SubjectUserID string
	Origin        Origin
	SourceTaskID  string
}

type SessionQuery struct {
	AgentName        string
	UserID           string
	ProjectID        string
	AnyProject       bool
	ExcludeSessionID string
	Limit            int
}

type WatermarkKey struct {
	SessionID string
	AgentName string
	UserID    string
}

type Watermark struct {
	SessionID        string
	AgentName        string
	UserID           string
	SessionUserID    string
	ProjectID        string
	UserUUID         string
	DistilledThrough time.Time
	LastSeenAt       time.Time
	DistilledAt      time.Time
	Attempts         int
	LastAttemptAt    time.Time
	NextAttemptAt    time.Time
}

func (w Watermark) Key() WatermarkKey {
	return WatermarkKey{SessionID: w.SessionID, AgentName: w.AgentName, UserID: w.UserID}
}
