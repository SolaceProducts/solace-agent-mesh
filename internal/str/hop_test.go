// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const (
	hopTestQueue    = "test-ns/q/str/test-worker"
	hopTestReplyTo  = "test-ns/reply/hop"
	hopQuietPeriod  = 300 * time.Millisecond
	hopReplyTimeout = 5 * time.Second

	hopInvokeTopicPrefix = "test-ns/a2a/v1/sam_remote_tool/invoke/"
	hopInitTopicPrefix   = "test-ns/a2a/v1/sam_remote_tool/init_request/"
)

var (
	hopLateToolCall = hopInvokeCall("late_tool", "")
	hopEchoToolCall = hopInvokeCall("echo_tool", "")
)

func hopInvokeCall(tool, extraParams string) string {
	return `{"jsonrpc":"2.0","id":"req-1","method":"sam_remote_tool/invoke","params":{"tool_name":"` + tool + `","task_id":"task-1"` + extraParams + `}}`
}

func startHopWorker(t *testing.T, brk broker.Broker, cfg WorkerConfig) *Worker {
	t.Helper()
	w := NewWorker(&testServices{brk: brk}, cfg)
	ctx := context.WithoutCancel(t.Context())
	if err := w.Init(ctx, nil); err != nil {
		t.Fatalf("Init(worker %q): %v", cfg.WorkerID, err)
	}
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start(worker %q): %v", cfg.WorkerID, err)
	}
	t.Cleanup(func() { _ = w.Stop(ctx) })
	return w
}

func hopWorkerConfig(t *testing.T) WorkerConfig {
	t.Helper()
	return WorkerConfig{
		WorkerID:      "test-worker",
		Namespace:     "test-ns",
		ManifestPaths: []string{writeTestManifest(t)},
		Sandbox:       SandboxConfig{Mode: "direct"},
	}
}

func hopTap(t *testing.T, brk broker.Broker, name, topic string) broker.Queue {
	t.Helper()
	q, err := brk.CreateQueue(name, broker.QueueOptions{Named: true})
	if err != nil {
		t.Fatalf("CreateQueue(%q): %v", name, err)
	}
	if err := brk.Subscribe(q, topic); err != nil {
		t.Fatalf("Subscribe(%q, %q): %v", name, topic, err)
	}
	return q
}

func hopDrain(t *testing.T, brk broker.Broker, q broker.Queue, firstWait time.Duration) []*broker.Message {
	t.Helper()
	var got []*broker.Message
	wait := firstWait
	for {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), wait)
		msg, err := brk.Receive(ctx, q)
		cancel()
		if err != nil || msg == nil {
			return got
		}
		msg.Ack()
		got = append(got, msg)
		wait = hopQuietPeriod
	}
}

func hopReceive(t *testing.T, brk broker.Broker, q broker.Queue, want int) []*broker.Message {
	t.Helper()
	var got []*broker.Message
	for len(got) < want {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), hopReplyTimeout)
		msg, err := brk.Receive(ctx, q)
		cancel()
		if err != nil || msg == nil {
			return got
		}
		msg.Ack()
		got = append(got, msg)
	}
	return append(got, hopDrain(t, brk, q, hopQuietPeriod)...)
}

func passedOnCopies(t *testing.T, tapped []*broker.Message, callProps map[string]string) []*broker.Message {
	t.Helper()
	copies := make([]*broker.Message, 0, len(tapped))
	calls := 0
	for _, m := range tapped {
		if maps.Equal(m.UserProperties, callProps) {
			calls++
			continue
		}
		copies = append(copies, m)
	}
	if calls != 1 {
		t.Fatalf("tap saw the published call %d times among %d messages, want once", calls, len(tapped))
	}
	return copies
}

func firstHopCopy(t *testing.T, copies []*broker.Message) *broker.Message {
	t.Helper()
	for _, m := range copies {
		if m.UserProperties["strHopCount"] == "1" {
			return m
		}
	}
	t.Fatalf("none of the %d copies is on its first hop", len(copies))
	return nil
}

func hopCountsOf(copies []*broker.Message) []string {
	counts := make([]string, 0, len(copies))
	for _, m := range copies {
		counts = append(counts, m.UserProperties["strHopCount"])
	}
	slices.SortStableFunc(counts, func(a, b string) int {
		x, _ := strconv.Atoi(a)
		y, _ := strconv.Atoi(b)
		return x - y
	})
	return counts
}

func hopErrorCodes(t *testing.T, replies []*broker.Message) []remotetool.ErrorCode {
	t.Helper()
	codes := make([]remotetool.ErrorCode, 0, len(replies))
	for _, r := range replies {
		code, _ := parseErrorResponse(t, r.Payload)
		codes = append(codes, code)
	}
	return codes
}

var hopCountsOneToFifty = hopCountsUpTo(50)

const stubToolRanWithoutAResult = remotetool.ErrExecutionError

func hopCountsUpTo(last int) []string {
	counts := make([]string, 0, last)
	for n := 1; n <= last; n++ {
		counts = append(counts, strconv.Itoa(n))
	}
	return counts
}

func TestDispatchPassesOnACallItCannotServe(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		tool       string
		unservable []string
		state      string
		payload    string
		props      map[string]string
		wantCodes  []remotetool.ErrorCode
		wantHops   []string
	}{
		{
			name:      "tool the platform names gone is answered not available without a copy",
			tool:      "weather__radar",
			state:     `{"toolsets":[{"name":"weather","uploadNumber":2,"contentHash":"h2"}],"skills":[],"goneTools":["weather__radar"]}`,
			payload:   hopInvokeCall("weather__radar", ""),
			props:     map[string]string{"replyTo": hopTestReplyTo},
			wantCodes: []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:  []string{},
		},
		{
			name:      "tool of a toolset failed for every STR is answered not available without a copy",
			tool:      "weather__forecast",
			state:     `{"toolsets":[{"name":"weather","uploadNumber":2,"contentHash":"h2","failed":true}],"skills":[],"goneTools":[]}`,
			payload:   hopInvokeCall("weather__forecast", ""),
			props:     map[string]string{"replyTo": hopTestReplyTo},
			wantCodes: []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:  []string{},
		},
		{
			name:      "tool of a toolset whose name holds the separator, failed for every STR, is answered not available without a copy",
			tool:      "a__b__forecast",
			state:     `{"toolsets":[{"name":"a__b","uploadNumber":2,"contentHash":"h2","failed":true}],"skills":[],"goneTools":[]}`,
			payload:   hopInvokeCall("a__b__forecast", ""),
			props:     map[string]string{"replyTo": hopTestReplyTo},
			wantCodes: []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:  []string{},
		},
		{
			name:      "tool not in the manifest is passed on 50 times then answered not available",
			tool:      "late_tool",
			payload:   hopLateToolCall,
			props:     map[string]string{"replyTo": hopTestReplyTo},
			wantCodes: []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:  hopCountsOneToFifty,
		},
		{
			name:       "unservable tool is passed on 50 times then answered not available",
			tool:       "echo_tool",
			unservable: []string{"echo_tool"},
			payload:    hopEchoToolCall,
			props:      map[string]string{"replyTo": hopTestReplyTo},
			wantCodes:  []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:   hopCountsOneToFifty,
		},
		{
			name:      "connector tool whose binary this STR does not have is passed on 50 times then answered not available",
			tool:      "mydb_query_ab12",
			payload:   hopInvokeCall("mydb_query_ab12", `,"tool_config":{"_str_binary":"sql_query_binary"}`),
			props:     map[string]string{"replyTo": hopTestReplyTo},
			wantCodes: []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:  hopCountsOneToFifty,
		},
		{
			name:      "call on its forty-ninth hop is passed on once more",
			tool:      "late_tool",
			payload:   hopLateToolCall,
			props:     map[string]string{"replyTo": hopTestReplyTo, "strHopCount": "49", "strHopQueue": hopTestQueue},
			wantCodes: []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:  []string{"50"},
		},
		{
			name:      "call on its fiftieth hop is answered without another copy",
			tool:      "late_tool",
			payload:   hopLateToolCall,
			props:     map[string]string{"replyTo": hopTestReplyTo, "strHopCount": "50", "strHopQueue": hopTestQueue},
			wantCodes: []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:  []string{},
		},
		{
			name:      "call past its deadline is dropped without an answer or a copy",
			tool:      "late_tool",
			payload:   hopLateToolCall,
			props:     map[string]string{"replyTo": hopTestReplyTo, "deadlineUnixMs": "1000"},
			wantCodes: []remotetool.ErrorCode{},
			wantHops:  []string{},
		},
		{
			name:      "copy passed on by an STR of another queue is dropped even for a tool this STR has",
			tool:      "echo_tool",
			payload:   hopEchoToolCall,
			props:     map[string]string{"replyTo": hopTestReplyTo, "strHopCount": "1", "strHopQueue": "test-ns/q/str/other-class"},
			wantCodes: []remotetool.ErrorCode{},
			wantHops:  []string{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newTestBroker(t)
			w := startHopWorker(t, brk, hopWorkerConfig(t))
			for _, name := range tc.unservable {
				w.manifest.MarkUnservable(name, "executable not found or not executable")
			}
			if tc.state != "" {
				answerWhileTheWorkerAsks(t, w, tc.state)
				w.releaseGoneTools()
			}
			topic := hopInvokeTopicPrefix + tc.tool
			if err := brk.Subscribe(w.queue, topic); err != nil {
				t.Fatalf("Subscribe(%q, %q): %v", hopTestQueue, topic, err)
			}
			tap := hopTap(t, brk, "hop-tap", topic)
			replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

			if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
				Payload: []byte(tc.payload), UserProperties: tc.props, CorrelationID: "req-1",
			}); err != nil {
				t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
			}

			tapped := hopReceive(t, brk, tap, 1+len(tc.wantHops))
			replies := hopReceive(t, brk, replyQ, len(tc.wantCodes))
			copies := passedOnCopies(t, tapped, tc.props)
			if diff := cmp.Diff(tc.wantCodes, hopErrorCodes(t, replies)); diff != "" {
				t.Errorf("answers to a call for %q mismatch (-want +got):\n%s", tc.tool, diff)
			}
			if diff := cmp.Diff(tc.wantHops, hopCountsOf(copies)); diff != "" {
				t.Errorf("hop counts of the copies of a call for %q mismatch (-want +got):\n%s", tc.tool, diff)
			}
		})
	}
}

func TestDispatchServesACopyPassedOnOnItsOwnQueue(t *testing.T) {
	t.Parallel()
	brk := newTestBroker(t)
	startHopWorker(t, brk, hopWorkerConfig(t))
	replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

	topic := hopInvokeTopicPrefix + "echo_tool"
	if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
		Payload:        []byte(hopEchoToolCall),
		UserProperties: map[string]string{"replyTo": hopTestReplyTo, "strHopCount": "4", "strHopQueue": hopTestQueue},
		CorrelationID:  "req-1",
	}); err != nil {
		t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
	}

	replies := hopReceive(t, brk, replyQ, 1)
	if len(replies) != 1 {
		t.Fatalf("answers to a copy passed on by an STR of the same queue = %d, want 1", len(replies))
	}
	if got := replies[0].CorrelationID; got != "req-1" {
		t.Errorf("answer correlation id = %q, want %q", got, "req-1")
	}
}

func TestPassedOnCopyKeepsTheCall(t *testing.T) {
	t.Parallel()
	brk := newTestBroker(t)
	w := startHopWorker(t, brk, hopWorkerConfig(t))
	topic := hopInvokeTopicPrefix + "late_tool"
	if err := brk.Subscribe(w.queue, topic); err != nil {
		t.Fatalf("Subscribe(%q, %q): %v", hopTestQueue, topic, err)
	}
	tap := hopTap(t, brk, "hop-tap", topic)
	replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

	const farDeadlineUnixMs = "4102444800000"
	callProps := map[string]string{
		"replyTo": hopTestReplyTo, "statusTo": "test-ns/status/hop", "clientId": "agent-1", "userId": "user-1",
		"authToken": "jwt-1", "traceId": "trace-1", "deadlineUnixMs": farDeadlineUnixMs,
	}
	if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
		Payload:        []byte(hopLateToolCall),
		UserProperties: callProps,
		ReplyTo:        hopTestReplyTo,
		CorrelationID:  "req-1",
	}); err != nil {
		t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
	}

	tapped := hopReceive(t, brk, tap, 51)
	hopReceive(t, brk, replyQ, 1)
	if len(tapped) < 2 {
		t.Fatalf("tap saw %d messages, want the call and its copies", len(tapped))
	}
	first := firstHopCopy(t, passedOnCopies(t, tapped, callProps))
	wantProps := map[string]string{
		"replyTo": hopTestReplyTo, "statusTo": "test-ns/status/hop", "clientId": "agent-1", "userId": "user-1",
		"authToken": "jwt-1", "traceId": "trace-1", "deadlineUnixMs": farDeadlineUnixMs,
		"strHopCount": "1", "strHopQueue": hopTestQueue,
	}
	if diff := cmp.Diff(wantProps, first.UserProperties); diff != "" {
		t.Errorf("first copy properties mismatch (-want +got):\n%s", diff)
	}
	if got := string(first.Payload); got != hopLateToolCall {
		t.Errorf("first copy payload = %s, want %s", got, hopLateToolCall)
	}
	if first.CorrelationID != "req-1" || first.ReplyTo != hopTestReplyTo {
		t.Errorf("first copy correlation id, reply-to = %q, %q, want %q, %q", first.CorrelationID, first.ReplyTo, "req-1", hopTestReplyTo)
	}
	untilDeadline := time.Until(time.UnixMilli(4102444800000))
	if first.TTL <= untilDeadline || first.TTL > untilDeadline+time.Minute {
		t.Errorf("first copy time to live = %v, want the time left to the call's deadline (just over %v)", first.TTL, untilDeadline)
	}
}

func TestPassedOnCopiesShareOneDeadlineWhenTheCallHadNone(t *testing.T) {
	t.Parallel()
	brk := newTestBroker(t)
	w := startHopWorker(t, brk, hopWorkerConfig(t))
	topic := hopInvokeTopicPrefix + "late_tool"
	if err := brk.Subscribe(w.queue, topic); err != nil {
		t.Fatalf("Subscribe(%q, %q): %v", hopTestQueue, topic, err)
	}
	tap := hopTap(t, brk, "hop-tap", topic)
	replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

	published := time.Now()
	callProps := map[string]string{"replyTo": hopTestReplyTo}
	if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
		Payload:        []byte(hopLateToolCall),
		UserProperties: callProps,
		CorrelationID:  "req-1",
	}); err != nil {
		t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
	}

	tapped := hopReceive(t, brk, tap, 51)
	hopReceive(t, brk, replyQ, 1)
	if len(tapped) != 51 {
		t.Fatalf("tap saw %d messages, want the call and 50 copies", len(tapped))
	}
	copies := passedOnCopies(t, tapped, callProps)
	deadlines := map[string]struct{}{}
	for _, m := range copies {
		deadlines[m.UserProperties["deadlineUnixMs"]] = struct{}{}
	}
	if len(deadlines) != 1 {
		t.Fatalf("copies carry %d different deadlines %v, want one set at the first hop", len(deadlines), deadlines)
	}
	first := firstHopCopy(t, copies)
	deadline, ok := remotetool.Deadline(first.UserProperties)
	if !ok {
		t.Fatalf("first copy deadline %q is not a time", first.UserProperties["deadlineUnixMs"])
	}
	const defaultToolTimeout = 300 * time.Second
	if lifetime := deadline.Sub(published); lifetime < defaultToolTimeout-time.Second || lifetime > defaultToolTimeout+time.Minute {
		t.Errorf("deadline set at the first hop is %v after the call, want about %v", lifetime, defaultToolTimeout)
	}
}

func TestSkillToolPassesOnACallForASkillItHasNotLoaded(t *testing.T) {
	t.Parallel()
	brk := newTestBroker(t)
	cfg := hopWorkerConfig(t)
	cfg.SkillsDir = t.TempDir()
	startHopWorker(t, brk, cfg)
	topic := hopInvokeTopicPrefix + "load_skill"
	tap := hopTap(t, brk, "hop-tap", topic)
	replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

	callProps := map[string]string{"replyTo": hopTestReplyTo}
	if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
		Payload:        []byte(hopInvokeCall("load_skill", `,"args":{"skill_name":"ghost"}`)),
		UserProperties: callProps,
		CorrelationID:  "req-1",
	}); err != nil {
		t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
	}

	tapped := hopReceive(t, brk, tap, 51)
	replies := hopReceive(t, brk, replyQ, 1)
	if len(replies) != 1 {
		t.Fatalf("answers to load_skill for a skill not loaded = %d, want 1", len(replies))
	}
	code, message := parseErrorResponse(t, replies[0].Payload)
	if code != remotetool.ErrToolNotAvailable || message != `skill "ghost" not found` {
		t.Errorf("answer = %q, %q, want %q, %q", code, message, remotetool.ErrToolNotAvailable, `skill "ghost" not found`)
	}
	if diff := cmp.Diff(hopCountsOneToFifty, hopCountsOf(passedOnCopies(t, tapped, callProps))); diff != "" {
		t.Errorf("hop counts of the copies mismatch (-want +got):\n%s", diff)
	}
}

func TestInitRequestForAToolNotLoadedIsPassedOnThenDropped(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		tool           string
		toolConfig     string
		listedToolsets string
	}{
		{
			name:       "tool not in the manifest",
			tool:       "late_tool",
			toolConfig: `{}`,
		},
		{
			name:           "tool of a toolset the platform lists, naming a binary this STR has",
			tool:           "reports__monthly",
			toolConfig:     `{"_str_binary":"echo_tool"}`,
			listedToolsets: `[{"name":"reports","uploadNumber":1}]`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newTestBroker(t)
			w := startHopWorker(t, brk, hopWorkerConfig(t))
			if tc.listedToolsets != "" {
				answerWhileTheWorkerAsks(t, w, `{"toolsets":`+tc.listedToolsets+`}`)
			}
			topic := hopInitTopicPrefix + tc.tool
			tap := hopTap(t, brk, "hop-tap", topic)
			replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

			callProps := map[string]string{"replyTo": hopTestReplyTo, "clientId": "agent-1"}
			if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
				Payload:        []byte(`{"jsonrpc":"2.0","id":"init-1","method":"sam_remote_tool/init_request","params":{"tool_name":"` + tc.tool + `","tool_config":` + tc.toolConfig + `}}`),
				UserProperties: callProps,
				CorrelationID:  "init-1",
			}); err != nil {
				t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
			}

			tapped := hopReceive(t, brk, tap, 51)
			replies := hopReceive(t, brk, replyQ, 0)
			if len(replies) != 0 {
				t.Errorf("answers to an init request for %q no STR can serve = %d, want none", tc.tool, len(replies))
			}
			if diff := cmp.Diff(hopCountsOneToFifty, hopCountsOf(passedOnCopies(t, tapped, callProps))); diff != "" {
				t.Errorf("hop counts of the init request copies for %q mismatch (-want +got):\n%s", tc.tool, diff)
			}
		})
	}
}

func TestConnectorCallIsServedByAnySTRThatHasItsBinary(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		tool           string
		binary         string
		classManifest  bool
		listedToolsets string
		wantCodes      []remotetool.ErrorCode
		wantHops       []string
	}{
		{
			name:      "connector name this STR never registered runs the binary the call names",
			tool:      "mydb_query_ab12",
			binary:    "echo_tool",
			wantCodes: []remotetool.ErrorCode{stubToolRanWithoutAResult},
			wantHops:  []string{},
		},
		{
			name:           "tool of a toolset the platform lists is passed on although the call names a binary this STR has",
			tool:           "reports__monthly",
			binary:         "echo_tool",
			listedToolsets: `[{"name":"reports","uploadNumber":1}]`,
			wantCodes:      []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:       hopCountsOneToFifty,
		},
		{
			name:          "connector whose binary belongs to another execution class is passed on and never runs here",
			tool:          "mydb_render_ab12",
			binary:        "beta_tool",
			classManifest: true,
			wantCodes:     []remotetool.ErrorCode{remotetool.ErrToolNotAvailable},
			wantHops:      hopCountsOneToFifty,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newTestBroker(t)
			cfg := hopWorkerConfig(t)
			if tc.classManifest {
				cfg.ManifestPaths = []string{writeClassManifest(t)}
			}
			w := startHopWorker(t, brk, cfg)
			if tc.listedToolsets != "" {
				answerWhileTheWorkerAsks(t, w, `{"toolsets":`+tc.listedToolsets+`}`)
			}
			topic := hopInvokeTopicPrefix + tc.tool
			if err := brk.Subscribe(w.queue, topic); err != nil {
				t.Fatalf("Subscribe(%q, %q): %v", hopTestQueue, topic, err)
			}
			tap := hopTap(t, brk, "hop-tap", topic)
			replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

			callProps := map[string]string{"replyTo": hopTestReplyTo}
			if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
				Payload:        []byte(hopInvokeCall(tc.tool, `,"tool_config":{"_str_binary":"`+tc.binary+`"}`)),
				UserProperties: callProps,
				CorrelationID:  "req-1",
			}); err != nil {
				t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
			}

			tapped := hopReceive(t, brk, tap, 1+len(tc.wantHops))
			replies := hopReceive(t, brk, replyQ, len(tc.wantCodes))
			copies := passedOnCopies(t, tapped, callProps)
			if diff := cmp.Diff(tc.wantCodes, hopErrorCodes(t, replies)); diff != "" {
				t.Errorf("answers to a call for %q mismatch (-want +got):\n%s", tc.tool, diff)
			}
			if diff := cmp.Diff(tc.wantHops, hopCountsOf(copies)); diff != "" {
				t.Errorf("hop counts of the copies of a call for %q mismatch (-want +got):\n%s", tc.tool, diff)
			}
		})
	}
}

type hopPublishFailingBroker struct {
	broker.Broker
	settled chan string
}

func (b *hopPublishFailingBroker) PublishGuaranteed(ctx context.Context, topic string, msg *broker.Message) error {
	if strings.HasPrefix(topic, hopInvokeTopicPrefix) && msg.UserProperties["strHopCount"] != "" {
		return errors.New("simulated publish failure")
	}
	return b.Broker.PublishGuaranteed(ctx, topic, msg)
}

func (b *hopPublishFailingBroker) Receive(ctx context.Context, q broker.Queue) (*broker.Message, error) {
	m, err := b.Broker.Receive(ctx, q)
	if m == nil || q.Name() != hopTestQueue || !strings.HasPrefix(m.Topic, hopInvokeTopicPrefix) {
		return m, err
	}
	report := func(outcome string) {
		select {
		case b.settled <- outcome:
		default:
		}
	}
	tracked := broker.NewDeliveredMessage(m.ID, m.Topic, m.Payload,
		func() { report("acknowledged"); m.Ack() },
		func() { report("left for redelivery") })
	tracked.UserProperties = m.UserProperties
	tracked.ReplyTo = m.ReplyTo
	tracked.CorrelationID = m.CorrelationID
	return tracked, err
}

func TestCallIsLeftForRedeliveryWhenTheCopyCannotBePublished(t *testing.T) {
	t.Parallel()
	brk := &hopPublishFailingBroker{Broker: newTestBroker(t), settled: make(chan string, 1)}
	w := startHopWorker(t, brk, hopWorkerConfig(t))
	topic := hopInvokeTopicPrefix + "late_tool"
	if err := brk.Subscribe(w.queue, topic); err != nil {
		t.Fatalf("Subscribe(%q, %q): %v", hopTestQueue, topic, err)
	}

	if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
		Payload:        []byte(hopLateToolCall),
		UserProperties: map[string]string{"replyTo": hopTestReplyTo},
		CorrelationID:  "req-1",
	}); err != nil {
		t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
	}

	select {
	case got := <-brk.settled:
		if got != "left for redelivery" {
			t.Errorf("call whose copy could not be published was %s, want left for redelivery", got)
		}
	case <-time.After(hopReplyTimeout):
		t.Fatal("call whose copy could not be published was neither acknowledged nor left for redelivery")
	}
}

func TestConnectorNameIsSubscribedOnlyForACallThatPassesAuthentication(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		authenticator  auth.Authenticator
		wantSubscribed bool
	}{
		{name: "call that fails authentication leaves no subscription", authenticator: &fakeAuthenticator{err: errors.New("bad token")}, wantSubscribed: false},
		{name: "call that passes authentication subscribes the connector name", authenticator: auth.NoopAuthenticator{}, wantSubscribed: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newTestBroker(t)
			cfg := hopWorkerConfig(t)
			w := NewWorker(&testServices{brk: brk, authenticator: tc.authenticator}, cfg)
			ctx := context.WithoutCancel(t.Context())
			if err := w.Init(ctx, nil); err != nil {
				t.Fatalf("Init: %v", err)
			}
			if err := w.Start(ctx); err != nil {
				t.Fatalf("Start: %v", err)
			}
			t.Cleanup(func() { _ = w.Stop(ctx) })
			const tool = "mydb_query_ab12"
			topic := hopInvokeTopicPrefix + tool
			if err := brk.Subscribe(w.queue, topic); err != nil {
				t.Fatalf("Subscribe(%q): %v", topic, err)
			}
			replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

			if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
				Payload:        []byte(hopInvokeCall(tool, `,"tool_config":{"_str_binary":"echo_tool"}`)),
				UserProperties: map[string]string{"replyTo": hopTestReplyTo},
				CorrelationID:  "req-1",
			}); err != nil {
				t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
			}
			if replies := hopDrain(t, brk, replyQ, hopReplyTimeout); len(replies) == 0 {
				t.Fatal("no answer to the connector call")
			}

			w.subsMu.Lock()
			_, subscribed := w.subscribedTools[tool]
			w.subsMu.Unlock()
			if subscribed != tc.wantSubscribed {
				t.Errorf("connector name subscribed after the call = %t, want %t", subscribed, tc.wantSubscribed)
			}
		})
	}
}

func TestCallForAToolsetNamedAfterALoadedOneIsMatchedToTheLongerName(t *testing.T) {
	t.Parallel()
	brk := newTestBroker(t)
	cfg := hopWorkerConfig(t)
	cfg.ToolsetsDir = t.TempDir()
	loadTestUpload(t, filepath.Join(cfg.ToolsetsDir, "a"), loadTestArchive(t, map[string]string{"manifest.yaml": loadTestManifestOne, "tool_one": loadTestScript}))
	w := startHopWorker(t, brk, cfg)
	if w.manifest.GetTool("a__tool_one") == nil {
		t.Fatal("toolset a is not loaded, want a__tool_one served")
	}
	answerWhileTheWorkerAsks(t, w, `{"toolsets":[{"name":"a","uploadNumber":1},{"name":"a__b","uploadNumber":2,"contentHash":"h2","failed":true}],"skills":[],"goneTools":[]}`)
	const tool = "a__b__x"
	topic := hopInvokeTopicPrefix + tool
	if err := brk.Subscribe(w.queue, topic); err != nil {
		t.Fatalf("Subscribe(%q, %q): %v", hopTestQueue, topic, err)
	}
	tap := hopTap(t, brk, "hop-tap", topic)
	replyQ := hopTap(t, brk, "hop-reply", hopTestReplyTo)

	callProps := map[string]string{"replyTo": hopTestReplyTo}
	if err := brk.PublishGuaranteed(t.Context(), topic, &broker.Message{
		Payload: []byte(hopInvokeCall(tool, "")), UserProperties: callProps, CorrelationID: "req-1",
	}); err != nil {
		t.Fatalf("PublishGuaranteed(%q): %v", topic, err)
	}

	tapped := hopReceive(t, brk, tap, 1)
	replies := hopReceive(t, brk, replyQ, 1)
	if diff := cmp.Diff([]remotetool.ErrorCode{remotetool.ErrToolNotAvailable}, hopErrorCodes(t, replies)); diff != "" {
		t.Errorf("answers to a call for %q of failed toolset a__b while a is loaded mismatch (-want +got):\n%s", tool, diff)
	}
	if diff := cmp.Diff([]string{}, hopCountsOf(passedOnCopies(t, tapped, callProps))); diff != "" {
		t.Errorf("hop counts of the copies of a call for %q mismatch (-want +got):\n%s", tool, diff)
	}
}

func TestToolOfAListedToolsetNamedAfterADelegatedOneIsNotLeftToTheOtherSTR(t *testing.T) {
	t.Parallel()
	w := stateTestWorker(t, newFlakyBroker(t))
	w.packageProcessor = NewPackageProcessor(t.TempDir(), discardLogger())
	w.packageProcessor.setDelegated("a", true)
	w.handlePlatformState(answerLatestAsk(t, w, `{"toolsets":[{"name":"a","uploadNumber":1},{"name":"a__b","uploadNumber":2,"contentHash":"h2"}],"skills":[],"goneTools":[]}`))

	got := map[string]bool{"a__tool": w.servedByAnotherSTR("a__tool"), "a__b__x": w.servedByAnotherSTR("a__b__x")}
	if diff := cmp.Diff(map[string]bool{"a__tool": true, "a__b__x": false}, got); diff != "" {
		t.Errorf("tools left to the STR serving delegated toolset a mismatch (-want +got):\n%s", diff)
	}
}
