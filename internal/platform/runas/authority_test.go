// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package runas

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apierr"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

type accountRows map[string]string

func (a accountRows) SystemUserID(_ context.Context, _, sub string) (string, error) {
	return a[sub], nil
}

func newTestAuthority(t *testing.T, logs *bytes.Buffer) *Authority {
	t.Helper()
	roles, users, err := rbac.EmbeddedDefaults()
	if err != nil {
		t.Fatalf("EmbeddedDefaults: %v", err)
	}
	roles.Roles = maps.Clone(roles.Roles)
	roles.Roles["billing_invoker"] = rbac.RoleDefinition{Scopes: []string{"agent:billing:invoke"}}
	users.Users = maps.Clone(users.Users)
	users.Users["system:billing-bot"] = rbac.UserAssignment{Roles: []string{"billing_invoker"}}
	composer := rbac.NewComposer(rbac.YAMLState{Roles: roles, Users: users}, nil, slog.New(slog.DiscardHandler))
	rows := accountRows{"system:row-only-bot": "0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e40"}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	return NewAuthority(composer, rows, logger)
}

const unavailableMessage = "Authorization state is unavailable on this instance, so the Run As service account cannot be checked. Try again."

const billingBotRefusal = `You cannot set this entrypoint to run as the service account "billing-bot": it holds scopes you do not hold (agent:billing:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, change it with sam config apply.`

func TestAuthorityAuthorize(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		caller     Caller
		resourceID string
		before     []string
		after      []string
		wantErr    error
		wantLog    string
	}{
		{
			name:   "an account holding a scope the caller lacks is refused",
			caller: UserCaller("ops@example.com", "key-1", []string{"agent:orders:invoke"}),
			after:  []string{"system:billing-bot"},
			wantErr: RefusedError{&apierr.ForbiddenError{
				Message: billingBotRefusal,
			}},
			wantLog: `{"level":"WARN","msg":"rbac audit","credentialID":"key-1","event":"rbac_mutation","action":"rejected","resource":"entrypoint","resourceId":"","actorFP":"af3c8254","runAs":"system:billing-bot","missingScopes":"agent:billing:invoke","dryRun":false}` + "\n",
		},
		{
			name:   "a refusal in a preview is audited as a dry run",
			caller: UserCaller("ops@example.com", "", []string{"agent:orders:invoke"}).Previewing(),
			after:  []string{"system:billing-bot"},
			wantErr: RefusedError{&apierr.ForbiddenError{
				Message: billingBotRefusal,
			}},
			wantLog: `{"level":"WARN","msg":"rbac audit","event":"rbac_mutation","action":"rejected","resource":"entrypoint","resourceId":"","actorFP":"af3c8254","runAs":"system:billing-bot","missingScopes":"agent:billing:invoke","dryRun":true}` + "\n",
		},
		{
			name:   "an account whose scopes the caller holds is allowed",
			caller: UserCaller("ops@example.com", "", []string{"agent:billing:invoke"}),
			after:  []string{"system:billing-bot"},
		},
		{
			name:   "the default account is refused to a caller without its scopes",
			caller: UserCaller("ops@example.com", "", []string{"agent:billing:invoke"}),
			after:  []string{"system:default"},
			wantErr: RefusedError{&apierr.ForbiddenError{
				Message: `You cannot run this entrypoint as the built-in service account "default", which an entrypoint runs as when no service account is set. That service account holds scopes you do not hold (agent:*:invoke, workflow:*:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, set it with sam config apply.`,
			}},
			wantLog: `{"level":"WARN","msg":"rbac audit","event":"rbac_mutation","action":"rejected","resource":"entrypoint","resourceId":"","actorFP":"af3c8254","runAs":"system:default","missingScopes":"agent:*:invoke,workflow:*:invoke","dryRun":false}` + "\n",
		},
		{
			name:   "an entrypoint naming the eval account is told about that account, not about an empty run as",
			caller: UserCaller("ops@example.com", "", nil),
			after:  []string{"system:eval"},
			wantErr: RefusedError{&apierr.ForbiddenError{
				Message: `You cannot set this entrypoint to run as the service account "eval": it holds scopes you do not hold (agent:*:invoke, tool:*:*, workflow:*:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, change it with sam config apply.`,
			}},
			wantLog: `{"level":"WARN","msg":"rbac audit","event":"rbac_mutation","action":"rejected","resource":"entrypoint","resourceId":"","actorFP":"af3c8254","runAs":"system:eval","missingScopes":"agent:*:invoke,tool:*:*,workflow:*:invoke","dryRun":false}` + "\n",
		},
		{
			name:   "an account the entrypoint already ran as is not checked again",
			caller: UserCaller("ops@example.com", "", nil),
			before: []string{"system:billing-bot"},
			after:  []string{"system:billing-bot"},
		},
		{
			name:   "an account added beside an unchanged one is checked",
			caller: UserCaller("ops@example.com", "", []string{"agent:*:invoke", "workflow:*:invoke"}),
			before: []string{"system:default"},
			after:  []string{"system:billing-bot", "system:default"},
		},
		{
			name:       "an account added beside an unchanged one is refused when the caller lacks its scopes, naming the entrypoint",
			caller:     UserCaller("ops@example.com", "", []string{"agent:orders:invoke"}),
			resourceID: "0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e41",
			before:     []string{"system:default"},
			after:      []string{"system:billing-bot", "system:default"},
			wantErr: RefusedError{&apierr.ForbiddenError{
				Message: billingBotRefusal,
			}},
			wantLog: `{"level":"WARN","msg":"rbac audit","event":"rbac_mutation","action":"rejected","resource":"entrypoint","resourceId":"0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e41","actorFP":"af3c8254","runAs":"system:billing-bot","missingScopes":"agent:billing:invoke","dryRun":false}` + "\n",
		},
		{
			name:   "an account that does not exist is refused as invalid",
			caller: UserCaller("ops@example.com", "", []string{"agent:*:invoke"}),
			after:  []string{"system:ghost-bot"},
			wantErr: &apierr.ValidationError{
				Message: `Run As names the service account "ghost-bot", which does not exist. Create it first, or specify an existing service account.`,
				Field:   "runAs",
			},
		},
		{
			name:   "an account with a row and no roles is allowed",
			caller: UserCaller("ops@example.com", "", nil),
			after:  []string{"system:row-only-bot"},
		},
		{
			name:   "a platform caller is never checked",
			caller: PlatformCaller("evidence"),
			after:  []string{"system:billing-bot"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			authority := newTestAuthority(t, &logs)
			err := authority.Authorize(t.Context(), tc.caller, Entrypoint(tc.resourceID), Introduced(tc.before, tc.after))
			if diff := cmp.Diff(tc.wantErr, err); diff != "" {
				t.Errorf("Authorize(%v -> %v) error mismatch (-want +got):\n%s", tc.before, tc.after, diff)
			}
			if got := logs.String(); got != tc.wantLog {
				t.Errorf("Authorize(%v -> %v) logged %q, want %q", tc.before, tc.after, got, tc.wantLog)
			}
		})
	}
}

type unavailableResolver struct {
	rebuildErr error
	lookupErr  error
}

func (r unavailableResolver) Lookup(string, string, map[string]any) (rbac.Resolution, error) {
	return rbac.Resolution{}, r.lookupErr
}

func (r unavailableResolver) Refresh(context.Context) error {
	return r.rebuildErr
}

type unavailableAccounts struct{ err error }

func (a unavailableAccounts) SystemUserID(context.Context, string, string) (string, error) {
	return "", a.err
}

func TestAuthorityAuthorizeFailsClosed(t *testing.T) {
	t.Parallel()
	errRebuild := errors.New("snapshot query timed out")
	errLookup := errors.New("composer not initialized")
	errAccounts := errors.New("users table unreachable")
	cases := []struct {
		name        string
		rebuildErr  error
		lookupErr   error
		accountsErr error
		wantCause   error
	}{
		{name: "refreshing the authorization snapshot fails", rebuildErr: errRebuild, wantCause: errRebuild},
		{name: "looking up the account's scopes fails", lookupErr: errLookup, wantCause: errLookup},
		{name: "looking up whether the account exists fails", accountsErr: errAccounts, wantCause: errAccounts},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			authority := NewAuthority(
				unavailableResolver{rebuildErr: tc.rebuildErr, lookupErr: tc.lookupErr},
				unavailableAccounts{err: tc.accountsErr},
				slog.New(slog.DiscardHandler),
			)
			err := authority.Authorize(t.Context(), UserCaller("ops@example.com", "", []string{"*"}), Entrypoint(""), []string{"system:billing-bot"})
			unavailable, ok := Unavailable(err)
			if !ok {
				t.Fatalf("Unavailable(%v) = false, want the authorization-unavailable error", err)
			}
			if !errors.Is(unavailable.Cause, tc.wantCause) {
				t.Errorf("Authorize error cause = %v, want %v", unavailable.Cause, tc.wantCause)
			}
			if unavailable.Message != unavailableMessage {
				t.Errorf("Authorize error message = %q, want %q", unavailable.Message, unavailableMessage)
			}
		})
	}
}

func TestUnwiredAuthority(t *testing.T) {
	t.Parallel()
	var unwired *Authority
	cases := []struct {
		name        string
		caller      Caller
		before      []string
		wantRefused bool
	}{
		{
			name:        "a user's save that adds an account is refused",
			caller:      UserCaller("ops@example.com", "", []string{"*"}),
			wantRefused: true,
		},
		{
			name:   "a user's save that keeps the account is allowed",
			caller: UserCaller("ops@example.com", "", []string{"*"}),
			before: []string{"system:billing-bot"},
		},
		{
			name:   "a platform save is allowed",
			caller: PlatformCaller("evidence"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := unwired.Authorize(t.Context(), tc.caller, Entrypoint(""), Introduced(tc.before, []string{"system:billing-bot"}))
			if !tc.wantRefused {
				if err != nil {
					t.Fatalf("unwired Authorize error = %v, want nil", err)
				}
				return
			}
			unavailable, ok := Unavailable(err)
			if !ok {
				t.Fatalf("Unavailable(%v) = false, want the authorization-unavailable error", err)
			}
			if unavailable.Message != unavailableMessage || !errors.Is(unavailable.Cause, errAuthorityNotWired) {
				t.Errorf("unwired Authorize error = %q caused by %v, want %q caused by %v", unavailable.Message, unavailable.Cause, unavailableMessage, errAuthorityNotWired)
			}
		})
	}
}

type grantedAfterStartup struct{ state *rbac.DBState }

func (s *grantedAfterStartup) Snapshot(context.Context) (*rbac.DBState, error) {
	return s.state, nil
}

func TestAuthorityChecksRolesGrantedSinceTheLastRebuild(t *testing.T) {
	t.Parallel()
	source := &grantedAfterStartup{}
	composer := rbac.NewComposer(rbac.YAMLState{}, source, slog.New(slog.DiscardHandler))
	if err := composer.Rebuild(t.Context()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	source.state = &rbac.DBState{
		Roles: []rbac.DBRole{{ID: "uuid-payroll", Name: "payroll_invoker", Scopes: []string{"agent:payroll:invoke"}}},
		UserRoles: []rbac.DBUserRole{{
			UserID: "0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e42", RoleID: "uuid-payroll",
			SubjectType: "sub", SubjectValue: "system:payroll-bot", Issuer: rbac.SystemUserIssuer,
		}},
	}
	authority := NewAuthority(composer, accountRows{}, slog.New(slog.DiscardHandler))

	err := authority.Authorize(t.Context(), UserCaller("ops@example.com", "", nil), Entrypoint(""), []string{"system:payroll-bot"})

	want := RefusedError{&apierr.ForbiddenError{
		Message: `You cannot set this entrypoint to run as the service account "payroll-bot": it holds scopes you do not hold (agent:payroll:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, change it with sam config apply.`,
	}}
	if diff := cmp.Diff(want, err); diff != "" {
		t.Errorf("Authorize after a role was granted on another pod mismatch (-want +got):\n%s", diff)
	}
}

func TestAuthorityAssignable(t *testing.T) {
	t.Parallel()
	candidates := []string{DefaultAccount, "system:billing-bot", "system:row-only-bot"}
	cases := []struct {
		name   string
		caller Caller
		want   []string
	}{
		{
			name:   "a caller with the default account's scopes is offered every account they cover",
			caller: UserCaller("ops@example.com", "", []string{"agent:*:invoke", "workflow:*:invoke"}),
			want:   []string{DefaultAccount, "system:billing-bot", "system:row-only-bot"},
		},
		{
			name:   "accounts holding scopes the caller lacks are left out",
			caller: UserCaller("ops@example.com", "", []string{"agent:billing:invoke"}),
			want:   []string{"system:billing-bot", "system:row-only-bot"},
		},
		{
			name:   "a caller with no scopes is offered only accounts that hold none",
			caller: UserCaller("ops@example.com", "", nil),
			want:   []string{"system:row-only-bot"},
		},
		{
			name:   "a platform caller is offered every account",
			caller: PlatformCaller("evidence"),
			want:   candidates,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			authority := newTestAuthority(t, &bytes.Buffer{})
			got, err := authority.Assignable(t.Context(), tc.caller, candidates)
			if err != nil {
				t.Fatalf("Assignable(%v) error = %v, want nil", candidates, err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Assignable(%v) mismatch (-want +got):\n%s", candidates, diff)
			}
		})
	}
}

func TestAuthorityAssignableFailsClosed(t *testing.T) {
	t.Parallel()
	errRebuild := errors.New("snapshot query timed out")
	errLookup := errors.New("composer not initialized")
	cases := []struct {
		name      string
		authority *Authority
		wantCause error
	}{
		{
			name:      "refreshing the authorization snapshot fails",
			authority: NewAuthority(unavailableResolver{rebuildErr: errRebuild}, accountRows{}, slog.New(slog.DiscardHandler)),
			wantCause: errRebuild,
		},
		{
			name:      "looking up an account's scopes fails",
			authority: NewAuthority(unavailableResolver{lookupErr: errLookup}, accountRows{}, slog.New(slog.DiscardHandler)),
			wantCause: errLookup,
		},
		{
			name:      "no authority is wired",
			wantCause: errAuthorityNotWired,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.authority.Assignable(t.Context(), UserCaller("ops@example.com", "", []string{"*"}), []string{"system:billing-bot"})
			if got != nil {
				t.Errorf("Assignable accounts = %v, want nil", got)
			}
			unavailable, ok := Unavailable(err)
			if !ok {
				t.Fatalf("Unavailable(%v) = false, want the authorization-unavailable error", err)
			}
			if unavailable.Message != unavailableMessage || !errors.Is(unavailable.Cause, tc.wantCause) {
				t.Errorf("Assignable error = %q caused by %v, want %q caused by %v", unavailable.Message, unavailable.Cause, unavailableMessage, tc.wantCause)
			}
		})
	}
}

func TestAuthorityAssignableSeesRolesGrantedSinceTheLastRebuild(t *testing.T) {
	t.Parallel()
	source := &grantedAfterStartup{}
	composer := rbac.NewComposer(rbac.YAMLState{}, source, slog.New(slog.DiscardHandler))
	if err := composer.Rebuild(t.Context()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	source.state = &rbac.DBState{
		Roles: []rbac.DBRole{{ID: "uuid-payroll", Name: "payroll_invoker", Scopes: []string{"agent:payroll:invoke"}}},
		UserRoles: []rbac.DBUserRole{{
			UserID: "0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e42", RoleID: "uuid-payroll",
			SubjectType: "sub", SubjectValue: "system:payroll-bot", Issuer: rbac.SystemUserIssuer,
		}},
	}
	authority := NewAuthority(composer, accountRows{}, slog.New(slog.DiscardHandler))

	got, err := authority.Assignable(t.Context(), UserCaller("ops@example.com", "", nil), []string{"system:payroll-bot"})

	if err != nil {
		t.Fatalf("Assignable after a role was granted on another pod error = %v, want nil", err)
	}
	if len(got) != 0 {
		t.Errorf("Assignable after a role was granted on another pod = %v, want none", got)
	}
}

func TestAuthorityRefusesALiveAgentIdentity(t *testing.T) {
	t.Parallel()
	account := rbac.LiveAgentPrincipal("0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e3f")
	authority := newTestAuthority(t, &bytes.Buffer{})

	err := authority.Authorize(t.Context(), UserCaller("ops@example.com", "", []string{"*"}), Experiment("exp-1"), []string{account})

	var invalid *apierr.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != keyRunAsCamel || invalid.Message != liveAgentAccountMessage(account) {
		t.Fatalf("Authorize(%s) = %v, want the Live Agent refusal on %s", account, err, keyRunAsCamel)
	}
	if err := authority.Authorize(t.Context(), PlatformCaller("evidence"), Experiment("exp-1"), []string{account}); err != nil {
		t.Errorf("Authorize(%s) for the platform = %v, want nil", account, err)
	}
}

func TestAuthorityAssignableLeavesOutLiveAgentIdentities(t *testing.T) {
	t.Parallel()
	authority := newTestAuthority(t, &bytes.Buffer{})
	candidates := []string{"system:row-only-bot", rbac.LiveAgentPrincipal("0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e3f")}

	got, err := authority.Assignable(t.Context(), UserCaller("ops@example.com", "", []string{"*"}), candidates)

	if err != nil {
		t.Fatalf("Assignable(%v) error = %v, want nil", candidates, err)
	}
	if diff := cmp.Diff([]string{"system:row-only-bot"}, got); diff != "" {
		t.Errorf("Assignable(%v) mismatch (-want +got):\n%s", candidates, diff)
	}
}
