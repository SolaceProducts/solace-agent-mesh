// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

type cancelWriteFailingStore struct{ session.Store }

func (cancelWriteFailingStore) RecordTaskCancel(context.Context, session.TaskCancel) error {
	return errors.New("database down")
}

func proxyReplica(t *testing.T, store session.Store, creds *memCredentialService, tokenURL string) *ProxyInstance {
	t.Helper()
	p := newBrokerProxy(t)
	svc := p.svc.(*mockServices)
	svc.sessions = store
	svc.creds = creds
	p.cfg.TaskAuth = &AuthConfig{
		Type:             "oauth2_authorization_code",
		AuthorizationURL: tokenURL + "/authorize",
		TokenURL:         tokenURL + "/token",
		ClientID:         "cid",
		ClientSecret:     "csecret",
	}
	ctx := t.Context()
	p.runCtx.Store(&ctx)
	return p
}

func tokenServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"fresh-at","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func forwardedOn(t *testing.T, p *ProxyInstance) broker.Queue {
	t.Helper()
	return subscribeTopic(t, p.svc.Broker(), "forward-watch-"+p.instanceID, p.forwardTopic())
}

func nextForwarded(t *testing.T, p *ProxyInstance, q broker.Queue) *broker.Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	msg, err := p.svc.Broker().Receive(ctx, q)
	if err != nil || msg == nil {
		t.Fatalf("nothing passed on: %v", err)
	}
	return msg
}

func noForwarded(t *testing.T, p *ProxyInstance, q broker.Queue) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if msg, _ := p.svc.Broker().Receive(ctx, q); msg != nil {
		t.Fatalf("unexpected message passed on: %s", msg.Payload)
	}
}

func proxyCancelDelivery(t *testing.T, taskID string, acks, nacks *atomic.Int32) (*broker.Message, *a2a.Request) {
	t.Helper()
	req := a2a.NewCancelTaskRequest(taskID)
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return broker.NewDeliveredMessage("cancel-"+taskID, "topic", payload, func() { acks.Add(1) }, func() { nacks.Add(1) }), req
}

func signInDelivery(t *testing.T, taskID, fromUser, verifier string) (*broker.Message, *a2a.Request) {
	t.Helper()
	req := &a2a.Request{
		Method: "message/send",
		ID:     "auth-" + taskID,
		Params: map[string]any{"message": map[string]any{
			"parts": []any{map[string]any{"kind": "data", "data": map[string]any{
				"type":                 "auth_response",
				"target_agent_task_id": taskID,
				"code":                 "authorization-code-marker",
				"code_verifier":        verifier,
			}}},
		}},
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	msg := broker.NewDeliveredMessage("m-"+taskID, "topic", data, func() {}, nil)
	msg.UserProperties = map[string]string{"userId": fromUser}
	return msg, req
}

func parkedForSignIn(p *ProxyInstance, taskID, userID string) *TaskContext {
	tc := &TaskContext{TaskID: taskID, UserID: userID, ReplyToTopic: "reply/" + taskID, CredentialKey: "a2a_proxy_test-proxy", CreatedAt: time.Now()}
	tc.OriginalRequest = &a2a.Request{Method: "message/send", ID: taskID}
	p.tasks.Add(tc)
	return tc
}

func TestProxyCancelForATaskOnAnotherAWEIsStoredPassedOnAndAppliedByItsHolder(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder := proxyReplica(t, store, newMemCredentialService(), "http://unused")
	other := proxyReplica(t, store, newMemCredentialService(), "http://unused")
	holder.tasks.Add(&TaskContext{TaskID: "task-1", CreatedAt: time.Now()})
	watch := forwardedOn(t, other)
	var acks, nacks atomic.Int32
	msg, req := proxyCancelDelivery(t, "task-1", &acks, &nacks)

	other.handleCancel(t.Context(), msg, req)

	if acks.Load() != 1 || nacks.Load() != 0 {
		t.Fatalf("acks = %d, nacks = %d; want one ack after the cancel was stored", acks.Load(), nacks.Load())
	}
	stored, _ := store.ListTaskCancels(t.Context(), time.Time{})
	if len(stored) != 1 || stored[0].TaskID != "task-1" || stored[0].AppName != "test-proxy" {
		t.Fatalf("stored cancels = %+v", stored)
	}
	holder.handleForwarded(t.Context(), nextForwarded(t, other, watch))
	if holder.tasks.Get("task-1") != nil {
		t.Fatal("the holder did not cancel the task on the passed-on cancel")
	}
}

func TestProxyHolderSweepCancelsAStoredCancelWhenThePassOnIsLost(t *testing.T) {
	t.Parallel()
	holder := proxyReplica(t, session.NewMemoryStore(), newMemCredentialService(), "http://unused")
	holder.tasks.Add(&TaskContext{TaskID: "task-1", CreatedAt: time.Now()})

	holder.HolderSweep(t.Context(), []string{"task-1", "task-elsewhere"})

	if holder.tasks.Get("task-1") != nil {
		t.Fatal("the sweep did not cancel the task")
	}
}

func TestProxyCancelThatCannotBeStoredIsPassedOnAndDeliveredAgain(t *testing.T) {
	t.Parallel()
	other := proxyReplica(t, cancelWriteFailingStore{Store: session.NewMemoryStore()}, newMemCredentialService(), "http://unused")
	watch := forwardedOn(t, other)
	var acks, nacks atomic.Int32
	msg, req := proxyCancelDelivery(t, "task-1", &acks, &nacks)

	other.handleCancel(t.Context(), msg, req)

	if acks.Load() != 0 || nacks.Load() != 1 {
		t.Fatalf("acks = %d, nacks = %d; want one nack", acks.Load(), nacks.Load())
	}
	nextForwarded(t, other, watch)
}

func TestProxySignInTakenByTheOtherAWEIsPassedOnUnchangedAndFinishedByItsHolder(t *testing.T) {
	t.Parallel()
	url := tokenServer(t)
	creds := newMemCredentialService()
	holder := proxyReplica(t, session.NewMemoryStore(), creds, url)
	other := proxyReplica(t, session.NewMemoryStore(), creds, url)
	tc := parkedForSignIn(holder, "task-1", "alice")
	watch := forwardedOn(t, other)
	msg, req := signInDelivery(t, "task-1", "alice", "the-verifier")

	other.handleAuthResponse(t.Context(), msg, req)

	if saved, _ := creds.Get(t.Context(), "test-proxy", "test-proxy", "alice", "a2a_proxy_test-proxy"); saved != "" {
		t.Fatalf("the AWE without the task saved a token: %q", saved)
	}
	passedOn := nextForwarded(t, other, watch)
	if string(passedOn.Payload) != string(msg.Payload) {
		t.Fatalf("passed on %s, want the original answer", passedOn.Payload)
	}

	holder.handleForwarded(t.Context(), passedOn)

	saved, _ := creds.Get(t.Context(), "test-proxy", "test-proxy", "alice", "a2a_proxy_test-proxy")
	if !strings.Contains(saved, "fresh-at") || tc.OAuth2Token != "fresh-at" {
		t.Fatalf("saved token %q, task token %q; want the holder to finish the sign-in", saved, tc.OAuth2Token)
	}
}

func TestProxyHolderRefusesAPassedOnSignInFromAnotherUser(t *testing.T) {
	t.Parallel()
	url := tokenServer(t)
	creds := newMemCredentialService()
	holder := proxyReplica(t, session.NewMemoryStore(), creds, url)
	tc := parkedForSignIn(holder, "task-1", "alice")
	msg, _ := signInDelivery(t, "task-1", "mallory", "the-verifier")

	holder.handleForwarded(t.Context(), msg)

	for _, user := range []string{"alice", "mallory"} {
		if saved, _ := creds.Get(t.Context(), "test-proxy", "test-proxy", user, "a2a_proxy_test-proxy"); saved != "" {
			t.Fatalf("a token was saved for %s: %q", user, saved)
		}
	}
	if tc.OriginalRequest == nil || tc.OAuth2Token != "" {
		t.Fatal("the task resumed on another user's sign-in")
	}
}

func TestProxyIgnoresPassedOnMessagesForTasksItDoesNotHold(t *testing.T) {
	t.Parallel()
	p := proxyReplica(t, session.NewMemoryStore(), newMemCredentialService(), "http://unused")
	watch := forwardedOn(t, p)
	msg, _ := signInDelivery(t, "task-elsewhere", "alice", "")
	cancelMsg, _ := proxyCancelDelivery(t, "task-elsewhere", new(atomic.Int32), new(atomic.Int32))

	p.handleForwarded(t.Context(), msg)
	p.handleForwarded(t.Context(), cancelMsg)
	p.handleForwarded(t.Context(), &broker.Message{Payload: []byte("not json")})

	noForwarded(t, p, watch)
}

func TestProxyCancelWithoutATaskIDIsAcknowledgedAndNotPassedOn(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	other := proxyReplica(t, store, newMemCredentialService(), "http://unused")
	watch := forwardedOn(t, other)
	var acks, nacks atomic.Int32
	msg, req := proxyCancelDelivery(t, "", &acks, &nacks)

	other.handleCancel(t.Context(), msg, req)

	if acks.Load() != 1 || nacks.Load() != 0 {
		t.Fatalf("acks = %d, nacks = %d; want one ack", acks.Load(), nacks.Load())
	}
	if stored, _ := store.ListTaskCancels(t.Context(), time.Time{}); len(stored) != 0 {
		t.Fatalf("stored cancels = %+v, want none", stored)
	}
	noForwarded(t, other, watch)
}
