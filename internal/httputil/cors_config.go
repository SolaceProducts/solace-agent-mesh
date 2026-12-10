// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httputil

import "slices"

const (
	CORSOriginsKey     = "cors_allowed_origins"
	CORSOriginRegexKey = "cors_allowed_origin_regex"
)

var DesktopOrigins = []string{"wails://wails", "http://wails.localhost", "https://wails.localhost"}

func DesktopOriginsConfig() []any {
	origins := make([]any, len(DesktopOrigins))
	for i, o := range DesktopOrigins {
		origins[i] = o
	}
	return origins
}

func DefaultDesktopCORS(appConfig map[string]any) {
	if appConfig[CORSOriginsKey] != nil {
		return
	}
	appConfig[CORSOriginsKey] = DesktopOriginsConfig()
}

func CopyCORSConfig(dst map[string]any, sources ...map[string]any) {
	if setsCORS(dst) {
		return
	}
	for _, src := range sources {
		if !setsCORS(src) {
			continue
		}
		for _, key := range []string{CORSOriginsKey, CORSOriginRegexKey} {
			if v := src[key]; v != nil {
				dst[key] = v
			}
		}
		return
	}
}

func setsCORS(m map[string]any) bool {
	return m[CORSOriginsKey] != nil || m[CORSOriginRegexKey] != nil
}

func IsDesktopOrigin(origin string) bool {
	return slices.Contains(DesktopOrigins, origin)
}
