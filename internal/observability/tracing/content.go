// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"go.opentelemetry.io/otel/trace"
)

const (
	DefaultContentMaxBytes = 32768
	truncatedSuffix        = "…[truncated]"
)

var (
	captureContent  atomic.Bool
	contentMaxBytes atomic.Int64
)

func init() { contentMaxBytes.Store(DefaultContentMaxBytes) }

func SetContentCapture(enabled bool, maxBytes int) {
	if maxBytes <= 0 {
		maxBytes = DefaultContentMaxBytes
	}
	contentMaxBytes.Store(int64(maxBytes))
	captureContent.Store(enabled)
}

func CaptureContent() bool { return captureContent.Load() }

func ContentMaxBytes() int { return int(contentMaxBytes.Load()) }

func RecordsContent(span trace.Span) bool { return CaptureContent() && span.IsRecording() }

func Truncate(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	limit := int(contentMaxBytes.Load())
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + truncatedSuffix
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
