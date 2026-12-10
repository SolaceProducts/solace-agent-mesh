// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"encoding/hex"
	"sync/atomic"

	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/hmacutil"
)

type UserIDMode string

const (
	UserIDModeRaw    UserIDMode = "raw"
	UserIDModeHashed UserIDMode = "hashed"
	UserIDModeOmit   UserIDMode = "omit"
)

const MinUserIDSaltBytes = 16

type userIDPolicy struct {
	mode UserIDMode
	salt []byte
}

var userIDSettings atomic.Pointer[userIDPolicy]

func init() { SetUserIDMode(UserIDModeRaw, nil) }

func SetUserIDMode(mode UserIDMode, salt []byte) {
	if mode == "" {
		mode = UserIDModeRaw
	}
	userIDSettings.Store(&userIDPolicy{mode: mode, salt: append([]byte(nil), salt...)})
}

const (
	userIDHashPrefix = "h1:"
	userIDHashDomain = "sam.otel.user_id\x00"
)

func HashUserID(salt []byte, userID string) string {
	return userIDHashPrefix + hex.EncodeToString(hmacutil.Sum(salt, []byte(userIDHashDomain+userID)))
}

func exportedUserID(userID string) string {
	if userID == "" {
		return ""
	}
	p := userIDSettings.Load()
	switch p.mode {
	case UserIDModeHashed:
		return HashUserID(p.salt, userID)
	case UserIDModeRaw:
		if CaptureContent() {
			return userID
		}
	}
	return ""
}

func RecordsRawUserID(span trace.Span) bool {
	return RecordsContent(span) && userIDSettings.Load().mode == UserIDModeRaw
}
