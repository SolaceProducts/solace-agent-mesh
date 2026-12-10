// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"bytes"
	"context"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

const (
	uploadWebUIOrigin   = "https://sam.example.com"
	uploadChatAppOrigin = "https://chat.example.com"
	uploadGuardRefusal  = "cross-site request refused"
)

func newUploadOriginAdapter(t *testing.T) http.Handler {
	t.Helper()
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("DevBroker.Connect() = %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })

	adapter := NewHTTPSSEAdapter()
	core := entrypoint.NewGatewayCore(adapter, map[string]any{
		"namespace":             "test-ns",
		"session_secret_key":    "test-secret",
		"gateway_id":            "upload-origin-gw",
		"fastapi_host":          "127.0.0.1",
		"fastapi_port":          0,
		"default_user_identity": "sam_dev_user",
		"cors_allowed_origins":  []any{uploadWebUIOrigin},
		"session_service":       map[string]any{"type": "sql", "database_url": testDBURL(t, "uploadorigin")},
	})
	flags := features.NewRegistry()
	if err := features.LoadFlags(flags); err != nil {
		t.Fatalf("features.LoadFlags() = %v", err)
	}
	arts := &artifact.ScopedService{Inner: memory.New(), Scope: "namespace", Namespace: "test-ns"}
	core.SetServices(runtime.NewRuntime(brk, nil, runtime.WithLogger(slog.Default()), runtime.WithFeatureRegistry(flags), runtime.WithArtifacts(arts)).Services())
	if err := core.Init(t.Context(), nil); err != nil {
		t.Fatalf("GatewayCore.Init() = %v", err)
	}
	adapter.chatOriginAllowed = httputil.OriginMatcher([]string{uploadChatAppOrigin}, nil)
	t.Cleanup(func() { _ = core.Store().Close() })
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	return adapter.Handler()
}

func chatUpload(t *testing.T, origin, fetchSite, authorization string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", "note.txt")
	if err != nil {
		t.Fatalf("CreateFormFile(file, note.txt) = %v", err)
	}
	_, _ = part.Write([]byte("hello"))
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/chat/artifacts", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Origin", origin)
	req.Header.Set("Sec-Fetch-Site", fetchSite)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	return req
}

func TestChatV2Upload_OriginGuardThroughTheGatewayChain(t *testing.T) {
	h := newUploadOriginAdapter(t)
	for name, tc := range map[string]struct {
		origin, fetchSite, authorization string
		wantRefused                      bool
	}{
		"page on a sibling subdomain":          {"https://evil.example.com", "same-site", "", true},
		"cross-site page":                      {"https://attacker.example.net", "cross-site", "", true},
		"cross-site page with a bearer header": {"https://attacker.example.net", "cross-site", "Bearer x", true},
		"chat app origin with a bearer token":  {uploadChatAppOrigin, "cross-site", "Bearer x", false},
		"chat app origin riding on the cookie": {uploadChatAppOrigin, "same-site", "", true},
		"configured web UI":                    {uploadWebUIOrigin, "same-site", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, chatUpload(t, tc.origin, tc.fetchSite, tc.authorization))

			refused := w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), uploadGuardRefusal)
			if refused != tc.wantRefused {
				t.Errorf("POST /api/v2/chat/artifacts from %s (Sec-Fetch-Site %s, Authorization %q) refused by the origin guard = %v, want %v; status %d, body %s",
					tc.origin, tc.fetchSite, tc.authorization, refused, tc.wantRefused, w.Code, w.Body.String())
			}
		})
	}
}
