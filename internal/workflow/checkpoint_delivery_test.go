// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

func storedRunOf(t *testing.T, owner a2a.UserProperties, identity *auth.Identity) *wfstore.WorkflowRun {
	t.Helper()
	raw, err := json.Marshal(persistedExecContext{TaskID: "t-1", UserProps: owner, Identity: identity})
	if err != nil {
		t.Fatalf("marshal exec context: %v", err)
	}
	return &wfstore.WorkflowRun{ExecutionID: otherExecution, TaskID: "t-1", ExecContext: string(raw)}
}

func TestStoredRunDelivery_EachRefusalCauseHasItsOwnWarnAndAuditEvent(t *testing.T) {
	t.Parallel()
	aliceIdentity := &auth.Identity{UserID: "alice@example.com", CredentialID: "cred-alice"}
	tests := []struct {
		name       string
		stored     *auth.Identity
		delivered  string
		identity   *auth.Identity
		wantLog    string
		wantReason string
		wantUser   string
	}{
		{name: "another user id", delivered: "bob", identity: &auth.Identity{UserID: "bob@example.com", CredentialID: "cred-bob"},
			wantLog: "names another user id", wantReason: auditReasonStoredRunOtherUserID, wantUser: "bob@example.com"},
		{name: "no identity on the delivery", stored: aliceIdentity, delivered: "alice",
			wantLog: "carries no authenticated identity", wantReason: auditReasonStoredRunNoIdentity, wantUser: "alice"},
		{name: "authenticated as another user", stored: aliceIdentity, delivered: "alice", identity: &auth.Identity{UserID: "bob@example.com", CredentialID: "cred-bob"},
			wantLog: "authenticated as another user", wantReason: auditReasonStoredRunOtherIdentity, wantUser: "bob@example.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			audit := &recordingAudit{}
			w := &WorkflowInstance{cfg: &WorkflowConfig{Name: "four-steps"}, svc: &stubServices{audit: audit}}
			var logs bytes.Buffer
			run := storedRunOf(t, a2a.UserProperties{UserID: "alice"}, tc.stored)

			refused := w.refusedForAnotherUser(t.Context(), run, a2a.UserProperties{UserID: tc.delivered}, tc.identity, true, quietLogger(&logs))

			if !refused {
				t.Fatal("delivery accepted, want it refused")
			}
			if got := logs.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, tc.wantLog) {
				t.Errorf("logs = %q, want a WARN saying %q", got, tc.wantLog)
			}
			want := []auth.AuthEvent{{UserID: tc.wantUser, TaskID: "t-1", Success: false, Reason: tc.wantReason}}
			if tc.identity != nil {
				want[0].CredentialID = tc.identity.CredentialID
			}
			if !reflect.DeepEqual(audit.auth, want) {
				t.Errorf("audit events = %+v, want %+v", audit.auth, want)
			}
		})
	}
}

func TestStoredRunDelivery_TheRunsOwnUserIsNotAudited(t *testing.T) {
	t.Parallel()
	audit := &recordingAudit{}
	w := &WorkflowInstance{cfg: &WorkflowConfig{Name: "four-steps"}, svc: &stubServices{audit: audit}}
	identity := &auth.Identity{UserID: "alice@example.com"}
	run := storedRunOf(t, a2a.UserProperties{UserID: "alice"}, identity)
	var logs bytes.Buffer
	if w.refusedForAnotherUser(t.Context(), run, a2a.UserProperties{UserID: "alice"}, identity, true, quietLogger(&logs)) {
		t.Fatal("the run's own user was refused")
	}
	if len(audit.auth) != 0 || logs.Len() != 0 {
		t.Errorf("owner delivery produced audit events %+v and logs %q, want none", audit.auth, logs.String())
	}
}

func TestStoredRunDelivery_EveryRestartCauseHasItsOwnMessage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		run     testCheckpoint
		wantLog string
	}{
		{name: "another workflow", run: testCheckpoint{WorkflowName: "some-other-workflow", StateSnapshot: "{}"},
			wantLog: "the stored run belongs to another workflow"},
		{name: "changed definition", run: testCheckpoint{WorkflowName: "four-steps", DefinitionHash: "written-under-an-older-definition", StateSnapshot: "{}"},
			wantLog: "the workflow definition changed since the run's state was stored"},
		{name: "undecodable state", run: testCheckpoint{WorkflowName: "four-steps", StateSnapshot: "{not json"},
			wantLog: "the stored run does not decode"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), checkpointFlag())
			const taskID = "019e0000-0000-7000-8000-00000c0e0e01"
			row := tc.run
			row.TaskID, row.ExecutionID, row.ExecContext = taskID, otherExecution, encodedExecContext(t, taskID)
			if row.DefinitionHash == "" {
				row.DefinitionHash = awe.w.definitionHash
			}
			insertCheckpoint(t, awe, row)
			stored, err := awe.w.runOfTask(t.Context(), taskID)
			if err != nil || stored == nil {
				t.Fatalf("read stored run: %v", err)
			}
			var acks ackCounter
			_, msg := checkpointRequest(taskID, &acks, true)
			var logs bytes.Buffer

			got := awe.w.restoreHeldRun(t.Context(), awe.w.checkpointStore(), stored, nil, msg, quietLogger(&logs))

			if got != requestStart {
				t.Errorf("outcome = %d, want the run started over", got)
			}
			if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), tc.wantLog) {
				t.Errorf("logs = %q, want a WARN saying %q", logs.String(), tc.wantLog)
			}
		})
	}
}

func TestDeliveredOverStored_TheDeliveryWinsAndTheStoredRowFillsWhatItLacks(t *testing.T) {
	t.Parallel()
	stored := a2a.UserProperties{
		UserID: "alice", ReplyTo: "stored/reply", A2AUserConfig: "stored-config", TraceID: "trace-1",
		GatewayCapabilities: map[string]bool{"stored": true},
		Origin:              a2a.Origin{Channel: "stored-channel", EntrypointName: "stored-entrypoint"},
	}
	delivered := a2a.UserProperties{
		UserID: "alice", ReplyTo: "delivered/reply", AuthToken: "token-of-the-redelivery",
		GatewayCapabilities: map[string]bool{"delivered": true},
		Origin:              a2a.Origin{Channel: "delivered-channel"},
	}
	want := a2a.UserProperties{
		UserID: "alice", ReplyTo: "delivered/reply", AuthToken: "token-of-the-redelivery", A2AUserConfig: "stored-config", TraceID: "trace-1",
		GatewayCapabilities: map[string]bool{"delivered": true},
		Origin:              a2a.Origin{Channel: "delivered-channel", EntrypointName: "stored-entrypoint"},
	}
	if got := deliveredOverStored(delivered, stored); !reflect.DeepEqual(got, want) {
		t.Errorf("merged = %+v, want %+v", got, want)
	}
}

func TestCheckpointResume_RestoredRunTakesUserConfigAndCapabilitiesFromTheRedelivery(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		redelivered    a2a.UserProperties
		wantUserConfig string
		wantCaps       map[string]bool
	}{
		{name: "the redelivery carries them",
			redelivered:    a2a.UserProperties{A2AUserConfig: "config-of-the-redelivery", GatewayCapabilities: map[string]bool{"redelivery": true}},
			wantUserConfig: "config-of-the-redelivery", wantCaps: map[string]bool{"redelivery": true}},
		{name: "the redelivery lacks them",
			wantUserConfig: "config-of-the-first-delivery", wantCaps: map[string]bool{"first": true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dbURL := sharedStoreURL(t)
			first := startCheckpointAWE(t, fourStepWorkflow(), dbURL, checkpointFlag())
			const taskID = "019e0000-0000-7000-8000-00000c0e0e02"
			deliverWithProps(t, first, taskID, a2a.UserProperties{
				A2AUserConfig: "config-of-the-first-delivery", GatewayCapabilities: map[string]bool{"first": true},
			}, false)
			first.answer(t, "agent1", "output-of-n1")
			first.kill()

			second := startCheckpointAWE(t, fourStepWorkflow(), dbURL, checkpointFlag())
			deliverWithProps(t, second, taskID, tc.redelivered, true)

			exec := executionFor(second.w, taskID)
			if exec == nil {
				t.Fatal("the run was not restored")
			}
			exec.Executor.mu.Lock()
			props := exec.Context.UserProps
			exec.Executor.mu.Unlock()
			if props.A2AUserConfig != tc.wantUserConfig || !maps.Equal(props.GatewayCapabilities, tc.wantCaps) {
				t.Errorf("restored user config %q and capabilities %v, want %q and %v",
					props.A2AUserConfig, props.GatewayCapabilities, tc.wantUserConfig, tc.wantCaps)
			}
		})
	}
}

func deliverWithProps(t *testing.T, a *checkpointAWE, taskID string, props a2a.UserProperties, redelivered bool) {
	t.Helper()
	props.UserID, props.ReplyTo = "alice", checkpointReplyTo
	req, bmsg := authzTaskMessage(taskID, props)
	msg := broker.NewDeliveredMessage("m-"+taskID, "", bmsg.Payload, func() {}, func() {})
	msg.UserProperties = bmsg.UserProperties
	msg.Redelivered = redelivered
	a.w.handleTaskRequest(t.Context(), *req, msg)
}
