// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package broker

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	validTraceparent   = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	unsampledTraceID   = "4bf92f3577b34da6a3ce929d0e0e4736"
	unsampledParentRaw = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00"
)

func TestParseTraceparent(t *testing.T) {
	t.Parallel()

	wantTraceID := [16]byte{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36}
	wantSpanID := [8]byte{0x00, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7}

	tests := []struct {
		name   string
		in     string
		want   w3cTraceContext
		wantOK bool
	}{
		{"sampled flag set", validTraceparent, w3cTraceContext{traceID: wantTraceID, spanID: wantSpanID, sampled: true}, true},
		{"unsampled flag clear", unsampledParentRaw, w3cTraceContext{traceID: wantTraceID, spanID: wantSpanID}, true},
		{"sampled bit among other flags", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-03", w3cTraceContext{traceID: wantTraceID, spanID: wantSpanID, sampled: true}, true},
		{"future version with extra fields accepted", "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-extra", w3cTraceContext{traceID: wantTraceID, spanID: wantSpanID, sampled: true}, true},
		{"future version exact length accepted", "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", w3cTraceContext{traceID: wantTraceID, spanID: wantSpanID, sampled: true}, true},
		{"future version extra without separator rejected", "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01extra", w3cTraceContext{}, false},
		{"version 00 with extra fields rejected", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-extra", w3cTraceContext{}, false},
		{"version ff rejected", "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", w3cTraceContext{}, false},
		{"uppercase trace id rejected", "00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01", w3cTraceContext{}, false},
		{"uppercase span id rejected", "00-4bf92f3577b34da6a3ce929d0e0e4736-00F067AA0BA902B7-01", w3cTraceContext{}, false},
		{"non hex trace id rejected", "00-4bf92f3577b34da6a3ce929d0e0e473g-00f067aa0ba902b7-01", w3cTraceContext{}, false},
		{"all zero trace id rejected", "00-00000000000000000000000000000000-00f067aa0ba902b7-01", w3cTraceContext{}, false},
		{"all zero span id rejected", "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01", w3cTraceContext{}, false},
		{"malformed separator rejected", "00_4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", w3cTraceContext{}, false},
		{"missing flags rejected", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7", w3cTraceContext{}, false},
		{"too short rejected", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-0", w3cTraceContext{}, false},
		{"empty rejected", "", w3cTraceContext{}, false},
		{"non hex flags rejected", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-zz", w3cTraceContext{}, false},
		{"non hex version rejected", "zz-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", w3cTraceContext{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseTraceparent(tt.in)
			if ok != tt.wantOK {
				t.Fatalf("parseTraceparent(%q) ok = %v, want %v", tt.in, ok, tt.wantOK)
			}
			if diff := cmp.Diff(tt.want, got, cmp.AllowUnexported(w3cTraceContext{})); diff != "" {
				t.Errorf("parseTraceparent(%q) mismatch (-want +got):\n%s", tt.in, diff)
			}
		})
	}
}

func TestFormatTraceparentRoundTripsThroughParse(t *testing.T) {
	t.Parallel()

	for _, in := range []string{validTraceparent, unsampledParentRaw} {
		tc, ok := parseTraceparent(in)
		if !ok {
			t.Fatalf("parseTraceparent(%q) not ok", in)
		}
		if got := tc.format(); got != in {
			t.Errorf("format() = %q, want %q", got, in)
		}
	}
}

func TestParseTraceparentKeepsTraceIDBytes(t *testing.T) {
	t.Parallel()

	tc, ok := parseTraceparent(validTraceparent)
	if !ok {
		t.Fatal("parseTraceparent not ok")
	}
	if got := tc.format()[3:35]; got != unsampledTraceID {
		t.Errorf("trace id = %q, want %q", got, unsampledTraceID)
	}
}
