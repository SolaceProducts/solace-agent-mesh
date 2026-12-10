// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httputil

import (
	"net/http"
	"strings"
)

const (
	secFetchSiteHeader = "Sec-Fetch-Site"
	secFetchSameOrigin = "same-origin"
	secFetchNone       = "none"
)

const MsgCrossSiteRefused = "cross-site request refused"

func NonJSONOriginGuard(originAllowed func(origin string) bool) func(http.Handler) http.Handler {
	return NonJSONOriginGuardWith(originAllowed, func(w http.ResponseWriter, _ *http.Request) {
		errorJSON(w, http.StatusForbidden, MsgCrossSiteRefused)
	})
}

func NonJSONOriginGuardWith(originAllowed func(origin string) bool, refuse http.HandlerFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if requiresOriginCheck(r) && !originTrusted(r, originAllowed) {
				refuse(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func requiresOriginCheck(r *http.Request) bool {
	return IsStateChangingMethod(r.Method) && requestHasBody(r) && !isJSONContentType(r.Header.Get("Content-Type"))
}

func originTrusted(r *http.Request, originAllowed func(origin string) bool) bool {
	origin := r.Header.Get("Origin")
	switch site := r.Header.Get(secFetchSiteHeader); {
	case site == secFetchSameOrigin || site == secFetchNone:
		return true
	case site != "":
		return origin != "" && originAllowed(origin)
	}
	if origin == "" {
		return true
	}
	return originIsRequestOrigin(origin, r) || originAllowed(origin)
}

func originIsRequestOrigin(origin string, r *http.Request) bool {
	scheme, originHost, found := strings.Cut(origin, "://")
	return found && strings.EqualFold(scheme, requestScheme(r)) && strings.EqualFold(originHost, r.Host)
}

func requestScheme(r *http.Request) string {
	if proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ","); proto != "" {
		return strings.TrimSpace(proto)
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}
