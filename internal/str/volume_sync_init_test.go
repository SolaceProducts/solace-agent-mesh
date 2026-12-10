// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/trust"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
	samtoolsdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func TestToolInits_AdvertiseVolumeSyncOnlyWhenTheObjectStoreBackendIsUsable(t *testing.T) {
	t.Parallel()
	store := objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient()))
	for _, tc := range []struct {
		name      string
		mode      string
		freshProc string
		volumes   ObjectVolumes
		probeErr  error
		want      string
	}{
		{
			name:    "single-user direct mode advertises volume sync",
			mode:    "direct",
			volumes: ObjectVolumes{Store: store, SingleUser: true},
			want:    "1",
		},
		{
			name:      "multi-user bwrap with fresh proc advertises volume sync",
			mode:      "bwrap",
			freshProc: freshProcAlways,
			volumes:   ObjectVolumes{Store: store},
			want:      "1",
		},
		{
			name:      "multi-user bwrap without fresh proc omits volume sync",
			mode:      "bwrap",
			freshProc: freshProcNever,
			volumes:   ObjectVolumes{Store: store},
		},
		{
			name:    "multi-user direct mode omits volume sync",
			mode:    "direct",
			volumes: ObjectVolumes{Store: store},
		},
		{
			name:    "multi-user prlimit-only mode omits volume sync",
			mode:    "prlimit-only",
			volumes: ObjectVolumes{Store: store},
		},
		{
			name:    "object store backend turned off at startup",
			volumes: ObjectVolumes{Unavailable: "the artifact store does not honour conditional writes"},
		},
		{
			name:      "feature off omits volume sync even under bwrap",
			mode:      "bwrap",
			freshProc: freshProcAlways,
			volumes:   ObjectVolumes{Unavailable: "the volumes feature is off", Disabled: true},
		},
		{
			name:     "open object store rejected by the conditional write probe",
			mode:     "direct",
			volumes:  ObjectVolumes{Store: store, SingleUser: true},
			probeErr: objectstore.ErrConditionalWriteUnsupported,
		},
		{
			name: "no object store backend configured",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newTestBroker(t)
			volumes := tc.volumes
			if tc.probeErr != nil {
				volumes.Probe = NewVolumeStoreProbe(func(context.Context) error {
					return tc.probeErr
				}, testLogger(), nil)
			}
			w := NewWorker(&testServices{brk: brk}, WorkerConfig{
				WorkerID:      "test-worker",
				Namespace:     "test-ns",
				ManifestPaths: []string{writeTestManifest(t)},
				Sandbox:       SandboxConfig{Mode: tc.mode, FreshProc: tc.freshProc},
				ObjectVolumes: volumes,
			})
			ctx := t.Context()
			if err := w.Init(ctx, nil); err != nil {
				t.Fatalf("Init: %v", err)
			}

			broadcasts := subscribedQueue(t, brk, "broadcast-q", remotetool.InitTopic("test-ns", "echo_tool"))
			w.publishToolInits(ctx)
			if got := volumeSyncOnTheWire(t, receiveOne(t, brk, broadcasts), "params"); got != tc.want {
				t.Errorf("broadcast volume_sync = %q, want %q", got, tc.want)
			}

			replyTopic := "test-ns/reply/init-request/volume-sync"
			replies := subscribedQueue(t, brk, "reply-q", replyTopic)
			payload, err := json.Marshal(a2a.NewRequest("init-req-1", remotetool.MethodInitRequest, remotetool.InitRequestParams{ToolName: "echo_tool"}))
			if err != nil {
				t.Fatalf("marshal init_request: %v", err)
			}
			msg := broker.NewDeliveredMessage("msg-1", "test-ns/a2a/v1/sam_remote_tool/init_request/echo_tool", payload, func() {}, nil)
			msg.UserProperties = map[string]string{remotetool.PropReplyTo: replyTopic, remotetool.PropClientID: "test-agent"}
			w.handleInitRequest(ctx, msg)
			if got := volumeSyncOnTheWire(t, receiveOne(t, brk, replies), "result"); got != tc.want {
				t.Errorf("init_request reply volume_sync = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPublishToolInits_AdvertisesVolumeSyncAfterAnUnavailableStoreRecovers(t *testing.T) {
	t.Parallel()
	strPythonVersion()
	synctest.Test(t, func(t *testing.T) {
		brk := newTestBroker(t)
		objects := objectstore.NewStore(objectstore.NewMemoryClient())
		available := false
		probe := NewVolumeStoreProbe(func(ctx context.Context) error {
			if !available {
				return errors.New("transient backend error")
			}
			return objects.ProbeConditionalWrite(ctx)
		}, testLogger(), nil)
		w := NewWorker(&testServices{brk: brk}, WorkerConfig{
			Namespace:     "test-ns",
			Sandbox:       SandboxConfig{Mode: "direct"},
			ObjectVolumes: ObjectVolumes{Store: objectvol.New(objects), Probe: probe, SingleUser: true},
		})
		w.manifest = NewManifest("", w.logger)
		w.manifest.Register("echo_tool", &ManifestEntry{ToolName: "echo_tool", Instructions: "Echo the input."})
		broadcasts := subscribedQueue(t, brk, "broadcast-q", remotetool.InitTopic("test-ns", "echo_tool"))
		ctx := t.Context()
		probe.Check(ctx)

		w.publishToolInits(ctx)
		if got := volumeSyncOnTheWire(t, receiveOne(t, brk, broadcasts), "params"); got != "" {
			t.Errorf("publishToolInits() during the outage sent volume_sync = %q, want the field absent", got)
		}

		available = true
		<-time.After(volumeProbeRetry)
		w.publishToolInits(ctx)
		if got := volumeSyncOnTheWire(t, receiveOne(t, brk, broadcasts), "params"); got != "1" {
			t.Errorf("publishToolInits() after recovery sent volume_sync = %q, want 1", got)
		}
	})
}

func TestPublishToolInits_AdvertisesAToolWithVolumeParamsAndNoSchema(t *testing.T) {
	t.Parallel()
	brk := newTestBroker(t)
	w := NewWorker(&testServices{brk: brk}, WorkerConfig{
		Namespace:     "test-ns",
		Sandbox:       SandboxConfig{Mode: "direct"},
		ObjectVolumes: ObjectVolumes{Store: objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient())), SingleUser: true},
	})
	w.manifest = NewManifest("", w.logger)
	w.manifest.Register("pkg__writer", &ManifestEntry{
		ToolName:     "pkg__writer",
		VolumeParams: []VolumeParam{{Name: "workspace", Mode: "readwrite", MountPath: "/workspace"}},
	})
	w.packageProcessor = NewPackageProcessor(t.TempDir(), w.logger)
	w.packageProcessor.toolCache["pkg"] = []processedTool{{name: "writer"}}
	w.packageProcessor.rememberToolOwners()
	broadcasts := subscribedQueue(t, brk, "broadcast-q", remotetool.InitTopic("test-ns", "pkg__writer"))

	w.publishToolInits(t.Context())
	var broadcast struct {
		Params remotetool.InitParams `json:"params"`
	}
	if err := json.Unmarshal(receiveOne(t, brk, broadcasts), &broadcast); err != nil {
		t.Fatalf("decode broadcast: %v", err)
	}
	if got := broadcast.Params.VolumeSync; got != remotetool.VolumeSyncVersion {
		t.Errorf("publishToolInits() sent VolumeSync = %d, want %d", got, remotetool.VolumeSyncVersion)
	}
	if got, want := broadcast.Params.PackageToolNames, []string{"writer"}; !slices.Equal(got, want) {
		t.Errorf("publishToolInits() sent PackageToolNames = %v, want %v", got, want)
	}
}

func TestPublishToolInits_BroadcastsAToolWithNothingToAnnounceOnlyWhileObjectVolumesAreConfigured(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		volumes ObjectVolumes
		want    string
	}{
		{
			name:    "object volumes configured",
			volumes: ObjectVolumes{Store: objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient()))},
			want:    "bare_tool",
		},
		{
			name: "no object volumes",
			want: "marker",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newTestBroker(t)
			w := NewWorker(&testServices{brk: brk}, WorkerConfig{
				Namespace:     "test-ns",
				Sandbox:       SandboxConfig{Mode: "direct"},
				ObjectVolumes: tc.volumes,
			})
			w.manifest = NewManifest("", w.logger)
			w.manifest.Register("bare_tool", &ManifestEntry{ToolName: "bare_tool"})
			topic := remotetool.InitTopic("test-ns", "bare_tool")
			broadcasts := subscribedQueue(t, brk, "broadcast-q", topic)

			w.publishToolInits(t.Context())
			marker, err := json.Marshal(a2a.NewRequest("", remotetool.MethodInit, remotetool.InitParams{ToolName: "marker"}))
			if err != nil {
				t.Fatalf("marshal marker: %v", err)
			}
			if err := brk.Publish(t.Context(), topic, &broker.Message{Payload: marker}); err != nil {
				t.Fatalf("publish marker: %v", err)
			}
			var first struct {
				Params remotetool.InitParams `json:"params"`
			}
			if err := json.Unmarshal(receiveOne(t, brk, broadcasts), &first); err != nil {
				t.Fatalf("decode first init: %v", err)
			}
			if got := first.Params.ToolName; got != tc.want {
				t.Errorf("publishToolInits() first init on %s names %q, want %q", topic, got, tc.want)
			}
		})
	}
}

func TestToolInits_AdvertiseVolumeSyncOnlyForToolsWhosePathRestoresAndSaves(t *testing.T) {
	t.Parallel()
	inProcess := samtoolsdk.NewTool("inproc_tool", "d", func(context.Context, struct{}, *samtoolsdk.ToolContext) (*samtoolsdk.Result, error) {
		return &samtoolsdk.Result{}, nil
	})
	for _, tc := range []struct {
		name  string
		mode  string
		entry *ManifestEntry
		want  int
	}{
		{name: "subprocess tool", mode: "direct", entry: &ManifestEntry{ToolName: "sub_tool", Executable: "/bin/echo"}, want: remotetool.VolumeSyncVersion},
		{name: "in-process tool", mode: "direct", entry: &ManifestEntry{ToolName: "inproc_tool", inProcess: inProcess}},
		{name: "builtin skill tool", mode: "direct", entry: &ManifestEntry{ToolName: "builtin_tool", IsBuiltin: true}},
		{name: "subprocess tool run as a kubernetes job", mode: sandboxModeKubernetesJob, entry: &ManifestEntry{ToolName: "sub_tool", Executable: "/bin/echo"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := NewWorker(&testServices{logger: testLogger()}, WorkerConfig{
				Sandbox:       SandboxConfig{Mode: tc.mode},
				ObjectVolumes: ObjectVolumes{Store: objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient())), SingleUser: true},
			})
			if got := w.toolInitParams(tc.entry, nil).VolumeSync; got != tc.want {
				t.Errorf("toolInitParams(%s).VolumeSync = %d, want %d", tc.entry.ToolName, got, tc.want)
			}
		})
	}
}

func TestHandleInvocationOnlyRequiresVolumeSyncForObjectStoreCalls(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		inProcess bool
		legacy    bool
	}{
		{name: "in-process tool", inProcess: true},
		{name: "builtin skill tool"},
		{name: "directory store in-process tool", inProcess: true, legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newTestBroker(t)
			var objects ObjectVolumes
			var directory volume.Service
			if tc.legacy {
				root := t.TempDir()
				if err := os.MkdirAll(filepath.Join(root, "vol-1", "data"), 0o755); err != nil {
					t.Fatalf("create directory volume: %v", err)
				}
				store, err := volume.NewDirectoryStore(root, testLogger())
				if err != nil {
					t.Fatalf("NewDirectoryStore: %v", err)
				}
				directory = store
			} else {
				objects.Store = objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient()))
			}
			w := NewWorker(&testServices{brk: brk}, WorkerConfig{
				WorkerID:      "test-worker",
				Namespace:     "test-ns",
				ManifestPaths: []string{writeTestManifest(t)},
				Sandbox:       SandboxConfig{Mode: "direct"},
				ObjectVolumes: objects,
				VolumeService: directory,
			})
			ctx := t.Context()
			if err := w.Init(ctx, nil); err != nil {
				t.Fatalf("Init: %v", err)
			}
			w.runner.volumesOff = false
			var ran atomic.Bool
			entry := &ManifestEntry{ToolName: "unsynced_tool", IsBuiltin: !tc.inProcess}
			if tc.inProcess {
				entry.inProcess = samtoolsdk.NewTool("unsynced_tool", "d",
					func(context.Context, struct{}, *samtoolsdk.ToolContext) (*samtoolsdk.Result, error) {
						ran.Store(true)
						return samtoolsdk.OK("ran"), nil
					})
			}
			w.manifest.Register(entry.ToolName, entry)

			replyTopic := "test-ns/reply/invoke/unsynced"
			replies := subscribedQueue(t, brk, "invoke-reply-q", replyTopic)
			payload, err := json.Marshal(a2a.NewRequest("invoke-1", remotetool.MethodInvoke, remotetool.InvokeParams{
				ToolName:       entry.ToolName,
				TaskID:         "task-1",
				UserID:         "test-user",
				ToolCallID:     "call-1",
				VolumeBindings: []remotetool.VolumeBinding{{VolumeID: "vol-1", MountPath: "/workspace"}},
			}))
			if err != nil {
				t.Fatalf("marshal invoke: %v", err)
			}
			msg := broker.NewDeliveredMessage("invoke-msg", remotetool.InvokeTopic("test-ns", entry.ToolName), payload, func() {}, nil)
			msg.UserProperties = map[string]string{remotetool.PropReplyTo: replyTopic, remotetool.PropClientID: "test-agent", remotetool.PropUserID: "test-user"}
			w.handleInvocation(ctx, msg, entry)

			var reply struct {
				Error *remotetool.InvokeError `json:"error"`
			}
			raw := receiveOne(t, brk, replies)
			if err := json.Unmarshal(raw, &reply); err != nil {
				t.Fatalf("decode reply %s: %v", raw, err)
			}
			if tc.legacy {
				if reply.Error != nil || !ran.Load() {
					t.Fatalf("invoke error = %v, tool ran = %t, want success", reply.Error, ran.Load())
				}
				return
			}
			if reply.Error == nil || reply.Error.Code != remotetool.ErrVolumeError {
				t.Errorf("reply error = %+v, want code %s", reply.Error, remotetool.ErrVolumeError)
			} else if want := "tool \"unsynced_tool\" runs on a path of this tool runtime that cannot restore or save a volume, so the call was refused before the tool ran"; reply.Error.Message != want {
				t.Errorf("reply error message = %q, want %q", reply.Error.Message, want)
			}
			if ran.Load() {
				t.Error("the in-process tool ran although its call was refused")
			}
		})
	}
}

func TestHandleInvocationChecksVolumeUserBeforeDispatch(t *testing.T) {
	t.Parallel()
	const subject = "verified-volume-user"
	tests := []struct {
		name        string
		userID      string
		wantCode    remotetool.ErrorCode
		wantMessage string
		wantPassed  bool
	}{
		{name: "different user", userID: "other-volume-user", wantCode: remotetool.ErrAuthenticationFailed,
			wantMessage: "a volume-bound invocation must name the authenticated user"},
		{name: "missing user", wantCode: remotetool.ErrAuthenticationFailed,
			wantMessage: "a volume-bound invocation must name the authenticated user"},
		{name: "verified user reaches the sandbox", userID: subject, wantCode: remotetool.ErrVolumeError,
			wantMessage: "this tool runtime has no volume store configured, so it cannot run a call bound to a volume", wantPassed: true},
		{name: "case variant reaches the sandbox", userID: "VERIFIED-VOLUME-USER", wantCode: remotetool.ErrVolumeError,
			wantMessage: "this tool runtime has no volume store configured, so it cannot run a call bound to a volume", wantPassed: true},
	}
	keys, err := trust.NewKeyManager("test-gw")
	if err != nil {
		t.Fatalf("NewKeyManager: %v", err)
	}
	now := time.Now()
	registry := trust.NewRegistry()
	registry.AddOrUpdate(&trust.TrustCard{
		ComponentType: "gateway", ComponentID: "test-gw", Namespace: "test-ns",
		JWKS: keys.JWKS(), IssuedAt: now.UnixMilli(), ExpiresAt: now.Add(time.Hour).UnixMilli(), Version: "1.0",
	})
	params := objectVolumeParams(false)
	token, err := trust.NewSigner(keys, "test-gw", time.Hour, time.Hour).Sign(trust.SignClaims{Subject: subject, TaskID: params.TaskID})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newTestBroker(t)
			w := NewWorker(&testServices{brk: brk, authenticator: trust.NewVerifier(registry, 0, testLogger())}, WorkerConfig{
				WorkerID:      "test-worker",
				Namespace:     "test-ns",
				ManifestPaths: []string{writeTestManifest(t)},
				Sandbox:       SandboxConfig{Mode: "direct", WorkBaseDir: t.TempDir()},
			})
			ctx := t.Context()
			if err := w.Init(ctx, nil); err != nil {
				t.Fatalf("Init: %v", err)
			}
			w.runner.volumesOff = false
			invoke := *params
			invoke.ToolName = "echo_tool"
			invoke.UserID = tc.userID
			entry := minimalEntry("/bin/echo")
			entry.ToolName = invoke.ToolName
			payload, err := json.Marshal(a2a.NewRequest("invoke-1", remotetool.MethodInvoke, invoke))
			if err != nil {
				t.Fatalf("marshal invoke: %v", err)
			}
			replyTopic := "test-ns/reply/invoke/volume-user"
			replies := subscribedQueue(t, brk, "invoke-reply-q", replyTopic)
			msg := broker.NewDeliveredMessage("invoke-msg", remotetool.InvokeTopic("test-ns", entry.ToolName), payload, func() {}, nil)
			properties := remotetool.UserProperties{ReplyTo: replyTopic, AuthToken: token, UserID: subject}
			msg.UserProperties = properties.Encode()

			passed := false
			w.handleInvocationThen(ctx, msg, entry, func() { passed = true })

			code, message := parseErrorResponse(t, receiveOne(t, brk, replies))
			if code != tc.wantCode || message != tc.wantMessage || passed != tc.wantPassed {
				t.Errorf("invoke error = %s %q with dispatch reached %t, want %s %q with dispatch reached %t",
					code, message, passed, tc.wantCode, tc.wantMessage, tc.wantPassed)
			}
		})
	}
}

func subscribedQueue(t *testing.T, brk broker.Broker, name, topic string) broker.Queue {
	t.Helper()
	queue, err := brk.CreateQueue(name, broker.QueueOptions{Named: true})
	if err != nil {
		t.Fatalf("CreateQueue %s: %v", name, err)
	}
	if err := brk.Subscribe(queue, topic); err != nil {
		t.Fatalf("Subscribe %s: %v", topic, err)
	}
	return queue
}

func receiveOne(t *testing.T, brk broker.Broker, queue broker.Queue) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	msg, err := brk.Receive(ctx, queue)
	if err != nil || msg == nil {
		t.Fatalf("no message on %s: msg %v, err %v", queue.Name(), msg, err)
	}
	msg.Ack()
	return msg.Payload
}

func volumeSyncOnTheWire(t *testing.T, payload []byte, member string) string {
	t.Helper()
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("decode envelope %s: %v", payload, err)
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(envelope[member], &params); err != nil {
		t.Fatalf("decode %s of %s: %v", member, payload, err)
	}
	return string(params["volume_sync"])
}
