// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatclient

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParse_RefusesAnythingButSnakeCaseKeys(t *testing.T) {
	t.Parallel()
	for name, entry := range map[string]map[string]any{
		"camel case client id":     {"clientId": "a", "redirect_uris": []any{"https://a.example/cb"}},
		"camel case redirect uris": {"client_id": "a", "redirectUris": []any{"https://a.example/cb"}},
		"a typo":                   {"client_id": "a", "redirect_uris": []any{"https://a.example/cb"}, "redirect_uri": []any{"https://a.example/cb"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse([]any{entry}); err == nil {
				t.Errorf("Parse(%v) accepted a key it does not read, so the setting would be dropped silently", entry)
			}
		})
	}
}

func TestParse_OriginsMatchWhatABrowserSends(t *testing.T) {
	t.Parallel()
	reg, err := Parse([]any{map[string]any{"client_id": "a", "redirect_uris": []any{
		"https://Chat.Example.com:443/cb", "https://chat.example.com:8443/cb", "http://localhost:80/cb", "https://[::1]:8443/cb",
	}}})
	if err != nil {
		t.Fatalf("Parse() = %v", err)
	}
	want := []string{"https://chat.example.com", "https://chat.example.com:8443", "http://localhost", "https://[::1]:8443"}
	if diff := cmp.Diff(want, reg.Origins()); diff != "" {
		t.Errorf("Origins() mismatch (-want +got):\n%s", diff)
	}
}
