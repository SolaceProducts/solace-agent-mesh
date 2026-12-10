// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatclient

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const ConfigKey = "chat_clients"

const (
	AuthorizePath = "/api/v2/chat/oauth/authorize"
	TokenPath     = "/api/v2/chat/oauth/token"
)

type Client struct {
	ID           string
	RedirectURIs []string
}

func (c Client) Origins() []string {
	return originsOf(c.RedirectURIs)
}

var clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)

type Registry struct {
	clients []Client
	byID    map[string]Client
}

func Parse(raw any) (*Registry, error) {
	reg := &Registry{byID: map[string]Client{}}
	if raw == nil {
		return reg, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be a list", ConfigKey)
	}
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s[%d] must be a map", ConfigKey, i)
		}
		c, err := parseClient(m)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", ConfigKey, i, err)
		}
		if _, dup := reg.byID[c.ID]; dup {
			return nil, fmt.Errorf("%s[%d]: client_id %q is registered twice", ConfigKey, i, c.ID)
		}
		reg.clients = append(reg.clients, c)
		reg.byID[c.ID] = c
	}
	return reg, nil
}

var clientKeys = map[string]bool{"client_id": true, "redirect_uris": true}

func parseClient(m map[string]any) (Client, error) {
	for key := range m {
		if !clientKeys[key] {
			return Client{}, fmt.Errorf("unknown key %q (expected client_id, redirect_uris)", key)
		}
	}
	id, _ := m["client_id"].(string)
	if !clientIDPattern.MatchString(id) {
		return Client{}, errors.New("client_id is required and may hold only letters, digits and . _ ~ - (at most 128)")
	}
	redirects, err := stringList(m["redirect_uris"])
	if err != nil {
		return Client{}, fmt.Errorf("redirect_uris: %w", err)
	}
	if len(redirects) == 0 {
		return Client{}, errors.New("redirect_uris needs at least one URL")
	}
	for _, u := range redirects {
		if uriErr := validateRedirectURI(u); uriErr != nil {
			return Client{}, fmt.Errorf("redirect_uris: %w", uriErr)
		}
	}
	return Client{ID: id, RedirectURIs: redirects}, nil
}

func stringList(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, errors.New("must be a list of strings")
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok || s == "" {
			return nil, errors.New("must be a list of non-empty strings")
		}
		out = append(out, s)
	}
	return out, nil
}

func validateRedirectURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return fmt.Errorf("%q is not an absolute URL", raw)
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return fmt.Errorf("%q must not carry a fragment", raw)
	}
	if u.User != nil {
		return fmt.Errorf("%q must not carry credentials", raw)
	}
	if strings.Contains(raw, "*") {
		return fmt.Errorf("%q must not contain a wildcard; list each redirect URI", raw)
	}
	return requireSecureScheme(u, raw)
}

func requireSecureScheme(u *url.URL, raw string) error {
	switch {
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
		return nil
	default:
		return fmt.Errorf("%q must use https (http is accepted only for localhost)", raw)
	}
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func originsOf(urls []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		origin := normalizedOrigin(u)
		if !seen[origin] {
			seen[origin] = true
			out = append(out, origin)
		}
	}
	return out
}

func normalizedOrigin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port == "" || (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	return len(r.clients)
}

func (r *Registry) Lookup(clientID string) (Client, bool) {
	if r == nil {
		return Client{}, false
	}
	c, ok := r.byID[clientID]
	return c, ok
}

func (c Client) AllowsRedirect(redirectURI string) bool {
	for _, registered := range c.RedirectURIs {
		if registered == redirectURI {
			return true
		}
	}
	return false
}

func (r *Registry) Origins() []string {
	if r == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range r.clients {
		for _, o := range c.Origins() {
			if !seen[o] {
				seen[o] = true
				out = append(out, o)
			}
		}
	}
	return out
}
