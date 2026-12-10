// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httputil //nolint:revive // internal package, no conflict risk

import "testing"

func TestChatPlatformName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		surface string
		want    string
		wantOK  bool
	}{
		{SurfaceSlack, "Slack", true},
		{SurfaceTeams, "Microsoft Teams", true},
		{SurfaceGoogleChat, "Google Chat", true},
		{SurfaceWebUI, "", false},
		{SurfaceAPI, "", false},
		{SurfaceWhatsApp, "WhatsApp", true},
		{SurfaceEmail, "", false},
		{"Slack", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := ChatPlatformName(tc.surface)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("ChatPlatformName(%q) = (%q, %v), want (%q, %v)", tc.surface, got, ok, tc.want, tc.wantOK)
		}
	}
}
