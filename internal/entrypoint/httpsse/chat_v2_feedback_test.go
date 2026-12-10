// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

func seedFeedbackTask(t *testing.T, f *v2Session, owner string) string {
	t.Helper()
	id := idgen.New()
	agent := "OrchestratorAgent"
	handlerType := store.TaskHandlerTypeAgent
	if err := store.NewTaskRepo(f.core.Store()).Create(context.Background(), &store.Task{
		ID: id, UserID: owner, StartTime: 1_700_000_000_000, ExecutionMode: "foreground", Kind: store.TaskKindNormal,
		AgentName: &agent, HandlerName: &agent, HandlerType: &handlerType,
	}); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	return id
}

func feedbackBody(taskID, sessionID, rating string) string {
	return fmt.Sprintf(`{"taskId":%q,"sessionId":%q,"rating":%q,"comment":"helpful"}`, taskID, sessionID, rating)
}

func TestChatV2CreateFeedback(t *testing.T) {
	f := newV2Session(t)
	session := f.create(v2Alice)
	bobSession := f.create(v2Bob)
	task := seedFeedbackTask(t, f, v2Alice)
	bobTask := seedFeedbackTask(t, f, v2Bob)

	tests := []struct {
		name       string
		caller     string
		body       string
		wantStatus int
	}{
		{name: "the owner of the task and the session rates it", caller: v2Alice, body: feedbackBody(task, session.ID, "up"), wantStatus: http.StatusCreated},
		{name: "an identical re-POST returns the stored row", caller: v2Alice, body: feedbackBody(task, session.ID, "up"), wantStatus: http.StatusCreated},
		{name: "a second rating with different content is refused", caller: v2Alice, body: feedbackBody(task, session.ID, "down"), wantStatus: http.StatusConflict},
		{name: "another user's task answers 404", caller: v2Alice, body: feedbackBody(bobTask, session.ID, "up"), wantStatus: http.StatusNotFound},
		{name: "another user's session answers 404", caller: v2Alice, body: feedbackBody(seedFeedbackTask(t, f, v2Alice), bobSession.ID, "up"), wantStatus: http.StatusNotFound},
		{name: "an unknown task answers 404", caller: v2Alice, body: feedbackBody(idgen.New(), session.ID, "up"), wantStatus: http.StatusNotFound},
		{name: "a rating other than up or down is 422", caller: v2Alice, body: feedbackBody(task, session.ID, "meh"), wantStatus: http.StatusUnprocessableEntity},
		{name: "a missing rating is 422", caller: v2Alice, body: fmt.Sprintf(`{"taskId":%q,"sessionId":%q}`, task, session.ID), wantStatus: http.StatusUnprocessableEntity},
		{name: "a task id that is not a UUID is 422", caller: v2Alice, body: feedbackBody("not-a-uuid", session.ID, "up"), wantStatus: http.StatusUnprocessableEntity},
		{name: "an unknown body field is 400", caller: v2Alice, body: `{"taskId":"x","sessionId":"y","rating":"up","feedbackType":"up"}`, wantStatus: http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.call(http.MethodPost, "/feedback", tc.caller, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("POST /feedback = %d %s, want %d", rec.Code, rec.Body, tc.wantStatus)
			}
		})
	}

	t.Run("the stored feedback reads back as a typed resource", func(t *testing.T) {
		list := decodeBody[apicontract.PaginatedResponse[chatv2.Feedback]](t, f.call(http.MethodGet, "/feedback", v2Alice, ""))
		if len(list.Data) != 1 {
			t.Fatalf("alice's feedback = %+v, want one row", list.Data)
		}
		got := list.Data[0]
		want := chatv2.Feedback{ID: got.ID, Type: "feedback", TaskID: task, SessionID: session.ID, UserID: v2Alice, Rating: "up", Comment: new("helpful"), CreatedTime: got.CreatedTime, UpdatedTime: got.UpdatedTime}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("feedback mismatch (-want +got):\n%s", diff)
		}
		if got.CreatedTime == 0 {
			t.Error("createdTime is null, want the time the feedback was given")
		}
	})
}

func TestChatV2ListFeedback(t *testing.T) {
	f := newV2Session(t)
	session := f.create(v2Alice)
	bobSession := f.create(v2Bob)
	upTask, downTask, bobTask := seedFeedbackTask(t, f, v2Alice), seedFeedbackTask(t, f, v2Alice), seedFeedbackTask(t, f, v2Bob)
	for _, sub := range []struct{ caller, task, session, rating string }{
		{v2Alice, upTask, session.ID, "up"}, {v2Alice, downTask, session.ID, "down"}, {v2Bob, bobTask, bobSession.ID, "up"},
	} {
		if rec := f.call(http.MethodPost, "/feedback", sub.caller, feedbackBody(sub.task, sub.session, sub.rating)); rec.Code != http.StatusCreated {
			t.Fatalf("seed feedback = %d %s", rec.Code, rec.Body)
		}
	}

	tests := []struct {
		name       string
		caller     string
		query      string
		wantStatus int
		wantTasks  []string
		wantTotal  int
	}{
		{name: "the caller sees only their own feedback", caller: v2Alice, query: "", wantStatus: http.StatusOK, wantTasks: []string{downTask, upTask}, wantTotal: 2},
		{name: "a rating filter keeps one kind", caller: v2Alice, query: "?rating=up", wantStatus: http.StatusOK, wantTasks: []string{upTask}, wantTotal: 1},
		{name: "a task filter keeps one task", caller: v2Alice, query: "?taskId=" + downTask, wantStatus: http.StatusOK, wantTasks: []string{downTask}, wantTotal: 1},
		{name: "the total counts every match, not the page", caller: v2Alice, query: "?pageSize=1", wantStatus: http.StatusOK, wantTasks: []string{downTask}, wantTotal: 2},
		{name: "the second page holds the rest", caller: v2Alice, query: "?pageSize=1&pageNumber=2", wantStatus: http.StatusOK, wantTasks: []string{upTask}, wantTotal: 2},
		{name: "a time window in the future keeps nothing", caller: v2Alice, query: "?fromTime=2999-01-01T00:00:00Z", wantStatus: http.StatusOK, wantTasks: []string{}, wantTotal: 0},
		{name: "another user's task filter answers 404", caller: v2Alice, query: "?taskId=" + bobTask, wantStatus: http.StatusNotFound},
		{name: "a bad rating is 422", caller: v2Alice, query: "?rating=meh", wantStatus: http.StatusUnprocessableEntity},
		{name: "a bad session id is 422", caller: v2Alice, query: "?sessionId=nope", wantStatus: http.StatusUnprocessableEntity},
		{name: "a bad time is 422", caller: v2Alice, query: "?toTime=yesterday", wantStatus: http.StatusUnprocessableEntity},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.call(http.MethodGet, "/feedback"+tc.query, tc.caller, "")
			if rec.Code != tc.wantStatus {
				t.Fatalf("GET /feedback%s = %d %s, want %d", tc.query, rec.Code, rec.Body, tc.wantStatus)
			}
			if tc.wantTasks == nil {
				return
			}
			body := decodeBody[apicontract.PaginatedResponse[chatv2.Feedback]](t, rec)
			gotTasks := make([]string, 0, len(body.Data))
			for _, row := range body.Data {
				gotTasks = append(gotTasks, row.TaskID)
			}
			if diff := cmp.Diff(tc.wantTasks, gotTasks); diff != "" {
				t.Errorf("GET /feedback%s tasks mismatch (-want +got):\n%s", tc.query, diff)
			}
			if body.Meta.Pagination.Count != tc.wantTotal {
				t.Errorf("GET /feedback%s count = %d, want %d", tc.query, body.Meta.Pagination.Count, tc.wantTotal)
			}
		})
	}
}
