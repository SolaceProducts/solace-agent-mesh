// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

type durableBroker struct {
	broker.Broker
}

func TestInstrumentedBroker_ReportsTheInMemoryBrokerItWraps(t *testing.T) {
	t.Parallel()
	dev := broker.NewDevBroker()
	want, _ := dev.InMemorySince()

	got, inMemory := broker.InMemorySince(NewInstrumentedBroker(dev))
	if !inMemory || !got.Equal(want) {
		t.Errorf("wrapped dev broker: got (%v, %v), want (%v, true)", got, inMemory, want)
	}

	if _, inMemory := broker.InMemorySince(NewInstrumentedBroker(durableBroker{Broker: dev})); inMemory {
		t.Error("a broker that does not say it is in memory must not be reported as one")
	}
}
