// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httputil

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNonJSONOriginGuard(t *testing.T) {
	t.Parallel()
	const trusted = "https://app.example.com"
	for name, tc := range map[string]struct {
		method      string
		contentType string
		body        string
		headers     map[string]string
		want        int
	}{
		"browser form from the same origin":         {http.MethodPost, "multipart/form-data; boundary=x", "x", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://api.example.com"}, http.StatusNoContent},
		"browser form from a sibling site":          {http.MethodPost, "multipart/form-data; boundary=x", "x", map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://sibling.example.com"}, http.StatusForbidden},
		"browser form from another site":            {http.MethodPost, "text/plain", "{}", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.net"}, http.StatusForbidden},
		"browser form from an allowed app":          {http.MethodPost, "multipart/form-data; boundary=x", "x", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": trusted}, http.StatusNoContent},
		"cross-site request that hides its origin":  {http.MethodPost, "text/plain", "{}", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		"typed request without a content type":      {http.MethodPost, "", "{}", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.net"}, http.StatusForbidden},
		"old browser naming a foreign origin":       {http.MethodPut, "text/plain", "{}", map[string]string{"Origin": "https://evil.example.net"}, http.StatusForbidden},
		"old browser naming the request's host":     {http.MethodPost, "text/plain", "{}", map[string]string{"Origin": "https://api.example.com"}, http.StatusNoContent},
		"old browser, request's host over http":     {http.MethodPost, "text/plain", "{}", map[string]string{"Origin": "http://api.example.com"}, http.StatusForbidden},
		"old browser behind a TLS proxy":            {http.MethodPost, "text/plain", "{}", map[string]string{"Origin": "https://api.example.com", "X-Forwarded-Proto": "https"}, http.StatusNoContent},
		"old browser, proxy says it came over http": {http.MethodPost, "text/plain", "{}", map[string]string{"Origin": "https://api.example.com", "X-Forwarded-Proto": "http"}, http.StatusForbidden},
		"old browser naming an allowed app":         {http.MethodPost, "text/plain", "{}", map[string]string{"Origin": trusted}, http.StatusNoContent},
		"command line client":                       {http.MethodPost, "multipart/form-data; boundary=x", "x", nil, http.StatusNoContent},
		"json body from another site":               {http.MethodPost, "application/json", "{}", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.net"}, http.StatusNoContent},
		"read from another site":                    {http.MethodGet, "", "", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.net"}, http.StatusNoContent},
		"delete without a body from another site":   {http.MethodDelete, "", "", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.net"}, http.StatusNoContent},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			guarded := NonJSONOriginGuard(OriginMatcher([]string{trusted}, nil))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(tc.method, "https://api.example.com/upload", strings.NewReader(tc.body))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			guarded.ServeHTTP(w, req)

			if w.Code != tc.want {
				t.Errorf("%s with Content-Type %q and %v = %d, want %d", tc.method, tc.contentType, tc.headers, w.Code, tc.want)
			}
		})
	}
}
