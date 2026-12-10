// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

var sessionDBTemplate struct {
	once sync.Once
	tmpl *dbtest.Template
	err  error
}

func sessionTemplate() (*dbtest.Template, error) {
	sessionDBTemplate.once.Do(func() {
		sessionDBTemplate.tmpl, sessionDBTemplate.err = dbtest.NewTemplateFromURL(
			os.Getenv("SAM_TEST_SESSION_DB_URL"),
			fmt.Sprintf("agent_sessions_%d", os.Getpid()),
			func(u string) error {
				db, err := dbutil.Open(u, slog.Default())
				if err != nil {
					return err
				}
				defer func() { _ = db.Close() }()
				return session.NewSQLStore(db).Migrate(context.Background())
			},
		)
	})
	return sessionDBTemplate.tmpl, sessionDBTemplate.err
}

func TestMain(m *testing.M) {
	code := m.Run()
	if sessionDBTemplate.tmpl != nil {
		sessionDBTemplate.tmpl.Close()
	}
	os.Exit(code)
}
