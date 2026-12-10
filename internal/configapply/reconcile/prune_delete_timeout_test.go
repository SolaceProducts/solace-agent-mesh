// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package reconcile

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/target"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apiv2"
)

const idThatNeedsEscaping = "a/b c"

var errDeleteOnGeneralClient = errors.New("an undeploying delete went through the general client")

type refuseDeletes struct{ next http.RoundTripper }

func (t refuseDeletes) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodDelete {
		return nil, errDeleteOnGeneralClient
	}
	return t.next.RoundTrip(r)
}

type countDeletes struct {
	next    http.RoundTripper
	deletes atomic.Int32
}

func (t *countDeletes) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodDelete {
		t.deletes.Add(1)
	}
	return t.next.RoundTrip(r)
}

type pruneDeletePlatform struct {
	client     *Client
	deployHTTP *countDeletes

	mu      sync.Mutex
	deleted []string
}

func (p *pruneDeletePlatform) deletedPaths() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.deleted)
}

func newPruneDeletePlatform(t *testing.T, deleteStatus int) *pruneDeletePlatform {
	t.Helper()
	p := &pruneDeletePlatform{}
	srv := httptest.NewServer(servedOnV2(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/dependents"):
			writeV2Page(w, []apiv2.ModelDependent{})
		case r.Method == http.MethodDelete:
			p.mu.Lock()
			p.deleted = append(p.deleted, r.URL.EscapedPath())
			p.mu.Unlock()
			w.WriteHeader(deleteStatus)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(target.Resolved{URL: srv.URL})
	general := *c.http
	general.Transport = refuseDeletes{next: http.DefaultTransport}
	c.http = &general
	deploy := *c.deployHTTP
	p.deployHTTP = &countDeletes{next: http.DefaultTransport}
	deploy.Transport = p.deployHTTP
	c.deployHTTP = &deploy
	p.client = c
	return p
}

func pruneOne(ctx context.Context, c *Client, kind, id string) (bool, error) {
	prune := ApplyOptions{Prune: true}
	var deleted int
	var failures []error
	switch kind {
	case "workflow":
		out := applyWorkflows(ctx, c, &workflowKindPlan{Deletes: []workflowOp{{Name: "wf", ID: id}}}, prune)
		deleted = len(out.Deleted)
		for _, f := range out.Failures {
			failures = append(failures, f.Err)
		}
	case "agent":
		out := applyAgents(ctx, c, &agentKindPlan{Deletes: []agentOp{{Name: "ag", ID: id}}}, prune)
		deleted = len(out.Deleted)
		for _, f := range out.Failures {
			failures = append(failures, f.Err)
		}
	case "link agent":
		out := applyLinkAgentDeletes(ctx, c, &linkAgentKindPlan{Deletes: []linkAgentOp{{Name: "la", ID: id}}}, prune)
		deleted = len(out.Deleted)
		for _, f := range out.Failures {
			failures = append(failures, f.Err)
		}
	case "entrypoint":
		out := &gatewayKindOutcome{}
		applyGatewayDeletes(ctx, c, &gatewayKindPlan{Deletes: []gatewayOp{{Name: "ep", ID: id}}}, prune, out)
		deleted = len(out.Deleted)
		for _, f := range out.Failures {
			failures = append(failures, f.Err)
		}
	case "model":
		err := deleteUnusedModel(ctx, c, modelOp{Name: "m", ID: id})
		return err == nil, err
	}
	if len(failures) > 0 {
		if failures[0] == nil {
			return false, errors.New("a failure was recorded without an error")
		}
		return false, failures[0]
	}
	return deleted == 1, nil
}

var undeployingDeletes = []struct {
	kind     string
	wantPath string
}{
	{"workflow", "/api/v2/platform/workflows/a%2Fb%20c"},
	{"agent", "/api/v2/platform/agents/a%2Fb%20c"},
	{"link agent", "/api/v2/platform/linkAgents/a%2Fb%20c"},
	{"entrypoint", "/api/v2/platform/entrypoints/a%2Fb%20c"},
	{"model", "/api/v2/platform/models/a%2Fb%20c"},
}

func TestPrune_DeletesThatUndeployFirstGoThroughTheDeployClient(t *testing.T) {
	t.Parallel()
	for _, tc := range undeployingDeletes {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			p := newPruneDeletePlatform(t, http.StatusNoContent)

			deleted, err := pruneOne(t.Context(), p.client, tc.kind, idThatNeedsEscaping)

			if err != nil || !deleted {
				t.Fatalf("pruneOne(%q, %q) = deleted %v, err %v; want deleted, no error", tc.kind, idThatNeedsEscaping, deleted, err)
			}
			if got := p.deletedPaths(); !slices.Equal(got, []string{tc.wantPath}) {
				t.Errorf("pruneOne(%q, %q) deleted paths %q, want [%q]", tc.kind, idThatNeedsEscaping, got, tc.wantPath)
			}
			if got := p.deployHTTP.deletes.Load(); got != 1 {
				t.Errorf("pruneOne(%q, %q) sent %d deletes through the deploy client, want 1", tc.kind, idThatNeedsEscaping, got)
			}
		})
	}
}

func TestPrune_AnUndeployingDeleteThePlatformRefusesIsReportedFailed(t *testing.T) {
	t.Parallel()
	for _, tc := range undeployingDeletes {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			p := newPruneDeletePlatform(t, http.StatusConflict)

			deleted, err := pruneOne(t.Context(), p.client, tc.kind, idThatNeedsEscaping)

			if deleted {
				t.Errorf("pruneOne(%q, %q) reported the resource deleted after a 409", tc.kind, idThatNeedsEscaping)
			}
			httpErr, ok := errors.AsType[*HTTPError](err)
			if !ok {
				t.Fatalf("pruneOne(%q, %q) err = %v, want an *HTTPError", tc.kind, idThatNeedsEscaping, err)
			}
			if httpErr.StatusCode != http.StatusConflict || httpErr.Method != http.MethodDelete {
				t.Errorf("pruneOne(%q, %q) err = %s %d, want DELETE 409", tc.kind, idThatNeedsEscaping, httpErr.Method, httpErr.StatusCode)
			}
		})
	}
}
