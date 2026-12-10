// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eventmesh

import "testing"

func TestDataPlaneSolaceConfigTakesAnOutsideProducersCreationTraceContext(t *testing.T) {
	t.Parallel()
	cfg := dataPlaneSolaceConfig(&Config{BrokerConfig: DataPlaneBrokerConfig{BrokerURL: "tcp://broker.test:55555", VPN: "vpn-a"}})
	if !cfg.CreationTraceContextFallback {
		t.Error("CreationTraceContextFallback = false, want the data plane to read an outside producer's creation trace context")
	}
	if cfg.PreferTransportTraceContext != nil {
		t.Error("PreferTransportTraceContext is set on the data plane, want the edge to follow inbound_trace_context only")
	}
	if cfg.BrokerURL != "tcp://broker.test:55555" || cfg.VPN != "vpn-a" {
		t.Errorf("connection settings not carried over: %+v", cfg)
	}
}
