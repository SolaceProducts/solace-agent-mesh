// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package runas

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apierr"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const (
	DefaultAccount = rbac.DefaultSystemUserSub
	EvalAccount    = rbac.EvalSystemUserSub
)

const legacyChannelRunAs = "channel-user"

const LegacyChannelAliasAccount = rbac.SystemSubPrefix + legacyChannelRunAs

const (
	keyRunAsCamel               = "runAs"
	keyRunAsSnake               = "run_as"
	keyEventRules               = "event_rules"
	keyDefaultUserIdentity      = "defaultUserIdentity"
	keyUserIdentityExpression   = "userIdentityExpression"
	keyEnableAuth               = "enableAuth"
	keyTransport                = "transport"
	mcpTransportStdio           = "stdio"
	keyUseUserIdentityInChannel = "use_user_identity_in_channels"
)

type Accounts struct {
	Named  []string
	Active []string
}

func (after Accounts) Added(before Accounts) []string {
	namedOrActiveBefore := slices.Concat(before.Named, before.Active)
	return sortedUnique(append(Introduced(namedOrActiveBefore, after.Named), Introduced(before.Active, after.Active)...))
}

type entrypointRunAs struct {
	settingKey string
	accounts   func(values map[string]any) Accounts
}

var entrypointRunAsByType = map[string]entrypointRunAs{
	"webhook":     {settingKey: keyRunAsCamel, accounts: webhookAccounts},
	"event_mesh":  {settingKey: keyEventRules, accounts: eventMeshAccounts},
	"mcp":         {settingKey: keyRunAsCamel, accounts: mcpAccounts},
	"google_chat": {settingKey: keyRunAsSnake, accounts: googleChatAccounts},
	"slack":       {settingKey: keyRunAsSnake, accounts: slackOrTeamsAccounts},
	"teams":       {settingKey: keyRunAsSnake, accounts: slackOrTeamsAccounts},
	"whatsapp":    {settingKey: keyRunAsSnake, accounts: whatsappAccounts},
}

func RunAsSetting(entrypointType string) (string, bool) {
	runAs, ok := entrypointRunAsByType[entrypointType]
	return runAs.settingKey, ok
}

func FiledUnderEntrypointSetting(err error, entrypointType string) error {
	invalid, ok := errors.AsType[*apierr.ValidationError](err)
	if !ok || invalid.Field != keyRunAsCamel || len(invalid.Details) > 0 {
		return err
	}
	key, ok := RunAsSetting(entrypointType)
	if !ok {
		return err
	}
	return &apierr.ValidationError{Message: invalid.Message, Details: map[string][]string{key: {invalid.Message}}}
}

func EntrypointAccounts(entrypointType string, values map[string]any) Accounts {
	runAs, ok := entrypointRunAsByType[entrypointType]
	if !ok {
		return Accounts{}
	}
	if values == nil {
		values = map[string]any{}
	}
	accounts := runAs.accounts(values)
	return Accounts{Named: sortedUnique(accounts.Named), Active: sortedUnique(accounts.Active)}
}

func ExperimentAccount(runAs *string) string {
	if runAs == nil {
		return EvalAccount
	}
	return accountOrDefault(strings.TrimSpace(*runAs), EvalAccount)
}

func Introduced(before, after []string) []string {
	var added []string
	for _, account := range after {
		if !slices.Contains(before, account) && !slices.Contains(added, account) {
			added = append(added, account)
		}
	}
	return added
}

func webhookAccounts(values map[string]any) Accounts {
	runAs := stringSetting(values[keyRunAsCamel])
	return Accounts{Named: namedAccount(runAs), Active: []string{accountOrDefault(runAs, DefaultAccount)}}
}

func eventMeshAccounts(values map[string]any) Accounts {
	var accounts Accounts
	for _, rule := range objectList(values[keyEventRules]) {
		runAs := stringSetting(rule[keyRunAsCamel])
		accounts.Named = append(accounts.Named, namedAccount(runAs)...)
		if nonEmptyString(rule[keyDefaultUserIdentity]) || nonEmptyString(rule[keyUserIdentityExpression]) {
			continue
		}
		accounts.Active = append(accounts.Active, accountOrDefault(runAs, DefaultAccount))
	}
	return accounts
}

func mcpAccounts(values map[string]any) Accounts {
	runAs := stringSetting(values[keyRunAsCamel])
	accounts := Accounts{Named: namedAccount(runAs)}
	authOff := !mcpAuthSwitchedOn(values)
	if !authOff && !mcpOverStdio(values) {
		return accounts
	}
	if authOff && nonEmptyString(values[keyDefaultUserIdentity]) {
		return accounts
	}
	accounts.Active = []string{accountOrDefault(runAs, DefaultAccount)}
	return accounts
}

func mcpOverStdio(values map[string]any) bool {
	transport, _ := values[keyTransport].(string)
	return transport == mcpTransportStdio
}

func mcpAuthSwitchedOn(values map[string]any) bool {
	enabled, set := boolValue(values[keyEnableAuth])
	return set && enabled
}

func googleChatAccounts(values map[string]any) Accounts {
	runAs := strings.TrimSpace(stringSetting(values[keyRunAsSnake]))
	accounts := Accounts{Named: namedAccount(runAs)}
	if keepsRealUser(values[keyUseUserIdentityInChannel]) {
		return accounts
	}
	accounts.Active = []string{accountOrDefault(runAs, DefaultAccount)}
	return accounts
}

func keepsRealUser(raw any) bool {
	switch v := raw.(type) {
	case bool:
		return v
	case string:
		realUser, _ := strconv.ParseBool(strings.TrimSpace(v))
		return realUser
	}
	return false
}

func slackOrTeamsAccounts(values map[string]any) Accounts {
	runAs := stringSetting(values[keyRunAsSnake])
	var accounts Accounts
	if runAs != "" {
		accounts.Named = []string{slackOrTeamsAccount(runAs)}
	}
	if keepsRealUser(values[keyUseUserIdentityInChannel]) {
		return accounts
	}
	accounts.Active = []string{slackOrTeamsAccount(runAs)}
	return accounts
}

func slackOrTeamsAccount(runAs string) string {
	if runAs == legacyChannelRunAs {
		return rbac.ChannelSystemUserSub
	}
	return accountOrDefault(runAs, DefaultAccount)
}

func whatsappAccounts(values map[string]any) Accounts {
	named := namedAccount(strings.TrimSpace(stringSetting(values[keyRunAsSnake])))
	return Accounts{Named: named, Active: named}
}

func stringSetting(raw any) string {
	setting, _ := raw.(string)
	return setting
}

func namedAccount(runAs string) []string {
	if runAs == "" {
		return nil
	}
	return []string{rbac.SystemUserPrincipal(runAs)}
}

func accountOrDefault(runAs, whenEmpty string) string {
	if runAs == "" {
		return whenEmpty
	}
	return rbac.SystemUserPrincipal(runAs)
}

func objectList(raw any) []map[string]any {
	switch items := raw.(type) {
	case []map[string]any:
		return items
	case []any:
		out := make([]map[string]any, 0, len(items))
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

func nonEmptyString(raw any) bool {
	s, _ := raw.(string)
	return strings.TrimSpace(s) != ""
}

func boolValue(raw any) (value, set bool) {
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func sortedUnique(accounts []string) []string {
	if len(accounts) == 0 {
		return nil
	}
	out := slices.Clone(accounts)
	slices.Sort(out)
	return slices.Compact(out)
}
