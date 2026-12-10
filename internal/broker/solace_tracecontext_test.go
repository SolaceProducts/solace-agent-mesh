// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build !nosolace

package broker

import (
	"log/slog"
	"maps"
	"testing"

	"github.com/google/go-cmp/cmp"
	"solace.dev/go/messaging/pkg/solace/message"
)

const (
	otherTraceparent = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-00"
	brokerHop        = "00-4bf92f3577b34da6a3ce929d0e0e4736-b7ad6b7169203331-01"
	testTracestate   = "vendor=value"
)

func newTraceTestOutbound(t *testing.T) message.OutboundMessage {
	t.Helper()
	svc := unconnectedSolaceService(t)
	out, err := svc.MessageBuilder().BuildWithByteArrayPayload([]byte("p"))
	if err != nil {
		t.Fatalf("build outbound message: %v", err)
	}
	t.Cleanup(out.Dispose)
	return out
}

type contextReading struct {
	ok      bool
	traceID [16]byte
	spanID  [8]byte
	sampled bool
	state   string
}

func readCreation(t *testing.T, m message.OutboundMessage) contextReading {
	t.Helper()
	g, ok := m.(traceContextGetter)
	if !ok {
		t.Fatal("message does not implement traceContextGetter")
	}
	var r contextReading
	r.traceID, r.spanID, r.sampled, r.state, r.ok = g.GetCreationTraceContext()
	return r
}

func readTransport(t *testing.T, m message.OutboundMessage) contextReading {
	t.Helper()
	g, ok := m.(traceContextGetter)
	if !ok {
		t.Fatal("message does not implement traceContextGetter")
	}
	var r contextReading
	r.traceID, r.spanID, r.sampled, r.state, r.ok = g.GetTransportTraceContext()
	return r
}

func setTraceContexts(t *testing.T, m message.OutboundMessage, creation, transport string) {
	t.Helper()
	s, ok := m.(traceContextSetter)
	if !ok {
		t.Fatal("message does not implement traceContextSetter")
	}
	c, ok := parseTraceparent(creation)
	if !ok {
		t.Fatalf("bad creation traceparent %q", creation)
	}
	s.SetCreationTraceContext(c.traceID, c.spanID, c.sampled, nil)
	if transport == "" {
		return
	}
	tr, ok := parseTraceparent(transport)
	if !ok {
		t.Fatalf("bad transport traceparent %q", transport)
	}
	state := testTracestate
	s.SetTransportTraceContext(tr.traceID, tr.spanID, tr.sampled, &state)
}

func TestApplyOutboundTraceContextSetsCreationAndTransportFromTraceparent(t *testing.T) {
	t.Parallel()

	out := newTraceTestOutbound(t)
	props := map[string]string{"traceparent": validTraceparent, "tracestate": testTracestate}
	applyOutboundTraceContext(slog.Default(), out, props)

	want, _ := parseTraceparent(validTraceparent)
	wantReading := contextReading{ok: true, traceID: want.traceID, spanID: want.spanID, sampled: true, state: testTracestate}
	if diff := cmp.Diff(wantReading, readCreation(t, out), cmp.AllowUnexported(contextReading{})); diff != "" {
		t.Errorf("creation context mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantReading, readTransport(t, out), cmp.AllowUnexported(contextReading{})); diff != "" {
		t.Errorf("transport context mismatch (-want +got):\n%s", diff)
	}
}

func TestBuildTracedMessageCarriesThePayloadAndTheTraceContext(t *testing.T) {
	t.Parallel()

	msg := &Message{Payload: []byte("p"), UserProperties: map[string]string{"traceparent": validTraceparent, "tracestate": testTracestate}}
	out, err := buildTracedMessage(slog.Default(), unconnectedSolaceService(t).MessageBuilder(), msg)
	if err != nil {
		t.Fatalf("buildTracedMessage: %v", err)
	}
	t.Cleanup(out.Dispose)

	if payload, ok := out.GetPayloadAsBytes(); !ok || string(payload) != "p" {
		t.Errorf("payload = %q (%v), want %q", payload, ok, "p")
	}
	want, _ := parseTraceparent(validTraceparent)
	wantReading := contextReading{ok: true, traceID: want.traceID, spanID: want.spanID, sampled: true, state: testTracestate}
	if diff := cmp.Diff(wantReading, readCreation(t, out), cmp.AllowUnexported(contextReading{})); diff != "" {
		t.Errorf("creation context mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantReading, readTransport(t, out), cmp.AllowUnexported(contextReading{})); diff != "" {
		t.Errorf("transport context mismatch (-want +got):\n%s", diff)
	}
}

func TestApplyOutboundTraceContextOmitsTracestateWhenAbsent(t *testing.T) {
	t.Parallel()

	out := newTraceTestOutbound(t)
	applyOutboundTraceContext(slog.Default(), out, map[string]string{"traceparent": otherTraceparent})

	got := readCreation(t, out)
	if !got.ok || got.state != "" || got.sampled {
		t.Errorf("creation context = %+v, want ok, unsampled, empty tracestate", got)
	}
}

func TestApplyOutboundTraceContextIgnoresMissingOrInvalidTraceparent(t *testing.T) {
	t.Parallel()

	for name, props := range map[string]map[string]string{
		"nil props":      nil,
		"no traceparent": {"k": "v"},
		"invalid":        {"traceparent": "garbage"},
		"all zero ids":   {"traceparent": "00-00000000000000000000000000000000-0000000000000000-01"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := newTraceTestOutbound(t)
			applyOutboundTraceContext(slog.Default(), out, props)
			if got := readCreation(t, out); got.ok {
				t.Errorf("creation context = %+v, want none", got)
			}
			if got := readTransport(t, out); got.ok {
				t.Errorf("transport context = %+v, want none", got)
			}
		})
	}
}

func TestApplyOutboundTraceContextToleratesMessagesWithoutSetters(t *testing.T) {
	applyOutboundTraceContext(slog.Default(), struct{}{}, map[string]string{"traceparent": validTraceparent})
}

func TestApplyInboundTraceContextPrefersTransportOnlyWhenOptionReturnsTrue(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		prefer func() bool
		want   string
		wantTS string
		hasTS  bool
	}{
		{"option returns true", func() bool { return true }, brokerHop, testTracestate, true},
		{"option returns false", func() bool { return false }, validTraceparent, "", false},
		{"option nil", nil, validTraceparent, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := newTraceTestOutbound(t)
			setTraceContexts(t, in, validTraceparent, brokerHop)
			props := map[string]string{"traceparent": validTraceparent, "tracestate": "old=1"}
			applyInboundTraceContext(in, props, inboundTraceOptions{preferTransport: tt.prefer})
			if props["traceparent"] != tt.want {
				t.Errorf("traceparent = %q, want %q", props["traceparent"], tt.want)
			}
			if tt.hasTS {
				if props["tracestate"] != tt.wantTS {
					t.Errorf("tracestate = %q, want %q", props["tracestate"], tt.wantTS)
				}
			} else if props["tracestate"] != "old=1" {
				t.Errorf("tracestate = %q, want untouched", props["tracestate"])
			}
		})
	}
}

func TestApplyInboundTraceContextDeletesTracestateWhenTransportHasNone(t *testing.T) {
	t.Parallel()

	in := newTraceTestOutbound(t)
	tc, _ := parseTraceparent(brokerHop)
	in.(traceContextSetter).SetTransportTraceContext(tc.traceID, tc.spanID, tc.sampled, nil)
	props := map[string]string{"traceparent": validTraceparent, "tracestate": "old=1"}
	applyInboundTraceContext(in, props, inboundTraceOptions{preferTransport: func() bool { return true }})

	if props["traceparent"] != brokerHop {
		t.Errorf("traceparent = %q, want %q", props["traceparent"], brokerHop)
	}
	if _, ok := props["tracestate"]; ok {
		t.Errorf("tracestate = %q, want deleted", props["tracestate"])
	}
}

func TestApplyInboundTraceContextKeepsTraceparentWhenTheBrokerStartedAnotherTrace(t *testing.T) {
	t.Parallel()

	in := newTraceTestOutbound(t)
	setTraceContexts(t, in, otherTraceparent, otherTraceparent)
	props := map[string]string{"traceparent": validTraceparent, "tracestate": "old=1"}
	applyInboundTraceContext(in, props, inboundTraceOptions{preferTransport: func() bool { return true }})

	want := map[string]string{"traceparent": validTraceparent, "tracestate": "old=1"}
	if diff := cmp.Diff(want, props); diff != "" {
		t.Errorf("props changed (-want +got):\n%s", diff)
	}
}

func TestApplyInboundTraceContextKeepsTheBrokersTraceOutWhenTheMessageHasNoUsableTraceparent(t *testing.T) {
	t.Parallel()

	for name, props := range map[string]map[string]string{
		"missing": {},
		"invalid": {"traceparent": "not-a-traceparent"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := newTraceTestOutbound(t)
			setTraceContexts(t, in, otherTraceparent, otherTraceparent)
			want := maps.Clone(props)
			applyInboundTraceContext(in, props, inboundTraceOptions{preferTransport: func() bool { return true }})

			if diff := cmp.Diff(want, props); diff != "" {
				t.Errorf("props changed (-want +got):\n%s", diff)
			}
		})
	}
}

func TestApplyInboundTraceContextFallsBackToTheCreationContextInsteadOfTheBrokers(t *testing.T) {
	t.Parallel()

	in := newTraceTestOutbound(t)
	setTraceContexts(t, in, validTraceparent, otherTraceparent)
	props := map[string]string{}
	applyInboundTraceContext(in, props, inboundTraceOptions{
		preferTransport:  func() bool { return true },
		creationFallback: true,
	})

	if diff := cmp.Diff(map[string]string{"traceparent": validTraceparent}, props); diff != "" {
		t.Errorf("props (-want +got):\n%s", diff)
	}
}

type zeroSpanTransportContext struct {
	traceID [16]byte
}

func (zeroSpanTransportContext) GetCreationTraceContext() ([16]byte, [8]byte, bool, string, bool) {
	return [16]byte{}, [8]byte{}, false, "", false
}

func (z zeroSpanTransportContext) GetTransportTraceContext() ([16]byte, [8]byte, bool, string, bool) {
	return z.traceID, [8]byte{}, true, "", true
}

func TestApplyInboundTraceContextIgnoresATransportContextWithAZeroSpanID(t *testing.T) {
	t.Parallel()

	current, _ := parseTraceparent(validTraceparent)
	props := map[string]string{"traceparent": validTraceparent}
	applyInboundTraceContext(zeroSpanTransportContext{traceID: current.traceID}, props, inboundTraceOptions{preferTransport: func() bool { return true }})

	if diff := cmp.Diff(map[string]string{"traceparent": validTraceparent}, props); diff != "" {
		t.Errorf("props changed (-want +got):\n%s", diff)
	}
}

func TestApplyInboundTraceContextCreationFallbackFillsOnlyEmptyTraceparent(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		fallback bool
		props    map[string]string
		want     map[string]string
	}{
		{"fills when enabled and empty", true, map[string]string{}, map[string]string{"traceparent": validTraceparent}},
		{"does not fill when disabled", false, map[string]string{}, map[string]string{}},
		{"does not override existing", true, map[string]string{"traceparent": otherTraceparent}, map[string]string{"traceparent": otherTraceparent}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := newTraceTestOutbound(t)
			setTraceContexts(t, in, validTraceparent, "")
			applyInboundTraceContext(in, tt.props, inboundTraceOptions{creationFallback: tt.fallback})
			if diff := cmp.Diff(tt.want, tt.props); diff != "" {
				t.Errorf("props mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestApplyInboundTraceContextLeavesPropsUntouchedWithoutContext(t *testing.T) {
	t.Parallel()

	in := newTraceTestOutbound(t)
	props := map[string]string{"traceparent": otherTraceparent, "tracestate": "old=1"}
	want := map[string]string{"traceparent": otherTraceparent, "tracestate": "old=1"}
	applyInboundTraceContext(in, props, inboundTraceOptions{
		preferTransport:  func() bool { return true },
		creationFallback: true,
	})
	if diff := cmp.Diff(want, props); diff != "" {
		t.Errorf("props mismatch (-want +got):\n%s", diff)
	}
}

func TestApplyInboundTraceContextToleratesMessagesWithoutGetters(t *testing.T) {
	t.Parallel()

	props := map[string]string{"traceparent": otherTraceparent}
	applyInboundTraceContext(struct{}{}, props, inboundTraceOptions{preferTransport: func() bool { return true }, creationFallback: true})
	if props["traceparent"] != otherTraceparent {
		t.Errorf("traceparent = %q, want untouched", props["traceparent"])
	}
}
