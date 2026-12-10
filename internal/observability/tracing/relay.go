// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"sync/atomic"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type relaySink struct {
	export func([]sdktrace.ReadOnlySpan)
}

var currentRelaySink atomic.Pointer[relaySink]

func ExportRelayed(spans []sdktrace.ReadOnlySpan) {
	if len(spans) == 0 {
		return
	}
	if sink := currentRelaySink.Load(); sink != nil {
		sink.export(spans)
	}
}

func InstallRelaySink(sink func([]sdktrace.ReadOnlySpan)) (restore func()) {
	var next *relaySink
	if sink != nil {
		next = &relaySink{export: sink}
	}
	prev := currentRelaySink.Swap(next)
	return func() { currentRelaySink.Store(prev) }
}
