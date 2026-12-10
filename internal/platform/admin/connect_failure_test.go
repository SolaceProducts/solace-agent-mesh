// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func connectFailure(t *testing.T) error {
	t.Helper()
	conn, err := pgconn.Connect(t.Context(), "postgres://nobody@127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	if err == nil {
		_ = conn.Close(t.Context())
		t.Fatal("connected to a port nothing should listen on")
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); !ok {
		t.Fatalf("connect error = %T, want *pgconn.ConnectError", err)
	}
	return err
}
