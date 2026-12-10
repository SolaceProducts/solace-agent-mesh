// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/config"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/str"
)

func s3EndpointThatAnswers(t *testing.T, putStatus int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.Method {
		case http.MethodPut:
			w.WriteHeader(putStatus)
			if putStatus != http.StatusOK {
				_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code><Message>m</Message></Error>")
			}
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSTRConstructorsAllowDirectObjectStoreVolumesOnlyWithSingleUser(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name         string
		volumeConfig map[string]any
		wantDegraded bool
	}{
		{"missing single_user requires isolation", map[string]any{"type": "objectstore"}, true},
		{"single_user allows direct mode", map[string]any{"type": "objectstore", "single_user": true}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reg := features.NewRegistry()
			reg.Register(features.Definition{Key: volumesFeatureKey, Default: true})
			brk := broker.NewDevBroker()
			if err := brk.Connect(t.Context()); err != nil {
				t.Fatalf("Connect: %v", err)
			}
			t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })
			svc := runtime.NewRuntime(brk, nil, runtime.WithFeatureRegistry(reg)).Services()
			appCfg := config.FromMap(map[string]any{
				"namespace":        "volume-bootstrap",
				"sandbox":          map[string]any{"mode": "direct"},
				"artifact_service": map[string]any{"type": "memory"},
				"volume_service":   tt.volumeConfig,
			})
			embedded, err := NewEmbeddedSTRWorker(svc, appCfg)
			if err != nil {
				t.Fatalf("NewEmbeddedSTRWorker: %v", err)
			}
			cfg, err := str.ParseWorkerConfig(appCfg)
			if err != nil {
				t.Fatalf("ParseWorkerConfig: %v", err)
			}
			cfg.WorkerID = "standalone"
			standalone, err := NewSTRWorkerFromConfig(svc, cfg, appCfg)
			if err != nil {
				t.Fatalf("NewSTRWorkerFromConfig: %v", err)
			}
			for i, worker := range []*str.Worker{embedded, standalone} {
				if err := worker.Init(t.Context(), nil); err != nil {
					t.Fatalf("worker %d Init: %v", i, err)
				}
				err := worker.Health()
				if tt.wantDegraded {
					if !errors.Is(err, runtime.ErrDegraded) || !strings.Contains(err.Error(), "fresh_proc") {
						t.Errorf("worker %d Health() = %v, want degradation due to missing isolation", i, err)
					}
				} else if err != nil {
					t.Errorf("worker %d Health() = %v, want healthy", i, err)
				}
			}
		})
	}
}

func s3ArtifactService(endpoint string) map[string]any {
	return map[string]any{
		"type":                  "s3",
		"bucket_name":           "b",
		"endpoint_url":          endpoint,
		"aws_access_key_id":     "k",
		"aws_secret_access_key": "s",
		"retry_max_attempts":    1,
	}
}

func TestNewObjectVolumesMarksTheBackendUnavailableUnlessItIsSafe(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	tests := []struct {
		name            string
		volumesOn       bool
		artifactService map[string]any
		singleUser      bool
		wantStore       bool
		wantUnavailable string
		wantDisabled    bool
	}{
		{"volumes feature off", false, map[string]any{"type": "memory"}, false, false, "the volumes feature is off", true},
		{"store honours conditional writes", true, map[string]any{"type": "memory"}, true, true, "", false},
		{"store overwrites despite If-None-Match", true, s3ArtifactService(s3EndpointThatAnswers(t, http.StatusOK)), false, true, "the artifact store does not honour conditional writes, so two saves of one volume could overwrite each other (SeaweedFS needs 4.48 or later)", false},
		{"store refuses the probe", true, s3ArtifactService(s3EndpointThatAnswers(t, http.StatusForbidden)), false, true, "the artifact store could not be checked for conditional writes", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := features.NewRegistry()
			reg.Register(features.Definition{Key: volumesFeatureKey, Default: tt.volumesOn})
			svc := runtime.NewRuntime(nil, config.FromMap(nil), runtime.WithFeatureRegistry(reg)).Services()
			volumeCfg := map[string]any{"type": "objectstore", "single_user": tt.singleUser, "max_volume_files": "7", "max_volume_bytes": "512"}
			appCfg := config.FromMap(map[string]any{"artifact_service": tt.artifactService, "volume_service": volumeCfg})

			got := newObjectVolumes(svc, appCfg, volumeCfg)

			reason := got.Unavailable
			if got.Probe != nil {
				reason = got.Probe.Check(t.Context())
			}
			if (got.Store != nil) != tt.wantStore || reason != tt.wantUnavailable || got.Disabled != tt.wantDisabled || got.SingleUser != (tt.wantStore && tt.singleUser) {
				t.Errorf("newObjectVolumes() = {store %t, unavailable %q, disabled %t, single-user %t}, want {store %t, unavailable %q, disabled %t, single-user %t}",
					got.Store != nil, reason, got.Disabled, got.SingleUser, tt.wantStore, tt.wantUnavailable, tt.wantDisabled, tt.wantStore && tt.singleUser)
			}
			if got.Limits.MaxFiles != 7 || got.Limits.MaxBytes != 512 {
				t.Errorf("newObjectVolumes().Limits = %+v, want 7 files and 512 bytes", got.Limits)
			}
		})
	}
}
