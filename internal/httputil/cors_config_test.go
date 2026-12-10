// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httputil

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestDefaultDesktopCORS_FillsOnlyAMissingList(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		in   map[string]any
		want map[string]any
	}{
		"no list yet": {
			map[string]any{},
			map[string]any{"cors_allowed_origins": []any{"wails://wails", "http://wails.localhost", "https://wails.localhost"}},
		},
		"operator list kept": {
			map[string]any{"cors_allowed_origins": []any{"https://ui.example.com"}},
			map[string]any{"cors_allowed_origins": []any{"https://ui.example.com"}},
		},
		"operator empty list kept": {
			map[string]any{"cors_allowed_origins": []any{}},
			map[string]any{"cors_allowed_origins": []any{}},
		},
		"bare key or unset variable treated as missing": {
			map[string]any{"cors_allowed_origins": nil},
			map[string]any{"cors_allowed_origins": []any{"wails://wails", "http://wails.localhost", "https://wails.localhost"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			DefaultDesktopCORS(tc.in)
			if diff := cmp.Diff(tc.want, tc.in); diff != "" {
				t.Errorf("DefaultDesktopCORS mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCopyCORSConfig_TakesBothKeysFromTheFirstSourceThatSetsEither(t *testing.T) {
	t.Parallel()
	const regex = "^https://.*\\.example\\.com$"
	gateway := map[string]any{"cors_allowed_origins": []any{"https://gw.example.com"}}
	platform := map[string]any{"cors_allowed_origins": []any{"https://pf.example.com"}, "cors_allowed_origin_regex": regex}
	regexOnly := map[string]any{"cors_allowed_origin_regex": regex}
	for name, tc := range map[string]struct {
		dst     map[string]any
		sources []map[string]any
		want    map[string]any
	}{
		"first source wins whole, regex not mixed in": {
			map[string]any{}, []map[string]any{nil, gateway, platform},
			map[string]any{"cors_allowed_origins": []any{"https://gw.example.com"}},
		},
		"regex alone counts as set": {
			map[string]any{}, []map[string]any{regexOnly, gateway},
			map[string]any{"cors_allowed_origin_regex": regex},
		},
		"nil values skipped": {
			map[string]any{}, []map[string]any{{"cors_allowed_origins": nil}, platform},
			map[string]any{"cors_allowed_origins": []any{"https://pf.example.com"}, "cors_allowed_origin_regex": regex},
		},
		"destination's own setting kept": {
			map[string]any{"cors_allowed_origins": []any{}}, []map[string]any{gateway},
			map[string]any{"cors_allowed_origins": []any{}},
		},
		"no source sets it": {
			map[string]any{}, []map[string]any{nil, {}},
			map[string]any{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			CopyCORSConfig(tc.dst, tc.sources...)
			if diff := cmp.Diff(tc.want, tc.dst); diff != "" {
				t.Errorf("CopyCORSConfig mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
