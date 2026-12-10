// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package broker

import "encoding/hex"

const (
	traceparentLen      = 55
	traceparentVersion  = "00"
	traceparentSampled  = 0x01
	traceparentTraceEnd = 35
	traceparentSpanEnd  = 52
)

type w3cTraceContext struct {
	traceID [16]byte
	spanID  [8]byte
	sampled bool
}

func parseTraceparent(s string) (w3cTraceContext, bool) {
	var zero w3cTraceContext
	if len(s) < traceparentLen {
		return zero, false
	}
	version, ok := lowerHexByte(s[0:2])
	if !ok || version == 0xff {
		return zero, false
	}
	if version == 0 {
		if len(s) != traceparentLen {
			return zero, false
		}
	} else if len(s) > traceparentLen && s[traceparentLen] != '-' {
		return zero, false
	}
	if s[2] != '-' || s[traceparentTraceEnd] != '-' || s[traceparentSpanEnd] != '-' {
		return zero, false
	}
	var tc w3cTraceContext
	if !decodeLowerHex(tc.traceID[:], s[3:traceparentTraceEnd]) || !decodeLowerHex(tc.spanID[:], s[traceparentTraceEnd+1:traceparentSpanEnd]) {
		return zero, false
	}
	flags, ok := lowerHexByte(s[traceparentSpanEnd+1 : traceparentLen])
	if !ok || tc.isZero() {
		return zero, false
	}
	tc.sampled = flags&traceparentSampled != 0
	return tc, true
}

func (tc w3cTraceContext) isZero() bool {
	return tc.traceID == [16]byte{} || tc.spanID == [8]byte{}
}

func (tc w3cTraceContext) format() string {
	flags := byte(0)
	if tc.sampled {
		flags = traceparentSampled
	}
	return traceparentVersion + "-" + hex.EncodeToString(tc.traceID[:]) + "-" + hex.EncodeToString(tc.spanID[:]) + "-" + hex.EncodeToString([]byte{flags})
}

func lowerHexByte(s string) (byte, bool) {
	var b [1]byte
	if !decodeLowerHex(b[:], s) {
		return 0, false
	}
	return b[0], true
}

func decodeLowerHex(dst []byte, s string) bool {
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	_, err := hex.Decode(dst, []byte(s))
	return err == nil
}
