// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import "sync"

type agentLimits struct {
	mu     sync.Mutex
	byName map[string]limitsOf
}

type limitsOf struct {
	owner any
	cfg   Config
}

func (s *Service) RegisterLimits(agentName string, cfg Config, owner any) {
	s.limits.mu.Lock()
	defer s.limits.mu.Unlock()
	if s.limits.byName == nil {
		s.limits.byName = map[string]limitsOf{}
	}
	s.limits.byName[agentName] = limitsOf{owner: owner, cfg: cfg}
}

func (s *Service) UnregisterLimits(agentName string, owner any) {
	s.limits.mu.Lock()
	defer s.limits.mu.Unlock()
	if s.limits.byName[agentName].owner == owner {
		delete(s.limits.byName, agentName)
	}
}

func (s *Service) LimitsFor(agentName string) (Config, bool) {
	s.limits.mu.Lock()
	defer s.limits.mu.Unlock()
	entry, ok := s.limits.byName[agentName]
	return entry.cfg, ok
}
