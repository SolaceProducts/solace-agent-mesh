// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package logging

import (
	"errors"
	"log/slog"
	"sync/atomic"
)

var showCustomerOutput atomic.Bool

func ShowCustomerOutput(on bool) { showCustomerOutput.Store(on) }

type CustomerOutputError struct {
	err error
}

func CustomerOutput(err error) error {
	if err == nil {
		return nil
	}
	return &CustomerOutputError{err: err}
}

func (e *CustomerOutputError) Error() string { return e.err.Error() }

func (e *CustomerOutputError) Unwrap() error { return e.err }

func MaskCustomerOutputAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() != slog.KindAny || showCustomerOutput.Load() {
		return a
	}
	err, ok := a.Value.Any().(error)
	if !ok {
		return a
	}
	if _, marked := errors.AsType[*CustomerOutputError](err); !marked {
		return a
	}
	return slog.Group(a.Key, slog.Bool("customerOutput", true), slog.Int("errorLen", len(err.Error())))
}
