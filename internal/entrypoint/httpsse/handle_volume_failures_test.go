// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

type canceledVolumeStore struct {
	volume.Service
}

func (canceledVolumeStore) Create(context.Context, volume.CreateOptions) (string, error) {
	return "", context.Canceled
}

func (canceledVolumeStore) Get(context.Context, string) (*volume.Volume, error) {
	return nil, context.Canceled
}

func (canceledVolumeStore) List(context.Context, string, volume.ListFilter) ([]*volume.Volume, error) {
	return nil, context.Canceled
}

func (canceledVolumeStore) UserUsage(context.Context, string) (int64, error) {
	return 0, context.Canceled
}

type unreadableAfterCreateStore struct {
	volume.Service
}

func (unreadableAfterCreateStore) Get(context.Context, string) (*volume.Volume, error) {
	return nil, errUnreachableBucket
}

type canceledAfterCreateStore struct {
	volume.Service
	cancel context.CancelFunc
}

func (s canceledAfterCreateStore) Get(context.Context, string) (*volume.Volume, error) {
	s.cancel()
	return nil, context.Canceled
}

func TestVolumeCreateCanceledWhileReadingBackIsAClientDisconnect(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, path string
		wantStatus int
		wantBody   string
	}{
		{name: "v1", path: "/api/v1/volumes", wantStatus: statusClientClosed, wantBody: msgRequestCanceled},
		{name: "v2 writes nothing", path: "/api/v2/chat/volumes", wantStatus: http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			env.handler.volSvc = canceledAfterCreateStore{Service: env.handler.volSvc, cancel: cancel}
			var logs bytes.Buffer
			env.handler.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError}))
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, tc.path, strings.NewReader(`{"name":"new"}`))
			req.Header.Set("Content-Type", "application/json")
			subject := auth.NewTestSubject(auth.SubjectFields{UserID: "alice", Authenticated: true, Scopes: allVolumeScopes})
			req = req.WithContext(auth.ContextWithSubject(req.Context(), subject))
			rec := httptest.NewRecorder()

			env.mux.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status %d, want %d; body: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("body %s does not say %q", rec.Body.String(), tc.wantBody)
			}
			if tc.wantBody == "" && rec.Body.Len() != 0 {
				t.Errorf("body %s, want nothing written for a disconnected client", rec.Body.String())
			}
			if logs.Len() != 0 {
				t.Errorf("logged %q at ERROR for a client disconnect, want nothing", logs.String())
			}
			if strings.Contains(rec.Body.String(), "could not be read back") {
				t.Errorf("body %s reports a read-back failure for a client disconnect", rec.Body.String())
			}
		})
	}
}

func TestVolumeV1RoutesAnswerAClientDisconnectAsOne(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path, body string
	}{
		{name: "create", method: http.MethodPost, path: "/api/v1/volumes", body: `{"name":"new"}`},
		{name: "list", method: http.MethodGet, path: "/api/v1/volumes"},
		{name: "get", method: http.MethodGet, path: "/api/v1/volumes/vol-gone"},
		{name: "usage", method: http.MethodGet, path: "/api/v1/user/volumes/usage"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			env.handler.volSvc = canceledVolumeStore{Service: env.handler.volSvc}
			rec := env.serveAs(t, "alice", tc.method, tc.path, tc.body, allVolumeScopes...)
			if rec.Code != statusClientClosed {
				t.Fatalf("status %d, want %d; body: %s", rec.Code, statusClientClosed, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), msgRequestCanceled) {
				t.Errorf("body %s does not say %q", rec.Body.String(), msgRequestCanceled)
			}
		})
	}
}

func TestVolumeCreateThatCannotBeReadBackNamesTheCreatedVolumeAndNeverInvitesARetry(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, path string
	}{
		{name: "v1", path: "/api/v1/volumes"},
		{name: "v2", path: "/api/v2/chat/volumes"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			realStore := env.handler.volSvc
			env.handler.volSvc = unreadableAfterCreateStore{Service: realStore}
			rec := env.serveAs(t, "alice", http.MethodPost, tc.path, `{"name":"new"}`, allVolumeScopes...)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status %d, want 500; body: %s", rec.Code, rec.Body.String())
			}
			vols, err := realStore.List(t.Context(), "alice", volume.ListFilter{})
			if err != nil || len(vols) != 1 {
				t.Fatalf("created volumes = %d, err %v; want exactly 1", len(vols), err)
			}
			var body struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode %s: %v", rec.Body.String(), err)
			}
			if want := volumeCreatedButUnreadable(vols[0].ID, nil).Message; body.Message != want {
				t.Errorf("message = %q, want %q", body.Message, want)
			}
			if strings.Contains(body.Message, "Try again later") {
				t.Errorf("message %q invites a retry", body.Message)
			}
		})
	}
}
