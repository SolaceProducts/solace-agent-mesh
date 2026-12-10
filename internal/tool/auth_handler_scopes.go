// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tool

import (
	"log/slog"
	"slices"
)

const (
	SharedCredentialKeyIncomparableScopesMessage = "tools sharing a credential key declare scopes that do not contain each other; give each its own credential_key"
	SharedCredentialKeyKeptWiderHandlerMessage   = "kept the registered handler for a shared credential key because its scopes contain the incoming tool's"
)

type ScopedAuthHandler interface {
	ConfiguredScopes() (scopes []string, declared bool)
}

func ChooseAuthHandlerForSharedKey(registered, incoming AuthResponseHandler) (chosen AuthResponseHandler, scopesIncomparable bool) {
	if registered == nil {
		return incoming, false
	}
	registeredScopes, registeredDeclared := declaredScopes(registered)
	incomingScopes, incomingDeclared := declaredScopes(incoming)
	if !registeredDeclared || !incomingDeclared {
		return incoming, false
	}
	switch {
	case coversAll(incomingScopes, registeredScopes):
		return incoming, false
	case coversAll(registeredScopes, incomingScopes):
		return registered, false
	default:
		return incoming, true
	}
}

type SharedKeyChoice struct {
	CredentialKey      string
	KeptRegistered     bool
	ScopesIncomparable bool
}

func SwapSharedKeyHandler(handlers map[string]AuthResponseHandler, previous, next AuthResponseHandler) SharedKeyChoice {
	if previous != nil {
		if key := previous.CredentialKey(); handlers[key] == previous {
			delete(handlers, key)
		}
	}
	if next == nil {
		return SharedKeyChoice{}
	}
	key := next.CredentialKey()
	chosen, scopesIncomparable := ChooseAuthHandlerForSharedKey(handlers[key], next)
	handlers[key] = chosen
	return SharedKeyChoice{CredentialKey: key, KeptRegistered: chosen != next, ScopesIncomparable: scopesIncomparable}
}

func (c SharedKeyChoice) Log(logger *slog.Logger) {
	switch {
	case c.ScopesIncomparable:
		logger.Warn(SharedCredentialKeyIncomparableScopesMessage, "credentialKey", c.CredentialKey)
	case c.KeptRegistered:
		logger.Debug(SharedCredentialKeyKeptWiderHandlerMessage, "credentialKey", c.CredentialKey)
	}
}

func declaredScopes(handler AuthResponseHandler) ([]string, bool) {
	scoped, ok := handler.(ScopedAuthHandler)
	if !ok {
		return nil, false
	}
	return scoped.ConfiguredScopes()
}

func coversAll(wider, narrower []string) bool {
	for _, scope := range narrower {
		if !slices.Contains(wider, scope) {
			return false
		}
	}
	return true
}
