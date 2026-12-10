// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestNewGatewayProxy_SinglePodTurnsTheAssetRetryOff(t *testing.T) {
	t.Parallel()
	files := fstest.MapFS{"index.html": {Data: []byte("<!DOCTYPE html>spa")}}

	for _, tc := range []struct {
		name      string
		singlePod bool
		want      int
	}{
		{"several pods", false, http.StatusTemporaryRedirect},
		{"single pod", true, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proxy := NewGatewayProxy(ProxyOpts{ListenAddr: ":0", StaticFS: files, SinglePod: tc.singlePod}, slog.Default())
			proxy.RegisterPrefixHandler("/", http.NotFoundHandler())

			w := httptest.NewRecorder()
			proxy.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/assets/main-OLD12345.js", nil))
			if w.Code != tc.want {
				t.Fatalf("missing hashed asset: got %d, want %d", w.Code, tc.want)
			}
		})
	}
}
