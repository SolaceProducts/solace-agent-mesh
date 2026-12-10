// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatclient

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func client(id string, redirects []any) map[string]any {
	return map[string]any{"client_id": id, "redirect_uris": redirects}
}

func TestParse_RegistersAnAppAndTakesItsOriginsFromItsRedirects(t *testing.T) {
	t.Parallel()
	reg, err := Parse([]any{client("chat-app", []any{"https://chat.example.com/callback", "https://chat.example.com/other"})})
	require.NoError(t, err)

	c, ok := reg.Lookup("chat-app")
	require.True(t, ok)
	assert.Equal(t, []string{"https://chat.example.com"}, c.Origins())
	assert.Equal(t, []string{"https://chat.example.com"}, reg.Origins())
}

func TestParse_RefusesAllowedOrigins(t *testing.T) {
	t.Parallel()
	entry := client("a", []any{"https://a.example/cb"})
	entry["allowed_origins"] = []any{"https://b.example"}
	_, err := Parse([]any{entry})
	assert.ErrorContains(t, err, `unknown key "allowed_origins"`)
}

func TestParse_NilIsEmpty(t *testing.T) {
	t.Parallel()
	reg, err := Parse(nil)
	require.NoError(t, err)
	assert.Equal(t, 0, reg.Len())
	_, ok := reg.Lookup("anything")
	assert.False(t, ok)
}

func TestParse_RefusesWhatCouldLeakACode(t *testing.T) {
	t.Parallel()
	cases := map[string]map[string]any{
		"no client id":        client("", []any{"https://a.example/cb"}),
		"bad client id chars": client("a b", []any{"https://a.example/cb"}),
		"no redirect":         client("a", []any{}),
		"relative redirect":   client("a", []any{"/cb"}),
		"http redirect":       client("a", []any{"http://a.example/cb"}),
		"wildcard redirect":   client("a", []any{"https://*.a.example/cb"}),
		"fragment redirect":   client("a", []any{"https://a.example/cb#x"}),
		"userinfo redirect":   client("a", []any{"https://u:p@a.example/cb"}),
		"non-string redirect": client("a", []any{1}),
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse([]any{entry})
			assert.Error(t, err)
		})
	}
}

func TestParse_AcceptsLoopbackHTTPForLocalDevelopment(t *testing.T) {
	t.Parallel()
	_, err := Parse([]any{client("dev", []any{"http://localhost:5173/cb", "http://127.0.0.1:5173/cb"})})
	assert.NoError(t, err)
}

func TestParse_RefusesDuplicateClientIDs(t *testing.T) {
	t.Parallel()
	_, err := Parse([]any{client("a", []any{"https://a.example/cb"}), client("a", []any{"https://b.example/cb"})})
	assert.ErrorContains(t, err, "registered twice")
}

func TestAllowsRedirect_IsExact(t *testing.T) {
	t.Parallel()
	reg, err := Parse([]any{client("a", []any{"https://a.example/cb"})})
	require.NoError(t, err)
	c, _ := reg.Lookup("a")

	assert.True(t, c.AllowsRedirect("https://a.example/cb"))
	for _, near := range []string{
		"https://a.example/cb/",
		"https://a.example/cb?x=1",
		"https://a.example/CB",
		"https://a.example.evil.example/cb",
		"https://a.example",
		"http://a.example/cb",
		"",
	} {
		assert.False(t, c.AllowsRedirect(near), near)
	}
}
