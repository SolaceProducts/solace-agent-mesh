// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

type v2Scheduled struct {
	*v2Session
	repo *store.ScheduledTaskRepo
}

const (
	badExpressionBody = `{"name":"n","scheduleType":"cron","scheduleExpression":"nope","targetAgentName":"agent","taskMessage":"x"}`
	badTimezoneBody   = `{"name":"n","scheduleType":"cron","scheduleExpression":"0 9 * * *","targetAgentName":"agent","taskMessage":"x","timezone":"Mars/Base"}`
)

func newV2Scheduled(t *testing.T) *v2Scheduled {
	t.Helper()
	a, core, sess, chat, _ := setupTestAdapterWithDBConfig(t, map[string]any{"scheduler_service": map[string]any{"enabled": true}})
	core.AgentRegistry().AddOrUpdate(a2a.AgentCard{Name: "agent"})
	return &v2Scheduled{
		v2Session: &v2Session{t: t, a: a, core: core, sess: sess, chat: chat},
		repo:      store.NewScheduledTaskRepo(core.Store()),
	}
}

const scheduledTaskBody = `{"name":"Daily digest","scheduleType":"cron","scheduleExpression":"0 9 * * *","timezone":"UTC","targetAgentName":"agent","taskMessage":[{"kind":"text","text":"hello"}]}`

func (f *v2Scheduled) createTask(caller string) chatv2.ScheduledTask {
	f.t.Helper()
	rec := f.call(http.MethodPost, "/scheduledTasks", caller, scheduledTaskBody)
	if rec.Code != http.StatusCreated {
		f.t.Fatalf("create task = %d %s, want 201", rec.Code, rec.Body)
	}
	return decodeData[chatv2.ScheduledTask](f.t, rec)
}

func (f *v2Scheduled) seedTask(owner *string) *store.ScheduledTask {
	f.t.Helper()
	task := &store.ScheduledTask{
		ID: idgen.New(), Name: "seed-" + idgen.New(), Namespace: "test-ns", UserID: owner, CreatedBy: "creator@example.com",
		ScheduleType: "cron", ScheduleExpression: "0 0 * * *", Timezone: "UTC", TargetAgentName: "agent", TargetType: "agent",
		TaskMessage: `[{"kind":"text","text":"x"}]`, Enabled: true, Source: "ui",
	}
	if err := f.repo.Create(context.Background(), task); err != nil {
		f.t.Fatal(err)
	}
	return task
}

func (f *v2Scheduled) seedExecution(taskID string, scheduledFor int64) *store.ScheduledTaskExecution {
	f.t.Helper()
	a2aID := idgen.New()
	finalizedAt := scheduledFor
	exec := &store.ScheduledTaskExecution{ID: idgen.New(), ScheduledTaskID: taskID, Status: "completed", A2ATaskID: &a2aID, ScheduledFor: scheduledFor, TriggerType: store.TriggerTypeScheduled, FinalizedAt: &finalizedAt}
	if err := f.repo.CreateExecution(context.Background(), exec); err != nil {
		f.t.Fatal(err)
	}
	return exec
}

func decodeListData[T any](t *testing.T, rec *httptest.ResponseRecorder) []T {
	t.Helper()
	return decodeData[[]T](t, rec)
}

func TestChatV2ScheduledTaskCreateGetUpdateDelete(t *testing.T) {
	f := newV2Scheduled(t)

	task := f.createTask(v2Alice)
	if task.Type != "scheduledTask" || task.OwnerID == nil || *task.OwnerID != v2Alice || task.Status != "active" || task.CreatedTime == 0 {
		t.Fatalf("created = %+v, want an active scheduledTask owned by alice", task)
	}
	if task.Description != nil || task.LastExecution != nil {
		t.Errorf("empty fields must be null: description %v, lastExecution %v", task.Description, task.LastExecution)
	}

	got := f.call(http.MethodGet, "/scheduledTasks/"+task.ID, v2Alice, "")
	if got.Code != http.StatusOK || decodeData[chatv2.ScheduledTask](t, got).Name != "Daily digest" {
		t.Fatalf("get = %d %s", got.Code, got.Body)
	}

	patched := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"name":"Renamed","description":"for the team","maxRetries":2}`)
	if patched.Code != http.StatusOK {
		t.Fatalf("patch = %d %s", patched.Code, patched.Body)
	}
	updated := decodeData[chatv2.ScheduledTask](t, patched)
	if updated.Name != "Renamed" || updated.Description == nil || *updated.Description != "for the team" || updated.MaxRetries != 2 || updated.ScheduleExpression != "0 9 * * *" {
		t.Errorf("patched = %+v, want the sent fields changed and the rest kept", updated)
	}

	cleared := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"description":null}`)
	if got := decodeData[chatv2.ScheduledTask](t, cleared); got.Description != nil {
		t.Errorf("description after null = %v, want null", got.Description)
	}
	if rec := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"name":null}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("name null = %d, want 422", rec.Code)
	}
	if rec := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"bogus":1}`); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown field = %d, want 400", rec.Code)
	}
	if rec := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"scheduleType":"weekly"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad scheduleType = %d, want 422", rec.Code)
	}

	if rec := f.call(http.MethodDelete, "/scheduledTasks/"+task.ID, v2Alice, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if rec := f.call(http.MethodGet, "/scheduledTasks/"+task.ID, v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("get after delete = %d, want 404", rec.Code)
	}
}

func TestChatV2ScheduledTaskCreateRefusesBadInputWithFieldDetails(t *testing.T) {
	f := newV2Scheduled(t)
	for name, body := range map[string]string{
		"no name":          `{"scheduleType":"cron","scheduleExpression":"0 9 * * *","targetAgentName":"agent","taskMessage":"x"}`,
		"bad expression":   badExpressionBody,
		"unknown agent":    `{"name":"n","scheduleType":"cron","scheduleExpression":"0 9 * * *","targetAgentName":"ghost","taskMessage":"x"}`,
		"bad timezone":     badTimezoneBody,
		"unknown body key": `{"name":"n","bogus":1}`,
	} {
		rec := f.call(http.MethodPost, "/scheduledTasks", v2Alice, body)
		want := http.StatusUnprocessableEntity
		if name == "unknown body key" {
			want = http.StatusBadRequest
		}
		if rec.Code != want {
			t.Errorf("%s = %d %s, want %d", name, rec.Code, rec.Body, want)
		}
	}
	f.createTask(v2Alice)
	if rec := f.call(http.MethodPost, "/scheduledTasks", v2Alice, scheduledTaskBody); rec.Code != http.StatusConflict {
		t.Errorf("duplicate name = %d, want 409", rec.Code)
	}
}

func TestChatV2ScheduledTaskListFiltersByOwnershipAndEnabled(t *testing.T) {
	f := newV2Scheduled(t)
	mine := f.createTask(v2Alice)
	bob := v2Bob
	f.seedTask(&bob)
	shared := f.seedTask(nil)
	disabled := f.call(http.MethodPost, "/scheduledTasks", v2Alice, strings.Replace(scheduledTaskBody, `"Daily digest"`, `"Off","enabled":false`, 1))
	if disabled.Code != http.StatusCreated {
		t.Fatalf("create disabled = %d %s", disabled.Code, disabled.Body)
	}

	ids := func(query string) map[string]bool {
		rec := f.call(http.MethodGet, "/scheduledTasks"+query, v2Alice, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list%s = %d %s", query, rec.Code, rec.Body)
		}
		out := map[string]bool{}
		for _, item := range decodeListData[chatv2.ScheduledTask](t, rec) {
			out[item.ID] = true
		}
		return out
	}
	if got := ids(""); !got[mine.ID] || !got[shared.ID] || len(got) != 3 {
		t.Errorf("namespace list = %v, want alice's two tasks and the shared one, not bob's", got)
	}
	if got := ids("?ownership=mine"); !got[mine.ID] || got[shared.ID] || len(got) != 2 {
		t.Errorf("mine list = %v, want only alice's", got)
	}
	if got := ids("?enabled=true"); len(got) != 2 || !got[mine.ID] || !got[shared.ID] {
		t.Errorf("enabled list = %v, want the two enabled tasks", got)
	}
	for _, query := range []string{"?ownership=all", "?ownership=MINE", "?enabled=false", "?pageSize=0"} {
		if rec := f.call(http.MethodGet, "/scheduledTasks"+query, v2Alice, ""); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("list%s = %d, want 422", query, rec.Code)
		}
	}
	empty := f.call(http.MethodGet, "/scheduledTasks?ownership=mine", v2Bob, "")
	if strings.Contains(empty.Body.String(), `"data":null`) {
		t.Errorf("list must never send data null: %s", empty.Body)
	}
}

func TestChatV2ScheduledTaskRoutesAnswer404ToAnotherUser(t *testing.T) {
	f := newV2Scheduled(t)
	task := f.createTask(v2Alice)
	exec := f.seedExecution(task.ID, 1000)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/scheduledTasks/" + task.ID, ""},
		{http.MethodPatch, "/scheduledTasks/" + task.ID, `{"name":"mine now"}`},
		{http.MethodDelete, "/scheduledTasks/" + task.ID, ""},
		{http.MethodPut, "/scheduledTasks/" + task.ID + "/run", ""},
		{http.MethodPut, "/scheduledTasks/" + task.ID + "/enable", ""},
		{http.MethodPut, "/scheduledTasks/" + task.ID + "/disable", ""},
		{http.MethodGet, "/scheduledTaskExecutions/" + exec.ID, ""},
		{http.MethodDelete, "/scheduledTaskExecutions/" + exec.ID, ""},
	} {
		if rec := f.call(c.method, c.path, v2Bob, c.body); rec.Code != http.StatusNotFound {
			t.Errorf("bob %s %s = %d %s, want 404", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if rec := f.call(http.MethodGet, "/scheduledTasks/"+task.ID, v2Alice, ""); rec.Code != http.StatusOK {
		t.Errorf("alice's task after bob's attempts = %d, want 200", rec.Code)
	}
	if rec := f.call(http.MethodGet, "/scheduledTaskExecutions?scheduledTaskId="+task.ID, v2Bob, ""); rec.Code != http.StatusOK ||
		len(decodeListData[chatv2.ScheduledTaskExecution](t, rec)) != 0 {
		t.Errorf("bob's list of alice's task = %d %s, want an empty page", rec.Code, rec.Body)
	}
}

func TestChatV2ScheduledTaskOfForeignNamespaceAnswers404(t *testing.T) {
	f := newV2Scheduled(t)
	alice := v2Alice
	task := f.seedTask(&alice)
	if err := f.repo.Update(context.Background(), task.ID, map[string]any{"namespace": "other-ns"}); err != nil {
		t.Fatal(err)
	}
	if rec := f.call(http.MethodGet, "/scheduledTasks/"+task.ID, v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("task of another namespace = %d, want 404", rec.Code)
	}
}

func TestChatV2NamespaceLevelTaskIsVisibleToEveryUserInTheNamespace(t *testing.T) {
	f := newV2Scheduled(t)
	shared := f.seedTask(nil)
	exec := f.seedExecution(shared.ID, 1000)
	for _, caller := range []string{v2Alice, v2Bob} {
		if rec := f.call(http.MethodGet, "/scheduledTasks/"+shared.ID, caller, ""); rec.Code != http.StatusOK {
			t.Errorf("%s reads the shared task = %d, want 200", caller, rec.Code)
		}
		if rec := f.call(http.MethodGet, "/scheduledTaskExecutions/"+exec.ID, caller, ""); rec.Code != http.StatusOK {
			t.Errorf("%s reads the shared task's run = %d, want 200", caller, rec.Code)
		}
	}
	if rec := f.call(http.MethodGet, "/scheduledTasks/"+shared.ID, v2Bob, ""); decodeData[chatv2.ScheduledTask](t, rec).OwnerID != nil {
		t.Errorf("a namespace-level task must send ownerId null")
	}
}

func TestChatV2ScheduledTaskRefusesNonUUIDIds(t *testing.T) {
	f := newV2Scheduled(t)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/scheduledTasks/not-a-uuid"},
		{http.MethodPatch, "/scheduledTasks/not-a-uuid"},
		{http.MethodDelete, "/scheduledTasks/not-a-uuid"},
		{http.MethodPut, "/scheduledTasks/not-a-uuid/run"},
		{http.MethodPut, "/scheduledTasks/not-a-uuid/enable"},
		{http.MethodPut, "/scheduledTasks/not-a-uuid/disable"},
		{http.MethodGet, "/scheduledTaskExecutions/not-a-uuid"},
		{http.MethodDelete, "/scheduledTaskExecutions/not-a-uuid"},
	} {
		body := ""
		if c.method == http.MethodPatch {
			body = `{}`
		}
		if rec := f.call(c.method, c.path, v2Alice, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s = %d, want 400 for a path id that is not a UUID", c.method, c.path, rec.Code)
		}
	}
	if rec := f.call(http.MethodGet, "/scheduledTaskExecutions?scheduledTaskId=nope", v2Alice, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("filter not a UUID = %d, want 422", rec.Code)
	}
}

func TestChatV2ScheduledTaskEnableAndDisableReturnTheTask(t *testing.T) {
	f := newV2Scheduled(t)
	task := f.createTask(v2Alice)

	off := f.call(http.MethodPut, "/scheduledTasks/"+task.ID+"/disable", v2Alice, "")
	if off.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", off.Code, off.Body)
	}
	if got := decodeData[chatv2.ScheduledTask](t, off); got.Enabled || got.Status != "paused" || got.Type != "scheduledTask" {
		t.Errorf("disabled = %+v, want a paused task", got)
	}
	on := f.call(http.MethodPut, "/scheduledTasks/"+task.ID+"/enable", v2Alice, "")
	if on.Code != http.StatusOK {
		t.Fatalf("enable = %d %s", on.Code, on.Body)
	}
	if got := decodeData[chatv2.ScheduledTask](t, on); !got.Enabled || got.Status != "active" || got.NextRunTime == 0 {
		t.Errorf("enabled = %+v, want an active task with a next run", got)
	}
}

func TestChatV2ScheduledTaskRunAnswers202WithTheExecutionToPoll(t *testing.T) {
	f := newV2Scheduled(t)
	task := f.createTask(v2Alice)

	rec := f.call(http.MethodPut, "/scheduledTasks/"+task.ID+"/run", v2Alice, "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("run = %d %s, want 202", rec.Code, rec.Body)
	}
	op := decodeData[struct {
		ID            string  `json:"id"`
		Type          string  `json:"type"`
		ResourceID    *string `json:"resourceId"`
		OperationType string  `json:"operationType"`
		CreatedBy     string  `json:"createdBy"`
		Status        string  `json:"status"`
	}](t, rec)
	if op.Type != "operation" || op.OperationType != "run_scheduled_task" || op.Status != "pending" || op.CreatedBy != v2Alice ||
		op.ResourceID == nil || *op.ResourceID != task.ID {
		t.Fatalf("operation = %+v, want a pending run_scheduled_task of the task by alice", op)
	}
	location := rec.Header().Get("Location")
	if location != chatv2.Prefix+"/scheduledTaskExecutions/"+op.ID {
		t.Fatalf("Location = %q, want the execution under /scheduledTaskExecutions", location)
	}

	read := f.call(http.MethodGet, strings.TrimPrefix(location, chatv2.Prefix), v2Alice, "")
	if read.Code != http.StatusOK {
		t.Fatalf("poll = %d %s", read.Code, read.Body)
	}
	exec := decodeData[chatv2.ScheduledTaskExecution](t, read)
	if exec.ID != op.ID || exec.ScheduledTaskID != task.ID || exec.TriggerType != "manual" || exec.TriggeredBy == nil || *exec.TriggeredBy != v2Alice || exec.Type != "scheduledTaskExecution" {
		t.Errorf("execution = %+v, want a manual run triggered by alice", exec)
	}

	if again := f.call(http.MethodPut, "/scheduledTasks/"+task.ID+"/run", v2Alice, ""); again.Code != http.StatusConflict {
		t.Errorf("second run while the first is pending = %d %s, want 409", again.Code, again.Body)
	}
}

func TestChatV2ScheduledTaskExecutionsListFilterAndDelete(t *testing.T) {
	f := newV2Scheduled(t)
	alice := v2Alice
	one, two := f.seedTask(&alice), f.seedTask(&alice)
	bob := v2Bob
	bobs := f.seedTask(&bob)
	oldest := f.seedExecution(one.ID, 1_000_000)
	newest := f.seedExecution(one.ID, 3_000_000)
	other := f.seedExecution(two.ID, 2_000_000)
	f.seedExecution(bobs.ID, 4_000_000)

	list := func(query string) []chatv2.ScheduledTaskExecution {
		rec := f.call(http.MethodGet, "/scheduledTaskExecutions"+query, v2Alice, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list%s = %d %s", query, rec.Code, rec.Body)
		}
		return decodeListData[chatv2.ScheduledTaskExecution](t, rec)
	}
	all := list("")
	if len(all) != 3 || all[0].ID != newest.ID || all[1].ID != other.ID || all[2].ID != oldest.ID {
		t.Errorf("default list = %v, want alice's three runs newest first and none of bob's", ids(all))
	}
	if asc := list("?sort=scheduledForTime:asc"); len(asc) != 3 || asc[0].ID != oldest.ID {
		t.Errorf("ascending list = %v, want the oldest first", ids(asc))
	}
	if recent := list("?pageSize=1"); len(recent) != 1 || recent[0].ID != newest.ID {
		t.Errorf("pageSize=1 = %v, want the latest run", ids(recent))
	}
	pageTwo := f.call(http.MethodGet, "/scheduledTaskExecutions?pageSize=2&pageNumber=2", v2Alice, "")
	var paged struct {
		Data []chatv2.ScheduledTaskExecution `json:"data"`
		Meta struct {
			Pagination struct {
				Count int `json:"count"`
			} `json:"pagination"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(pageTwo.Body.Bytes(), &paged); err != nil || pageTwo.Code != http.StatusOK {
		t.Fatalf("page 2 = %d %s", pageTwo.Code, pageTwo.Body)
	}
	if len(paged.Data) != 1 || paged.Data[0].ID != oldest.ID || paged.Meta.Pagination.Count != 3 {
		t.Errorf("page 2 of 2 = %v of %d, want the oldest run and a total of 3 (bob's run is not counted)", ids(paged.Data), paged.Meta.Pagination.Count)
	}
	if byTask := list("?scheduledTaskId=" + two.ID); len(byTask) != 1 || byTask[0].ID != other.ID {
		t.Errorf("scheduledTaskId filter = %v, want task two's run", ids(byTask))
	}
	if byA2A := list("?a2aTaskId=" + *oldest.A2ATaskID); len(byA2A) != 1 || byA2A[0].ID != oldest.ID {
		t.Errorf("a2aTaskId filter = %v, want the one run", ids(byA2A))
	}
	if none := list("?a2aTaskId=" + idgen.New()); len(none) != 0 {
		t.Errorf("a2aTaskId of no run = %v, want an empty page", ids(none))
	}
	if window := list("?fromTime=1970-01-01T00:30:00.000Z&toTime=1970-01-01T00:45:00.000Z"); len(window) != 1 || window[0].ID != other.ID {
		t.Errorf("time window = %v, want only the run due in it", ids(window))
	}
	for _, query := range []string{"?sort=name", "?ownership=all", "?fromTime=yesterday", "?bogus=1"} {
		rec := f.call(http.MethodGet, "/scheduledTaskExecutions"+query, v2Alice, "")
		if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
			t.Errorf("list%s = %d, want a refusal", query, rec.Code)
		}
	}

	running := &store.ScheduledTaskExecution{ID: idgen.New(), ScheduledTaskID: one.ID, Status: "running", ScheduledFor: 5_000_000, TriggerType: store.TriggerTypeManual}
	if err := f.repo.CreateExecution(context.Background(), running); err != nil {
		t.Fatal(err)
	}
	if rec := f.call(http.MethodDelete, "/scheduledTaskExecutions/"+running.ID, v2Alice, ""); rec.Code != http.StatusConflict {
		t.Errorf("DELETE of a running execution = %d %s, want 409", rec.Code, rec.Body)
	}
	if rec := f.call(http.MethodDelete, "/scheduledTaskExecutions/"+oldest.ID, v2Alice, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if rec := f.call(http.MethodGet, "/scheduledTaskExecutions/"+oldest.ID, v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("get after delete = %d, want 404", rec.Code)
	}
}

func ids(execs []chatv2.ScheduledTaskExecution) []string {
	out := make([]string, len(execs))
	for i, e := range execs {
		out[i] = e.ID
	}
	return out
}

func TestChatV2ScheduledTaskExecutionSessionIsReadOnlyByTheSessionOwner(t *testing.T) {
	f := newV2Scheduled(t)
	alice := v2Alice
	task := f.seedTask(nil)
	exec := f.seedExecution(task.ID, 1000)
	session := &store.Session{ID: idgen.New(), UserID: alice, Source: ptr(store.SourceFilterScheduler), Name: ptr("Run")}
	if err := store.NewGatewaySessionKeyRepo(f.core.Store()).CreateSessionWithMapping(context.Background(), session, store.GatewayTypeScheduled, exec.ID); err != nil {
		t.Fatal(err)
	}

	for _, caller := range []string{v2Alice, v2Bob} {
		got := decodeData[chatv2.ScheduledTaskExecution](t, f.call(http.MethodGet, "/scheduledTaskExecutions/"+exec.ID, caller, ""))
		if got.SessionID == nil || *got.SessionID != session.ID {
			t.Fatalf("%s sees sessionId %v, want %s", caller, got.SessionID, session.ID)
		}
	}
	if rec := f.call(http.MethodGet, "/sessions/"+session.ID, v2Alice, ""); rec.Code != http.StatusOK {
		t.Errorf("session owner reads the session = %d %s, want 200", rec.Code, rec.Body)
	}
	if rec := f.call(http.MethodGet, "/sessions/"+session.ID, v2Bob, ""); rec.Code != http.StatusNotFound {
		t.Errorf("another user reads the session = %d, want 404", rec.Code)
	}
}

func TestChatV2SchedulerStatusAndPreview(t *testing.T) {
	f := newV2Scheduled(t)
	f.createTask(v2Alice)

	status := f.call(http.MethodGet, "/scheduledTasks/scheduler/status", v2Alice, "")
	if status.Code != http.StatusOK {
		t.Fatalf("status = %d %s", status.Code, status.Body)
	}
	got := decodeData[chatv2.SchedulerStatus](t, status)
	if got.Type != "schedulerStatus" || got.ID == "" || got.Namespace != "test-ns" || got.ActiveTasksCount != 1 {
		t.Errorf("status = %+v, want one active task in test-ns", got)
	}
	if strings.Contains(status.Body.String(), "schedulerRunning") {
		t.Errorf("the constant schedulerRunning flag must not be sent: %s", status.Body)
	}

	preview := f.call(http.MethodPost, "/scheduledTasks/preview", v2Alice, `{"scheduleType":"cron","scheduleExpression":"0 9 * * *","count":3}`)
	if preview.Code != http.StatusCreated {
		t.Fatalf("preview = %d %s, want 201 as any POST that is not a list", preview.Code, preview.Body)
	}
	if p := decodeData[chatv2.SchedulePreview](t, preview); len(p.NextTimes) != 3 || p.Timezone != "UTC" || p.NextTimes[0] >= p.NextTimes[1] {
		t.Errorf("preview = %+v, want three increasing times in UTC", p)
	}
	if rec := f.call(http.MethodPost, "/scheduledTasks/preview", v2Alice, `{"scheduleType":"cron","scheduleExpression":"nope"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad schedule = %d, want 422", rec.Code)
	}
}

func TestChatV2ScheduledTaskBuilderRoutesAreAbsentWithoutAModel(t *testing.T) {
	f := newV2Scheduled(t)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/scheduledTasks/builder/greeting"},
		{http.MethodPost, "/scheduledTasks/builder/chat"},
		{http.MethodPost, "/scheduledTasks/builder/conflictChecks"},
	} {
		if rec := f.call(c.method, c.path, v2Alice, `{}`); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d, want it unrouted without a model", c.method, c.path, rec.Code)
		}
	}
}

func TestChatV2ScheduledTaskBuilderRoutesAreMountedWithAModel(t *testing.T) {
	mounted := map[string]bool{}
	for _, r := range newCoverageAdapter(t).Routes() {
		mounted[r.Method+" "+r.Path] = true
	}
	for _, key := range []string{
		"POST " + chatv2.Prefix + "/scheduledTasks/builder/chat",
		"GET " + chatv2.Prefix + "/scheduledTasks/builder/greeting",
		"POST " + chatv2.Prefix + "/scheduledTasks/builder/conflictChecks",
		"GET " + chatv2.Prefix + "/scheduledTaskExecutions/{id}",
	} {
		if !mounted[key] {
			t.Errorf("%s is not mounted", key)
		}
	}
}

func TestChatV2ScheduledTaskBuilderGreetingAnswersWithoutAModelCall(t *testing.T) {
	h := setupTaskBuilderTest(t, &mockLLMClient{response: "unused"})
	routes := h.chatV2Routes()
	mux := http.NewServeMux()
	apicontract.Mount(mux, chatv2.Prefix, routes, chatV2Guard(originPolicy{}), nil)

	req := withIdentity(httptest.NewRequest(http.MethodGet, chatv2.Prefix+"/scheduledTasks/builder/greeting", nil), v2Alice)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("greeting = %d %s", rec.Code, rec.Body)
	}
	reply := decodeData[chatv2.BuilderReply](t, rec)
	if reply.Message == "" || reply.IsError || reply.TaskUpdates == nil || reply.InlineComponent != nil {
		t.Errorf("greeting = %+v, want a message with empty updates", reply)
	}
	if !strings.Contains(rec.Body.String(), `"inlineComponent":null`) {
		t.Errorf("inlineComponent must be sent as null: %s", rec.Body)
	}

	blank := httptest.NewRecorder()
	chat := withIdentity(httptest.NewRequest(http.MethodPost, chatv2.Prefix+"/scheduledTasks/builder/chat", strings.NewReader(`{"message":"  "}`)), v2Alice)
	chat.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(blank, chat)
	if blank.Code != http.StatusUnprocessableEntity {
		t.Errorf("blank message = %d %s, want 422", blank.Code, blank.Body)
	}
}

func TestChatV2ScheduledTaskRunCarriesTheBudgetResetInRetryAfter(t *testing.T) {
	resets := time.Now().Add(2 * time.Hour)
	fail := failTask(http.StatusTooManyRequests, "spent")
	fail.cause = &budget.ExhaustedError{ResetsAt: resets}

	rec := httptest.NewRecorder()
	apicontract.Handle(func(context.Context, struct{}) (struct{}, error) { return struct{}{}, fail.asError() }, "x").
		ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodPut, "/x", nil), v2Alice))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("refusal = %d, Retry-After %q, want 429 with the header", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestChatV2ScheduledTaskPatchTaskMetadataNullStoresSQLNull(t *testing.T) {
	f := newV2Scheduled(t)
	task := f.createTask(v2Alice)
	if rec := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"taskMetadata":{"a":1}}`); rec.Code != http.StatusOK {
		t.Fatalf("set metadata = %d %s", rec.Code, rec.Body)
	}
	rec := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"taskMetadata":null}`)
	if rec.Code != http.StatusOK || decodeData[chatv2.ScheduledTask](t, rec).TaskMetadata != nil {
		t.Fatalf("clear = %d %s, want taskMetadata null", rec.Code, rec.Body)
	}
	row, err := f.repo.GetByID(context.Background(), task.ID)
	if err != nil || row == nil {
		t.Fatalf("load stored task = %v, %v", row, err)
	}
	if row.TaskMetadata != nil {
		t.Errorf("stored task_metadata = %v, want SQL NULL", row.TaskMetadata)
	}
}

func TestChatV2ScheduledTaskNamesTheTimezoneFieldOfAScheduleFailure(t *testing.T) {
	f := newV2Scheduled(t)
	task := f.createTask(v2Alice)
	for name, c := range map[string]struct{ method, path, body string }{
		"update":  {http.MethodPatch, "/scheduledTasks/" + task.ID, `{"timezone":"Mars/Base"}`},
		"preview": {http.MethodPost, "/scheduledTasks/preview", `{"scheduleType":"cron","scheduleExpression":"0 9 * * *","timezone":"Mars/Base"}`},
	} {
		rec := f.call(c.method, c.path, v2Alice, c.body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"timezone"`) || strings.Contains(rec.Body.String(), `"scheduleExpression"`) {
			t.Errorf("%s = %d %s, want 422 naming timezone", name, rec.Code, rec.Body)
		}
	}
}

func TestChatV2ConfigTaskRefusesAnEditWith403BeforeValidation(t *testing.T) {
	f := newV2Scheduled(t)
	alice := v2Alice
	task := f.seedTask(&alice)
	if err := f.repo.Update(context.Background(), task.ID, map[string]any{"source": "config"}); err != nil {
		t.Fatal(err)
	}
	if rec := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"name":null}`); rec.Code != http.StatusForbidden {
		t.Errorf("config task edit = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := f.call(http.MethodPatch, "/scheduledTasks/"+task.ID, v2Alice, `{"enabled":false}`); rec.Code != http.StatusOK {
		t.Errorf("config task enabled = %d %s, want 200", rec.Code, rec.Body)
	}
}

func TestChatV2ScheduledTaskEmptyDescriptionIsNull(t *testing.T) {
	f := newV2Scheduled(t)
	rec := f.call(http.MethodPost, "/scheduledTasks", v2Alice, strings.Replace(scheduledTaskBody, `{"name"`, `{"description":"","name"`, 1))
	if rec.Code != http.StatusCreated || decodeData[chatv2.ScheduledTask](t, rec).Description != nil {
		t.Errorf("create = %d %s, want description null", rec.Code, rec.Body)
	}
}

func TestChatV2OwnerlessTaskIsReadByTheNamespaceButChangedByNoOne(t *testing.T) {
	f := newV2Scheduled(t)
	shared := f.seedTask(nil)
	exec := f.seedExecution(shared.ID, 1000)

	for _, c := range []struct{ method, path, body string }{
		{http.MethodPatch, "/scheduledTasks/" + shared.ID, `{"name":"taken"}`},
		{http.MethodDelete, "/scheduledTasks/" + shared.ID, ""},
		{http.MethodPut, "/scheduledTasks/" + shared.ID + "/run", ""},
		{http.MethodPut, "/scheduledTasks/" + shared.ID + "/enable", ""},
		{http.MethodPut, "/scheduledTasks/" + shared.ID + "/disable", ""},
		{http.MethodDelete, "/scheduledTaskExecutions/" + exec.ID, ""},
	} {
		if rec := f.call(c.method, c.path, v2Bob, c.body); rec.Code != http.StatusNotFound {
			t.Errorf("bob %s %s = %d %s, want 404 for an ownerless task", c.method, c.path, rec.Code, rec.Body)
		}
	}

	for _, path := range []string{"/scheduledTasks/" + shared.ID, "/scheduledTaskExecutions/" + exec.ID} {
		if rec := f.call(http.MethodGet, path, v2Bob, ""); rec.Code != http.StatusOK {
			t.Errorf("bob GET %s = %d, want 200", path, rec.Code)
		}
	}
	row, err := f.repo.GetByID(context.Background(), shared.ID)
	if err != nil || row == nil || row.DeletedAt != nil || row.Name != shared.Name || !row.Enabled {
		t.Errorf("ownerless task after bob's attempts = %+v, %v, want it unchanged", row, err)
	}
	if kept, _ := f.repo.GetExecutionByID(context.Background(), exec.ID); kept == nil {
		t.Errorf("the ownerless task's run was deleted")
	}
}

func TestChatV2ScheduledTask_MachineCallersAreRefusedOnCreateUpdateRunAndEnable(t *testing.T) {
	f := newV2Scheduled(t)
	machine := rbac.SystemSubPrefix + "robot"
	owned := f.seedTask(&machine)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/scheduledTasks", scheduledTaskBody},
		{http.MethodPatch, "/scheduledTasks/" + owned.ID, `{"name":"renamed"}`},
		{http.MethodPut, "/scheduledTasks/" + owned.ID + "/run", ""},
		{http.MethodPut, "/scheduledTasks/" + owned.ID + "/enable", ""},
	} {
		rec := f.call(tc.method, tc.path, machine, tc.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), msgScheduledTasksNeedUserAccount) {
			t.Errorf("%s %s as a machine caller = %d %s, want 403 %q", tc.method, tc.path, rec.Code, rec.Body, msgScheduledTasksNeedUserAccount)
		}
	}
}

func TestChatV2ScheduledTask_ValidationAnswersCarryNoSchedulerText(t *testing.T) {
	f := newV2Scheduled(t)
	task := f.createTask(v2Alice)
	for _, tc := range []struct {
		name, method, path, body, wantDetail string
	}{
		{"create with a bad expression", http.MethodPost, "/scheduledTasks",
			badExpressionBody, "the schedule is not valid"},
		{"update with a bad expression", http.MethodPatch, "/scheduledTasks/" + task.ID,
			`{"scheduleExpression":"nope"}`, "the schedule is not valid"},
		{"update with a bad notification config", http.MethodPatch, "/scheduledTasks/" + task.ID,
			`{"notificationConfig":"not a config"}`, "notificationConfig is not valid"},
		{"preview with a bad expression", http.MethodPost, "/scheduledTasks/preview",
			`{"scheduleType":"cron","scheduleExpression":"nope"}`, "the schedule is not valid"},
	} {
		rec := f.call(tc.method, tc.path, v2Alice, tc.body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 422", tc.name, rec.Code, rec.Body)
			continue
		}
		if !strings.Contains(rec.Body.String(), tc.wantDetail) || strings.Contains(rec.Body.String(), "invalid schedule") {
			t.Errorf("%s = %s, want the fixed sentence %q and no scheduler text", tc.name, rec.Body, tc.wantDetail)
		}
	}
}

func TestChatV2ScheduledTask_OwnerMatchFoldsAsciiCaseOnly(t *testing.T) {
	f := newV2Scheduled(t)
	owner := "Maria@example.com"
	task := f.seedTask(&owner)
	for _, tc := range []struct {
		name, caller string
		want         int
	}{
		{"the same address in lower case", "maria@example.com", http.StatusOK},
		{"a different address", "maria2@example.com", http.StatusNotFound},
		{"a non-ASCII letter that only Unicode folding would match", "Marıa@example.com", http.StatusNotFound},
	} {
		if rec := f.call(http.MethodGet, "/scheduledTasks/"+task.ID, tc.caller, ""); rec.Code != tc.want {
			t.Errorf("%s: GET as %q = %d %s, want %d", tc.name, tc.caller, rec.Code, rec.Body, tc.want)
		}
	}
}
