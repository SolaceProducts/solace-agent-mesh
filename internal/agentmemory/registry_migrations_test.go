// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

type noopDistiller struct{}

func (noopDistiller) DistillSession(context.Context, agentmemory.Watermark) error { return nil }

func TestTheDistillerRegistryHandedOutIsACopy(t *testing.T) {
	t.Parallel()
	svc := newService(agentmemory.NewInMemoryStore())
	d := &noopDistiller{}
	svc.RegisterDistiller("support", d)

	handedOut := svc.RegisteredDistillers()
	delete(handedOut, "support")

	if again := svc.RegisteredDistillers(); len(again) != 1 || again["support"] != agentmemory.Distiller(d) {
		t.Errorf("registry after the caller edited what it was handed = %v, want the agent still registered", again)
	}
}

func TestTheSqliteAndPostgresMigrationsAreTheSameFiles(t *testing.T) {
	t.Parallel()
	sqliteFiles, err := filepath.Glob(filepath.Join("migrations", "sqlite", "*.sql"))
	if err != nil || len(sqliteFiles) == 0 {
		t.Fatalf("sqlite migrations = %v, %v; want at least one", sqliteFiles, err)
	}
	postgresFiles, err := filepath.Glob(filepath.Join("migrations", "postgres", "*.sql"))
	if err != nil {
		t.Fatalf("postgres migrations: %v", err)
	}
	if len(postgresFiles) != len(sqliteFiles) {
		t.Fatalf("postgres has %d migrations and sqlite %d; the two stores are kept in step", len(postgresFiles), len(sqliteFiles))
	}
	for _, sqliteFile := range sqliteFiles {
		name := filepath.Base(sqliteFile)
		want, err := os.ReadFile(sqliteFile)
		if err != nil {
			t.Fatalf("read %s: %v", sqliteFile, err)
		}
		got, err := os.ReadFile(filepath.Join("migrations", "postgres", name))
		if err != nil {
			t.Fatalf("the postgres side has no %s: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs between the postgres and sqlite migrations; the schema is dialect-neutral and edited in both", name)
		}
	}
}
