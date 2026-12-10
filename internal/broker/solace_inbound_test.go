// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build !nosolace

package broker

import (
	"testing"
	"time"

	"solace.dev/go/messaging/pkg/solace/message"
	"solace.dev/go/messaging/pkg/solace/message/rgmid"
	"solace.dev/go/messaging/pkg/solace/message/sdt"
)

type fakeDelivered struct {
	message.InboundMessage
	redelivered bool
	rgmid       rgmid.ReplicationGroupMessageID
	sentAt      time.Time
}

func (fakeDelivered) GetPayloadAsString() (string, bool) { return "", false }
func (fakeDelivered) GetPayloadAsMap() (sdt.Map, bool)   { return nil, false }
func (fakeDelivered) GetPayloadAsBytes() ([]byte, bool)  { return []byte(`{}`), true }
func (fakeDelivered) GetProperties() sdt.Map             { return nil }
func (fakeDelivered) GetDestinationName() string         { return "ns/a2a/v1/status" }
func (fakeDelivered) GetCorrelationID() (string, bool)   { return "", false }
func (f fakeDelivered) IsRedelivered() bool              { return f.redelivered }
func (f fakeDelivered) GetSenderTimestamp() (time.Time, bool) {
	return f.sentAt, !f.sentAt.IsZero()
}
func (f fakeDelivered) GetReplicationGroupMessageID() (rgmid.ReplicationGroupMessageID, bool) {
	return f.rgmid, f.rgmid != nil
}

type fakeRGMID struct {
	rgmid.ReplicationGroupMessageID
}

func (fakeRGMID) String() string { return "rmid1:56405-d5fecb7eab6-00000000-00000054" }

func TestInboundToMessage_CarriesTheRedeliveredFlagAndReplicationID(t *testing.T) {
	t.Parallel()
	msg := inboundToMessage(fakeDelivered{redelivered: true, rgmid: fakeRGMID{}}, inboundTraceOptions{}, nil, nil)
	if !msg.Redelivered || msg.ReplicationGroupMessageID != "rmid1:56405-d5fecb7eab6-00000000-00000054" {
		t.Fatalf("message = redelivered %v id %q, want the inbound message's flag and id", msg.Redelivered, msg.ReplicationGroupMessageID)
	}

	msg = inboundToMessage(fakeDelivered{}, inboundTraceOptions{}, nil, nil)
	if msg.Redelivered || msg.ReplicationGroupMessageID != "" || !msg.SentAt.IsZero() {
		t.Fatalf("message without an id = redelivered %v id %q sent %v, want none", msg.Redelivered, msg.ReplicationGroupMessageID, msg.SentAt)
	}
}

func TestInboundToMessage_CarriesTheSenderTimestamp(t *testing.T) {
	t.Parallel()
	sent := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	if msg := inboundToMessage(fakeDelivered{sentAt: sent}, inboundTraceOptions{}, nil, nil); !msg.SentAt.Equal(sent) {
		t.Fatalf("message sent at %v, want the sender's timestamp %v", msg.SentAt, sent)
	}
}

type fakeTracedDelivered struct {
	fakeDelivered
	creation, transport w3cTraceContext
}

func (f fakeTracedDelivered) GetProperties() sdt.Map {
	return sdt.Map{userPropertyTraceparent: validTraceparent}
}

func (f fakeTracedDelivered) GetCreationTraceContext() ([16]byte, [8]byte, bool, string, bool) {
	return f.creation.traceID, f.creation.spanID, f.creation.sampled, "", !f.creation.isZero()
}

func (f fakeTracedDelivered) GetTransportTraceContext() ([16]byte, [8]byte, bool, string, bool) {
	return f.transport.traceID, f.transport.spanID, f.transport.sampled, "", !f.transport.isZero()
}

func TestInboundToMessage_TakesTheTransportTraceContextWhenPreferred(t *testing.T) {
	t.Parallel()
	hop, _ := parseTraceparent(brokerHop)
	in := fakeTracedDelivered{transport: hop}
	prefer := inboundTraceOptions{preferTransport: func() bool { return true }}

	for name, msg := range map[string]*Message{
		"direct":     inboundToMessage(in, prefer, nil, nil),
		"persistent": persistentInboundToMessage(in, prefer, nil, nil),
	} {
		if got := msg.UserProperties[userPropertyTraceparent]; got != brokerHop {
			t.Errorf("%s message traceparent = %q, want the transport context %q", name, got, brokerHop)
		}
	}
	if got := inboundToMessage(in, inboundTraceOptions{}, nil, nil).UserProperties[userPropertyTraceparent]; got != validTraceparent {
		t.Errorf("traceparent without the preference = %q, want the user property %q", got, validTraceparent)
	}
}
