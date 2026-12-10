// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eventmesh

import (
	"context"
	"errors"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

type withheldExtension interface {
	run(ctx context.Context)
	stop()
	deprovision(ctx context.Context) error
}

var withheldExtensions []func(a *EventMeshAdapter) withheldExtension

var withheldQueueRemovers []func(ctx context.Context, brk broker.Broker, namespace, gatewayID string) error

func (a *EventMeshAdapter) initWithheld() {
	a.withheld = nil
	for _, build := range withheldExtensions {
		if ext := build(a); ext != nil {
			a.withheld = append(a.withheld, ext)
		}
	}
}

func (a *EventMeshAdapter) startWithheld(ctx context.Context) {
	for _, ext := range a.withheld {
		a.wg.Go(func() { ext.run(ctx) })
	}
}

func (a *EventMeshAdapter) stopWithheld() {
	for _, ext := range a.withheld {
		ext.stop()
	}
}

func (a *EventMeshAdapter) deprovisionWithheld(ctx context.Context) error {
	var errs []error
	for _, ext := range a.withheld {
		errs = append(errs, ext.deprovision(ctx))
	}
	return errors.Join(errs...)
}

func joinWithheldQueueRemoval(ctx context.Context, brk broker.Broker, namespace, gatewayID string, err error) error {
	errs := []error{err}
	for _, remove := range withheldQueueRemovers {
		if removeErr := remove(ctx, brk, namespace, gatewayID); removeErr != nil {
			errs = append(errs, removeErr)
		}
	}
	if len(errs) == 1 {
		return err
	}
	return errors.Join(errs...)
}
