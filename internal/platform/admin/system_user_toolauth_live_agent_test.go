// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

func TestSystemUserToolAuth_ALiveAgentIdentityIsRefused(t *testing.T) {
	db := store.TestDB(t)
	usersRepo := store.NewUsersRepo(db)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	rbacSvc := NewRBACService(store.NewRBACRepo(db), nil, nil, newCounterMetrics(), logger)
	rbacSvc.SetUsersRepo(usersRepo)
	svc := newSystemUserToolAuthService(nil, rbacSvc, db, logger)

	sub := rbac.LiveAgentPrincipal("alice")
	liveAgent := &store.User{
		Issuer: rbac.SystemUserIssuer, Sub: sub, ProvisionedVia: rbac.ProvisionedViaSystem,
		CreatedBy: "test", UpdatedBy: "test",
	}
	if err := usersRepo.UpsertUser(context.Background(), liveAgent, nil); err != nil {
		t.Fatalf("seed the Live Agent's identity: %v", err)
	}

	ctx := context.Background()
	_, listErr := svc.AgentCredentials(ctx, liveAgent.ID, "support_agent")
	_, beginErr := svc.Begin(ctx, liveAgent.ID, "support_agent", "drive", "tester")
	disconnectErr := svc.Disconnect(ctx, liveAgent.ID, "support_agent", "drive", "tester")

	for name, err := range map[string]error{"agent credentials": listErr, "begin": beginErr, "disconnect": disconnectErr} {
		conflict, ok := errors.AsType[sayableConflict](err)
		if !ok {
			t.Errorf("%s on a Live Agent's identity returned %v, want a conflict", name, err)
			continue
		}
		if !strings.Contains(conflict.Message, sub) || !strings.Contains(conflict.Message, "Live Agent") {
			t.Errorf("%s message %q does not name %s as a Live Agent's identity", name, conflict.Message, sub)
		}
	}
}
