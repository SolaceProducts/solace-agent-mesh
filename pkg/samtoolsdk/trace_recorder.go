// Copyright Solace Corporation
//
// Use of this software is governed by the Apache License, Version 2.0
// (Apache-2.0) included in the LICENSE-APACHE file.

package samtoolsdk

import (
	"context"
	"encoding/json"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/spanrelay"
)

func init() {
	startTraceRecording = recordTraceSpans
}

func recordTraceSpans(ctx context.Context, settings json.RawMessage) (context.Context, func() (json.RawMessage, int)) {
	var cfg spanrelay.Config
	if err := json.Unmarshal(settings, &cfg); err != nil {
		return ctx, func() (json.RawMessage, int) { return nil, 0 }
	}
	ctx, recorder := spanrelay.StartRecording(ctx, &cfg)
	return ctx, func() (json.RawMessage, int) {
		spans, dropped := recorder.Finish(context.Background())
		if len(spans) == 0 {
			return nil, dropped
		}
		encoded, err := json.Marshal(spans)
		if err != nil {
			return nil, dropped
		}
		return encoded, dropped
	}
}
