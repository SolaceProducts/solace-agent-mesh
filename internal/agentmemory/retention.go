// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"errors"
	"time"
)

const (
	SupersededRetention = 24 * time.Hour
	RejectedRetention   = 30 * 24 * time.Hour
	AuditRetention      = 365 * 24 * time.Hour
	WatermarkRetention  = 90 * 24 * time.Hour
)

const MaxDistillAttempts = 8

const (
	DistillBackoffBase = 10 * time.Minute
	DistillDeferral    = time.Hour
)

var ErrDistillDeferred = errors.New("agentmemory: distillation deferred, not failed")

func distillBackoff(attempts int) time.Duration {
	return DistillBackoffBase << max(attempts-1, 0)
}

const (
	ReviewQueueLimit             = 500
	MaxPendingProposalsPerAuthor = 20
)
