// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/samapp"
)

type countingDistiller struct{ calls atomic.Int64 }

func (d *countingDistiller) DistillSession(context.Context, agentmemory.Watermark) error {
	d.calls.Add(1)
	return nil
}

func TestAgentMemoryJobsAreNotRegisteredWithoutAMemoryService(t *testing.T) {
	t.Parallel()
	rt := runtime.NewRuntime(broker.NewDevBroker(), nil)
	if RegisterAgentMemoryJobs(rt) {
		t.Error("jobs were registered for a runtime with no agent memory")
	}
	if err := RegisterAgentMemoryLeader(rt, "test-ns", slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("RegisterAgentMemoryLeader: %v", err)
	}
	if components := rt.Components(); len(components) != 0 {
		t.Errorf("components registered for a runtime with no agent memory = %d, want none: no jobs and no elector", len(components))
	}
}

func TestTheAgentMemoryJobsRunWhenTheLeaderIsRegisteredLast(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	store := agentmemory.NewInMemoryStore()
	memory := agentmemory.NewService(store, logger)
	distiller := &countingDistiller{}
	memory.RegisterDistiller("support", distiller)
	idle := time.Now().Add(-2 * time.Hour)
	if err := store.TouchSession(t.Context(), agentmemory.Watermark{
		SessionID: "s1", AgentName: "support", UserID: "alice", SessionUserID: "alice", DistilledThrough: idle, LastSeenAt: idle,
	}); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
	expired, _, err := store.Add(t.Context(), agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}, agentmemory.NewEntry{
		Kind: agentmemory.KindFact, Content: "Works in Lisbon", Origin: agentmemory.OriginUserTurn,
		CreatorType: agentmemory.CreatorAgent, AuthorID: "alice", ExpiresAt: time.Now().Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}

	rt := runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithLogger(logger), runtime.WithAgentMemory(memory))
	if err := RegisterAgentMemoryLeader(rt, "memory-jobs-ns", logger); err != nil {
		t.Fatalf("RegisterAgentMemoryLeader: %v", err)
	}
	components := rt.Components()
	if len(components) < 2 || components[len(components)-1].Name != "leader" || components[len(components)-2].Name != AgentMemoryJobsComponent {
		t.Fatalf("components = %v, want the memory jobs immediately before the leader, which is last", components)
	}
	if err := rt.Init(t.Context()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = rt.Stop(context.Background()) })

	within(t, "the leader to distil the idle session", func() bool { return distiller.calls.Load() > 0 })
	within(t, "the leader to sweep the expired note", func() bool {
		_, getErr := store.Get(t.Context(), expired.Scope, expired.ID)
		return errors.Is(getErr, agentmemory.ErrNotFound)
	})
}

func TestTheAWERuntimeOpensAgentMemoryOnlyWithTheFlagOn(t *testing.T) {
	apps := []samapp.AppEntry{{Name: "agent1", AppConfig: map[string]any{"session_service": map[string]any{"type": "memory"}}}}
	cases := []struct {
		name    string
		flag    string
		wantSvc bool
	}{
		{"flag off", "false", false},
		{"flag on", "true", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SAM_FEATURE_AGENT_MEMORY", tc.flag)
			opts, _, err := BuildAWERuntimeOptions(t.Context(), nil, apps, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatalf("BuildAWERuntimeOptions: %v", err)
			}
			rt := runtime.NewRuntime(broker.NewDevBroker(), nil, opts...)
			if got := rt.Services().AgentMemory() != nil; got != tc.wantSvc {
				t.Errorf("agent memory service present = %v, want %v with SAM_FEATURE_AGENT_MEMORY=%s", got, tc.wantSvc, tc.flag)
			}
		})
	}
}

func startedElector(t *testing.T, rt *runtime.Runtime) *leader.Elector {
	t.Helper()
	if err := rt.Init(t.Context()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = rt.Stop(context.Background()) })
	components := rt.Components()
	elector, ok := components[len(components)-1].Component.(*leader.Elector)
	if !ok {
		t.Fatalf("last component = %T, want the elector", components[len(components)-1].Component)
	}
	return elector
}

func TestTheAWEMemoryLeaderElectsOnItsOwnQueueBesideTheGatewayLeader(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	brk := broker.NewDevBroker()
	awe := runtime.NewRuntime(brk, nil, runtime.WithLogger(logger), runtime.WithAgentMemory(agentmemory.NewService(agentmemory.NewInMemoryStore(), logger)))
	if err := RegisterAgentMemoryLeader(awe, "roles-ns", logger); err != nil {
		t.Fatalf("RegisterAgentMemoryLeader: %v", err)
	}
	gateway := runtime.NewRuntime(brk, nil, runtime.WithLogger(logger))
	if err := RegisterLeader(gateway, NewLeader(gateway.Services(), "roles-ns", leader.RoleGateway, logger)); err != nil {
		t.Fatalf("RegisterLeader: %v", err)
	}
	aweElector, gatewayElector := startedElector(t, awe), startedElector(t, gateway)

	within(t, "both roles to hold their own leadership", func() bool {
		_, aweLeads := aweElector.Leading()
		_, gatewayLeads := gatewayElector.Leading()
		return aweLeads && gatewayLeads
	})
}

func parseGoFile(t *testing.T, path string) *ast.File {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return file
}

func isSelector(n ast.Expr, receiver, name string) bool {
	sel, ok := n.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == receiver
}

func returnsErr(body *ast.BlockStmt) bool {
	if len(body.List) != 1 {
		return false
	}
	ret, ok := body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	id, ok := ret.Results[0].(*ast.Ident)
	return ok && id.Name == "err"
}

func TestTheAWEBinaryRegistersTheMemoryLeaderAndReturnsItsError(t *testing.T) {
	file := parseGoFile(t, "../../cmd/awe/main.go")
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		ifStmt, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		init, ok := ifStmt.Init.(*ast.AssignStmt)
		if !ok || len(init.Rhs) != 1 {
			return true
		}
		call, ok := init.Rhs[0].(*ast.CallExpr)
		if !ok || calledMethodName(call) != "RegisterAgentMemoryLeader" {
			return true
		}
		cond, isCompare := ifStmt.Cond.(*ast.BinaryExpr)
		if isCompare && cond.Op == token.NEQ && returnsErr(ifStmt.Body) && len(call.Args) == 3 {
			found = true
		}
		return true
	})
	if !found {
		t.Error("cmd/awe/main.go does not call RegisterAgentMemoryLeader in an `if err := ...; err != nil { return err }`, so the process would never run the memory jobs or would swallow a failure to elect")
	}
}

func calledMethodName(n ast.Node) string {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return ""
	}
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		return fn.Sel.Name
	case *ast.Ident:
		return fn.Name
	}
	return ""
}

func statementCalls(stmt ast.Stmt, name string) bool {
	switch s := stmt.(type) {
	case *ast.ExprStmt:
		return calledMethodName(s.X) == name
	case *ast.IfStmt:
		if init, ok := s.Init.(*ast.AssignStmt); ok && len(init.Rhs) == 1 {
			return calledMethodName(init.Rhs[0]) == name
		}
	}
	return false
}

func TestTheEmbeddedRuntimeRegistersTheMemoryJobsBeforeTheLeaderTakesItsJobs(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "../embedded/embedded.go", nil, 0)
	if err != nil {
		t.Fatalf("parse embedded.go: %v", err)
	}
	var start *ast.FuncDecl
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "Start" && fn.Recv != nil {
			start = fn
		}
	}
	if start == nil {
		t.Fatal("embedded.go has no Instance.Start")
	}
	jobsAt, leaderAt := -1, -1
	for i, stmt := range start.Body.List {
		if ifStmt, ok := stmt.(*ast.IfStmt); ok && calledMethodName(ifStmt.Cond) == "runtimeNeedsAWEExecutor" {
			for _, inner := range ifStmt.Body.List {
				if statementCalls(inner, "RegisterAgentMemoryJobs") && jobsGetTheRuntime(inner) {
					jobsAt = i
				}
			}
		}
		if statementCalls(stmt, "RegisterLeader") {
			leaderAt = i
		}
	}
	switch {
	case jobsAt < 0:
		t.Error("Start does not register the memory jobs directly in the block that creates the AWE executor, so the embedded runtime would never distil")
	case leaderAt < 0:
		t.Error("Start does not register the leader at its top level")
	case jobsAt > leaderAt:
		t.Error("Start registers the memory jobs after the leader, which has by then taken the jobs of the components registered so far")
	}
}

func jobsGetTheRuntime(stmt ast.Stmt) bool {
	exprStmt, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := exprStmt.X.(*ast.CallExpr)
	return ok && len(call.Args) == 1 && isSelector(call.Args[0], "inst", "rt")
}
