// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

const EndsWithTaskMetadataKey = "ends_with_task"

type SessionCursor struct {
	AppName, UserID, SessionID string
}

func (c SessionCursor) AtStart() bool {
	return c == SessionCursor{}
}

func MarkEndsWithTask(sess *Session) {
	if sess.Metadata == nil {
		sess.Metadata = map[string]any{}
	}
	sess.Metadata[EndsWithTaskMetadataKey] = true
}

func endsWithTask(sess *Session) bool {
	marked, _ := sess.Metadata[EndsWithTaskMetadataKey].(bool)
	return marked
}
