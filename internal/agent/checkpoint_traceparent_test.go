// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import "testing"

func TestCheckpointKeepsTheStoredTraceparent(t *testing.T) {
	const (
		traceparent = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
		tracestate  = "vendor=value"
	)
	state := fullTaskState()
	state.UserProps.TraceParent = traceparent
	state.UserProps.TraceState = tracestate

	blob, err := marshalTaskState(state)
	if err != nil {
		t.Fatalf("marshalTaskState: %v", err)
	}
	got, err := unmarshalTaskState(blob)
	if err != nil {
		t.Fatalf("unmarshalTaskState: %v", err)
	}
	if got.UserProps.TraceParent != traceparent || got.UserProps.TraceState != tracestate {
		t.Fatalf("restored (traceparent, tracestate) = (%q, %q), want (%q, %q)",
			got.UserProps.TraceParent, got.UserProps.TraceState, traceparent, tracestate)
	}
}
