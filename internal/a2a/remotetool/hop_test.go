// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remotetool

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestHopCount(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		props map[string]string
		want  int
	}{
		{name: "call that never hopped counts zero", props: map[string]string{"replyTo": "r"}, want: 0},
		{name: "call that hopped three times counts three", props: map[string]string{"strHopCount": "3"}, want: 3},
		{name: "count that is not a number counts zero", props: map[string]string{"strHopCount": "many"}, want: 0},
		{name: "negative count counts zero", props: map[string]string{"strHopCount": "-4"}, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := HopCount(tc.props); got != tc.want {
				t.Errorf("HopCount(%v) = %d, want %d", tc.props, got, tc.want)
			}
		})
	}
}

func TestHoppedOnAnotherQueue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		props map[string]string
		want  bool
	}{
		{name: "call that never hopped belongs to every queue", props: map[string]string{"replyTo": "r"}, want: false},
		{name: "copy hopped on this queue belongs here", props: map[string]string{"strHopQueue": "ns/q/str/default"}, want: false},
		{name: "copy hopped on another queue does not belong here", props: map[string]string{"strHopQueue": "ns/q/str/gpu"}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := HoppedOnAnotherQueue(tc.props, "ns/q/str/default"); got != tc.want {
				t.Errorf("HoppedOnAnotherQueue(%v, ns/q/str/default) = %t, want %t", tc.props, got, tc.want)
			}
		})
	}
}

func TestDeadline(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		props      map[string]string
		wantUnixMs int64
		wantOK     bool
	}{
		{name: "deadline in milliseconds is read", props: map[string]string{"deadlineUnixMs": "1795000000123"}, wantUnixMs: 1795000000123, wantOK: true},
		{name: "call without a deadline has none", props: map[string]string{"replyTo": "r"}, wantUnixMs: 0, wantOK: false},
		{name: "deadline that is not a number is ignored", props: map[string]string{"deadlineUnixMs": "soon"}, wantUnixMs: 0, wantOK: false},
		{name: "zero deadline is ignored", props: map[string]string{"deadlineUnixMs": "0"}, wantUnixMs: 0, wantOK: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := Deadline(tc.props)
			gotUnixMs := int64(0)
			if ok {
				gotUnixMs = got.UnixMilli()
			}
			if gotUnixMs != tc.wantUnixMs || ok != tc.wantOK {
				t.Errorf("Deadline(%v) = %d, %t, want %d, %t", tc.props, gotUnixMs, ok, tc.wantUnixMs, tc.wantOK)
			}
		})
	}
}

func TestHopProperties(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		props map[string]string
		want  map[string]string
	}{
		{
			name:  "first hop keeps the call's properties and adds count queue and deadline",
			props: map[string]string{"replyTo": "ns/reply/1", "authToken": "jwt", "somethingNewer": "kept"},
			want: map[string]string{
				"replyTo": "ns/reply/1", "authToken": "jwt", "somethingNewer": "kept",
				"strHopCount": "1", "strHopQueue": "ns/q/str/default", "deadlineUnixMs": "1795000000123",
			},
		},
		{
			name:  "later hop raises the count by one",
			props: map[string]string{"replyTo": "ns/reply/1", "strHopCount": "7", "strHopQueue": "ns/q/str/default", "deadlineUnixMs": "1795000000123"},
			want: map[string]string{
				"replyTo":     "ns/reply/1",
				"strHopCount": "8", "strHopQueue": "ns/q/str/default", "deadlineUnixMs": "1795000000123",
			},
		},
		{
			name:  "call with no properties still gets count queue and deadline",
			props: nil,
			want:  map[string]string{"strHopCount": "1", "strHopQueue": "ns/q/str/default", "deadlineUnixMs": "1795000000123"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := HopProperties(tc.props, "ns/q/str/default", time.UnixMilli(1795000000123))
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("HopProperties(%v) mismatch (-want +got):\n%s", tc.props, diff)
			}
		})
	}
}

func TestHopPropertiesLeavesTheReceivedCallUnchanged(t *testing.T) {
	t.Parallel()
	props := map[string]string{"replyTo": "ns/reply/1", "strHopCount": "2"}
	HopProperties(props, "ns/q/str/default", time.UnixMilli(1795000000123))
	want := map[string]string{"replyTo": "ns/reply/1", "strHopCount": "2"}
	if diff := cmp.Diff(want, props); diff != "" {
		t.Errorf("received properties after HopProperties mismatch (-want +got):\n%s", diff)
	}
}

func TestUserPropertiesDeadlineOnTheWire(t *testing.T) {
	t.Parallel()
	encoded := (&UserProperties{ReplyTo: "ns/reply/1", DeadlineUnixMs: 1795000000123}).Encode()
	wantEncoded := map[string]string{
		"replyTo": "ns/reply/1", "statusTo": "", "clientId": "", "userId": "",
		"deadlineUnixMs": "1795000000123",
	}
	if diff := cmp.Diff(wantEncoded, encoded); diff != "" {
		t.Errorf("Encode() mismatch (-want +got):\n%s", diff)
	}
	decoded := DecodeUserProperties(map[string]string{"replyTo": "ns/reply/1", "deadlineUnixMs": "1795000000123"})
	wantDecoded := UserProperties{ReplyTo: "ns/reply/1", DeadlineUnixMs: 1795000000123}
	if diff := cmp.Diff(wantDecoded, decoded); diff != "" {
		t.Errorf("DecodeUserProperties() mismatch (-want +got):\n%s", diff)
	}
	withoutDeadline := (&UserProperties{ReplyTo: "ns/reply/1"}).Encode()
	if _, present := withoutDeadline["deadlineUnixMs"]; present {
		t.Errorf("Encode() without a deadline = %v, want no deadlineUnixMs key", withoutDeadline)
	}
}
