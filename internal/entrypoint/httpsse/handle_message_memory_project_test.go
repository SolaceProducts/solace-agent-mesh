// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

const wireMemoryProjectKey = "memory_project_id"

func (f *messageOwnerFixture) withAgentMemoryFlag(t *testing.T, on bool) {
	t.Helper()
	flags := features.NewRegistry()
	if err := features.LoadFlags(flags); err != nil {
		t.Fatalf("load flags: %v", err)
	}
	flags.Register(features.Definition{Key: features.KeyAgentMemory, Default: on})
	f.core.SetServices(runtime.NewRuntime(f.brk, nil, runtime.WithLogger(slog.Default()), runtime.WithFeatureRegistry(flags)).Services())
}

func TestHandleMessage_MemoryProjectStamp(t *testing.T) {
	const forgedProject = "forged-project-id"
	cases := []struct {
		name        string
		flagOn      bool
		hasAccess   bool
		accessErr   error
		user        string
		forge       bool
		sendProject bool
		wantStamped bool
	}{
		{name: "flag off, caller can reach the project", flagOn: false, hasAccess: true, user: createOwnerBob, sendProject: true, wantStamped: false},
		{name: "flag on, caller can reach the project", flagOn: true, hasAccess: true, user: createOwnerBob, sendProject: true, wantStamped: true},
		{name: "flag on, project owner", flagOn: true, hasAccess: false, user: createOwnerAlice, sendProject: true, wantStamped: true},
		{name: "flag on, caller cannot reach the project", flagOn: true, hasAccess: false, user: createOwnerBob, sendProject: true, wantStamped: false},
		{name: "flag on, forged key with no project", flagOn: true, hasAccess: true, user: createOwnerBob, forge: true, wantStamped: false},
		{name: "flag on, forged key beside a project the caller can reach", flagOn: true, hasAccess: true, user: createOwnerBob, forge: true, sendProject: true, wantStamped: true},
		{name: "flag on, the access check fails", flagOn: true, accessErr: errors.New("sharing backend down"), user: createOwnerBob, sendProject: true, wantStamped: false},
		{name: "flag off, forged key", flagOn: false, hasAccess: true, user: createOwnerBob, forge: true, sendProject: true, wantStamped: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, q := newMessageOwnerFixture(t)
			project := f.withProjects(t, createOwnerAlice)
			f.core.SetProjectSharingService(&mockProjectSharingService{hasAccess: tc.hasAccess, viewAccessErr: tc.accessErr})
			f.withAgentMemoryFlag(t, tc.flagOn)
			extra := map[string]any{}
			if tc.sendProject {
				extra["project_id"] = project.ID
			}
			if tc.forge {
				extra[wireMemoryProjectKey] = forgedProject
			}

			rec := f.postCtx(t.Context(), messageStreamRoute, tc.user, "", extra)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST %s as %s: status = %d, body = %s", messageStreamRoute, tc.user, rec.Code, rec.Body.String())
			}
			published := publishedTask(t, f.brk, q, 2*time.Second)
			if published == nil {
				t.Fatal("no task was published to the agent")
			}
			var env struct {
				Params struct {
					Message struct {
						Metadata map[string]any `json:"metadata"`
					} `json:"message"`
				} `json:"params"`
			}
			if err := json.Unmarshal(published.Payload, &env); err != nil {
				t.Fatalf("decode published request %s: %v", published.Payload, err)
			}
			got, stamped := env.Params.Message.Metadata[wireMemoryProjectKey]
			switch {
			case tc.wantStamped && got != project.ID:
				t.Errorf("metadata.%s = %v, want the project %q", wireMemoryProjectKey, got, project.ID)
			case !tc.wantStamped && stamped:
				t.Errorf("metadata.%s = %v, want it absent", wireMemoryProjectKey, got)
			}
		})
	}
}
