// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tool

import (
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
)

const sharedTestKey = "shared_oauth2"

type scopedTestHandler struct {
	key      string
	scopes   []string
	declared bool
}

func (h *scopedTestHandler) CredentialKey() string { return h.key }

func (h *scopedTestHandler) HandleAuthResponse(context.Context, *a2a.AuthResponseData, *Context) error {
	return nil
}

func (h *scopedTestHandler) ConfiguredScopes() ([]string, bool) { return h.scopes, h.declared }

func TestChooseAuthHandlerForSharedKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name               string
		registeredScopes   []string
		registeredDeclared bool
		incomingScopes     []string
		incomingDeclared   bool
		wantIncoming       bool
		wantIncomparable   bool
	}{
		{
			name:             "a wider incoming handler replaces a narrower one",
			registeredScopes: []string{"read"}, registeredDeclared: true,
			incomingScopes: []string{"read", "export"}, incomingDeclared: true,
			wantIncoming: true,
		},
		{
			name:             "a narrower incoming handler keeps the wider one registered",
			registeredScopes: []string{"read", "export"}, registeredDeclared: true,
			incomingScopes: []string{"read"}, incomingDeclared: true,
			wantIncoming: false,
		},
		{
			name:             "an incoming handler with the same scopes replaces the registered one",
			registeredScopes: []string{"export", "read"}, registeredDeclared: true,
			incomingScopes: []string{"read", "export"}, incomingDeclared: true,
			wantIncoming: true,
		},
		{
			name:             "incomparable scopes keep the incoming handler and are reported",
			registeredScopes: []string{"read", "calendar"}, registeredDeclared: true,
			incomingScopes: []string{"read", "mail"}, incomingDeclared: true,
			wantIncoming: true, wantIncomparable: true,
		},
		{
			name:             "a registered handler without declared scopes is replaced",
			registeredScopes: nil, registeredDeclared: false,
			incomingScopes: []string{"read"}, incomingDeclared: true,
			wantIncoming: true,
		},
		{
			name:             "an incoming handler without declared scopes replaces the registered one",
			registeredScopes: []string{"read", "export"}, registeredDeclared: true,
			incomingScopes: nil, incomingDeclared: false,
			wantIncoming: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			registered := &scopedTestHandler{key: sharedTestKey, scopes: tt.registeredScopes, declared: tt.registeredDeclared}
			incoming := &scopedTestHandler{key: sharedTestKey, scopes: tt.incomingScopes, declared: tt.incomingDeclared}

			chosen, incomparable := ChooseAuthHandlerForSharedKey(registered, incoming)

			if got := chosen == AuthResponseHandler(incoming); got != tt.wantIncoming {
				t.Errorf("chose the incoming handler = %v, want %v", got, tt.wantIncoming)
			}
			if incomparable != tt.wantIncomparable {
				t.Errorf("scopesIncomparable = %v, want %v", incomparable, tt.wantIncomparable)
			}
		})
	}
}

func TestChooseAuthHandlerForSharedKeyWithNothingRegistered(t *testing.T) {
	t.Parallel()
	incoming := &scopedTestHandler{key: sharedTestKey, scopes: []string{"read"}, declared: true}

	chosen, incomparable := ChooseAuthHandlerForSharedKey(nil, incoming)

	if chosen != AuthResponseHandler(incoming) || incomparable {
		t.Errorf("ChooseAuthHandlerForSharedKey(nil, incoming) = %v, %v; want incoming, false", chosen, incomparable)
	}
}

type swapTarget struct {
	key    string
	scopes []string
}

func TestSwapSharedKeyHandler(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		siblingScopes [][]string
		ownScopes     []string
		swapTo        []swapTarget
		want          map[string]string
		wantChoice    SharedKeyChoice
	}{
		{
			name:      "a lone tool narrowing its scopes replaces its own handler",
			ownScopes: []string{"read", "export"}, swapTo: []swapTarget{{key: sharedTestKey, scopes: []string{"read"}}},
			want:       map[string]string{sharedTestKey: "swapped"},
			wantChoice: SharedKeyChoice{CredentialKey: sharedTestKey},
		},
		{
			name:          "a tool narrowing beside a wider sibling leaves the sibling registered",
			siblingScopes: [][]string{{"read", "export"}}, ownScopes: []string{"read"},
			swapTo:     []swapTarget{{key: sharedTestKey, scopes: []string{"read"}}},
			want:       map[string]string{sharedTestKey: "sibling"},
			wantChoice: SharedKeyChoice{CredentialKey: sharedTestKey, KeptRegistered: true},
		},
		{
			name:          "a tool widening its own registered handler takes the slot",
			siblingScopes: [][]string{{"read"}}, ownScopes: []string{"read"},
			swapTo:     []swapTarget{{key: sharedTestKey, scopes: []string{"read", "export"}}},
			want:       map[string]string{sharedTestKey: "swapped"},
			wantChoice: SharedKeyChoice{CredentialKey: sharedTestKey},
		},
		{
			name:          "a tool swapping to scopes its sibling does not contain is reported",
			siblingScopes: [][]string{{"read", "export"}}, ownScopes: []string{"read"},
			swapTo:     []swapTarget{{key: sharedTestKey, scopes: []string{"read", "admin"}}},
			want:       map[string]string{sharedTestKey: "swapped"},
			wantChoice: SharedKeyChoice{CredentialKey: sharedTestKey, ScopesIncomparable: true},
		},
		{
			name:          "a tool moving to another key leaves its sibling on the shared key",
			siblingScopes: [][]string{{"read", "export"}}, ownScopes: []string{"read"},
			swapTo:     []swapTarget{{key: "other_oauth2", scopes: []string{"read"}}},
			want:       map[string]string{sharedTestKey: "sibling", "other_oauth2": "swapped"},
			wantChoice: SharedKeyChoice{CredentialKey: "other_oauth2"},
		},
		{
			name:      "a lone tool moving to another key frees the shared key",
			ownScopes: []string{"read", "export"}, swapTo: []swapTarget{{key: "other_oauth2", scopes: []string{"read"}}},
			want:       map[string]string{"other_oauth2": "swapped"},
			wantChoice: SharedKeyChoice{CredentialKey: "other_oauth2"},
		},
		{
			name:       "a lone tool dropping its auth frees the shared key",
			ownScopes:  []string{"read", "export"},
			want:       map[string]string{},
			wantChoice: SharedKeyChoice{},
		},
		{
			name:          "a tool dropping its auth beside a wider sibling leaves the sibling",
			siblingScopes: [][]string{{"read", "export"}}, ownScopes: []string{"read"},
			want:       map[string]string{sharedTestKey: "sibling"},
			wantChoice: SharedKeyChoice{},
		},
		{
			name:          "the slot holder dropping its auth leaves the key empty though a narrower sibling registered first",
			siblingScopes: [][]string{{"read"}}, ownScopes: []string{"read", "export"},
			want:       map[string]string{},
			wantChoice: SharedKeyChoice{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			handlers := map[string]AuthResponseHandler{}
			names := map[AuthResponseHandler]string{}
			for _, scopes := range tt.siblingScopes {
				sibling := &scopedTestHandler{key: sharedTestKey, scopes: scopes, declared: true}
				names[sibling] = "sibling"
				SwapSharedKeyHandler(handlers, nil, sibling)
			}
			own := &scopedTestHandler{key: sharedTestKey, scopes: tt.ownScopes, declared: true}
			names[own] = "own"
			SwapSharedKeyHandler(handlers, nil, own)
			var next AuthResponseHandler
			for _, target := range tt.swapTo {
				swapped := &scopedTestHandler{key: target.key, scopes: target.scopes, declared: true}
				names[swapped] = "swapped"
				next = swapped
			}

			choice := SwapSharedKeyHandler(handlers, own, next)

			got := map[string]string{}
			for key, handler := range handlers {
				got[key] = names[handler]
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("registered handlers by key (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantChoice, choice); diff != "" {
				t.Errorf("SharedKeyChoice (-want +got):\n%s", diff)
			}
		})
	}
}

type recordingSlogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *recordingSlogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingSlogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r)
	return nil
}

func (h *recordingSlogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingSlogHandler) WithGroup(string) slog.Handler      { return h }

type loggedLine struct {
	Level         slog.Level
	Message       string
	CredentialKey string
}

func TestSharedKeyChoiceLog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		choice SharedKeyChoice
		want   []loggedLine
	}{
		{
			name:   "incomparable scopes log a warning",
			choice: SharedKeyChoice{CredentialKey: sharedTestKey, ScopesIncomparable: true},
			want:   []loggedLine{{Level: slog.LevelWarn, Message: SharedCredentialKeyIncomparableScopesMessage, CredentialKey: sharedTestKey}},
		},
		{
			name:   "keeping the wider registered handler logs at debug",
			choice: SharedKeyChoice{CredentialKey: sharedTestKey, KeptRegistered: true},
			want:   []loggedLine{{Level: slog.LevelDebug, Message: SharedCredentialKeyKeptWiderHandlerMessage, CredentialKey: sharedTestKey}},
		},
		{
			name:   "taking the incoming handler logs nothing",
			choice: SharedKeyChoice{CredentialKey: sharedTestKey},
			want:   nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			capture := &recordingSlogHandler{}

			tt.choice.Log(slog.New(capture))

			var got []loggedLine
			for _, r := range capture.records {
				line := loggedLine{Level: r.Level, Message: r.Message}
				r.Attrs(func(a slog.Attr) bool {
					if a.Key == "credentialKey" {
						line.CredentialKey = a.Value.String()
					}
					return true
				})
				got = append(got, line)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("logged lines (-want +got):\n%s", diff)
			}
		})
	}
}
