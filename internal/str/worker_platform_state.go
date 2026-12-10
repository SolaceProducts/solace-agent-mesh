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
	"sync"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

var (
	platformStateAskRetry  = 5 * time.Second
	platformStateStartWait = 30 * time.Second
)

type platformState struct {
	mu sync.Mutex

	known      bool
	latestAsk  string
	answeredCh chan struct{}
	toolsets   map[string]a2a.STRBundle
	skills     map[string]a2a.STRBundle
	gone       map[string]struct{}
}

func (s *platformState) replace(state a2a.STRState) {
	toolsets := make(map[string]a2a.STRBundle, len(state.Toolsets))
	for _, b := range state.Toolsets {
		toolsets[b.Name] = b
	}
	skills := make(map[string]a2a.STRBundle, len(state.Skills))
	for _, b := range state.Skills {
		skills[b.Name] = b
	}
	gone := make(map[string]struct{}, len(state.GoneTools))
	for _, name := range state.GoneTools {
		gone[name] = struct{}{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.known && s.answeredCh != nil {
		close(s.answeredCh)
	}
	s.known, s.toolsets, s.skills, s.gone = true, toolsets, skills, gone
}

func (s *platformState) newAsk() string {
	id := idgen.New()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latestAsk = id
	return id
}

func (s *platformState) answersLatestAsk(requestID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return requestID != "" && requestID == s.latestAsk
}

func (s *platformState) answered() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answeredCh == nil {
		s.answeredCh = make(chan struct{})
		if s.known {
			close(s.answeredCh)
		}
	}
	return s.answeredCh
}

func (s *platformState) loadableNames(fromSkills bool) (names []string, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.known {
		return nil, false
	}
	listed := s.toolsets
	if fromSkills {
		listed = s.skills
	}
	names = make([]string, 0, len(listed))
	for name, bundle := range listed {
		if !bundle.Failed {
			names = append(names, name)
		}
	}
	return names, true
}

func (s *platformState) forget(bundle string, fromSkills bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fromSkills {
		delete(s.skills, bundle)
		return
	}
	delete(s.toolsets, bundle)
}

func (s *platformState) isKnown() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.known
}

func (s *platformState) toolset(name string) (bundle a2a.STRBundle, listed, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bundle, listed = s.toolsets[name]
	return bundle, listed, s.known
}

func (s *platformState) skill(name string) (bundle a2a.STRBundle, listed, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bundle, listed = s.skills[name]
	return bundle, listed, s.known
}

func (s *platformState) listedOwner(toolName string, fromSkills bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	listed := s.toolsets
	if fromSkills {
		listed = s.skills
	}
	owner := ""
	for name := range listed {
		owner = longerOwner(owner, name, toolName)
	}
	return owner
}

func (s *platformState) isGone(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, gone := s.gone[name]
	return gone
}

func (s *platformState) goneNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.gone))
	for name := range s.gone {
		names = append(names, name)
	}
	return names
}

func (w *Worker) followsPlatformList() bool {
	return !objectstore.IsNoop(w.packageStore)
}

func (w *Worker) askPlatformState(ctx context.Context) {
	if w.svc == nil {
		return
	}
	payload, err := json.Marshal(a2a.STRStateRequest{Component: "str", RequestID: w.platform.newAsk()})
	if err != nil {
		w.logger.Error("marshal the ask for the platform's toolsets and skills", "error", err)
		return
	}
	topic := a2a.STRStateRequestTopic(w.cfg.Namespace)
	if err := w.svc.Broker().Publish(ctx, topic, &broker.Message{Payload: payload}); err != nil {
		w.logger.Warn("asking the platform for its toolsets and skills failed; asking again at the next check", "error", err)
	}
}

func (w *Worker) platformStateAskLoop(ctx context.Context) {
	ticker := time.NewTicker(platformStateAskRetry)
	defer ticker.Stop()
	for !w.platform.isKnown() {
		w.askPlatformState(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) waitForPlatformState(ctx context.Context) {
	if !w.followsPlatformList() && objectstore.IsNoop(w.skillStore) {
		return
	}
	timer := time.NewTimer(platformStateStartWait)
	defer timer.Stop()
	select {
	case <-w.platform.answered():
	case <-timer.C:
		w.logger.Warn("no answer from the platform with its toolsets and skills; loading what the bucket holds until one arrives",
			"waited", platformStateStartWait)
	case <-ctx.Done():
	}
}

func (w *Worker) handlePlatformState(payload []byte) {
	var state a2a.STRState
	if err := json.Unmarshal(payload, &state); err != nil {
		w.logger.Warn("platform state payload unmarshal failed", "error", err)
		return
	}
	if state.RequestID == "" {
		w.logger.Debug("platform state pushed without an ask; asking for a fresh one")
		w.askPlatformState(context.Background())
		return
	}
	if !w.platform.answersLatestAsk(state.RequestID) {
		w.logger.Debug("platform state answers an earlier or another STR's ask; ignoring it")
		return
	}
	w.platform.replace(state)
	w.logger.Debug("platform state received",
		"toolsets", len(state.Toolsets), "skills", len(state.Skills), "goneTools", len(state.GoneTools))
	w.signalReconcile(reconcileReasonPush)
}

func (w *Worker) toolsetListing(name string) (uploadNumber int, contentHash string, loadable, enforced bool) {
	if !w.followsPlatformList() {
		return 0, "", true, false
	}
	bundle, listed, known := w.platform.toolset(name)
	if !known {
		return 0, "", true, false
	}
	return bundle.UploadNumber, bundle.ContentHash, listed && !bundle.Failed, true
}

func (w *Worker) skillLoadable(name string) bool {
	if objectstore.IsNoop(w.skillStore) {
		return true
	}
	bundle, listed, known := w.platform.skill(name)
	return !known || (listed && !bundle.Failed)
}

func (w *Worker) skillListedVersion(name string) bundleVersion {
	if objectstore.IsNoop(w.skillStore) {
		return bundleVersion{}
	}
	bundle, listed, known := w.platform.skill(name)
	if !known || !listed {
		return bundleVersion{}
	}
	return bundleVersion{contentHash: bundle.ContentHash, uploadNumber: bundle.UploadNumber}
}

func (w *Worker) pruneUnlistedPackages(ctx context.Context, reason reconcileReason) {
	if !w.platform.isKnown() {
		return
	}
	dir := w.packageProcessor.toolsDir
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !isPackageDir(filepath.Join(dir, name)) {
			continue
		}
		if _, listed, _ := w.platform.toolset(name); listed {
			continue
		}
		if rmErr := errors.Join(w.packageStore.Remove(ctx, name), w.packageProcessor.RemovePackageDir(name)); rmErr != nil {
			w.logger.Warn("reconcile: failed to remove a package the platform no longer lists", "pkg", name, "error", rmErr)
			continue
		}
		w.logger.Info("reconcile: removed a package the platform no longer lists", "pkg", name, "reason", reason)
	}
}

func (w *Worker) pruneUnlistedSkills(ctx context.Context, reason reconcileReason) {
	if w.cfg.SkillsDir == "" || !w.platform.isKnown() {
		return
	}
	entries, err := os.ReadDir(w.cfg.SkillsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		extracted := filepath.Join(w.cfg.SkillsDir, name)
		if !e.IsDir() || !isExtractedSkillDir(extracted) {
			continue
		}
		bundle, listed, _ := w.platform.skill(name)
		if listed && !bundle.Failed {
			continue
		}
		if rmErr := w.skillStore.Remove(ctx, name); rmErr != nil {
			w.logger.Warn("reconcile: failed to remove a skill the platform no longer lists", "skill", name, "error", rmErr)
			continue
		}
		w.logger.Info("reconcile: removed a skill the platform no longer lists or lists as failed", "skill", name, "reason", reason, "failed", bundle.Failed)
	}
}

func (w *Worker) goneToolReleasable(toolName string) bool {
	return w.manifest.GetTool(toolName) == nil
}

func (w *Worker) noSTRWillServe(toolName string) bool {
	if w.platform.isGone(toolName) {
		return true
	}
	toolset, toolsetListed, _ := w.platform.toolset(w.toolsetOf(toolName))
	skill, skillListed, _ := w.platform.skill(w.platform.listedOwner(toolName, true))
	return (toolsetListed && toolset.Failed) || (skillListed && skill.Failed)
}

func (w *Worker) releaseGoneTools() {
	for _, toolName := range w.platform.goneNames() {
		if !w.goneToolReleasable(toolName) {
			continue
		}
		w.releaseSubscription(toolName, "the platform lists it as gone")
	}
}

func (w *Worker) releaseRetiredBuiltinTools() {
	for _, toolName := range retiredBuiltinTools {
		if w.manifest.GetTool(toolName) != nil {
			continue
		}
		w.releaseSubscription(toolName, "a past release retired it")
	}
}

func (w *Worker) releaseSubscription(toolName, why string) {
	w.subsMu.Lock()
	defer w.subsMu.Unlock()
	_, held := w.subscribedTools[toolName]
	if _, done := w.goneReleased[toolName]; done && !held {
		return
	}
	topic := remotetool.InvokeTopic(w.cfg.Namespace, toolName)
	if err := w.svc.Broker().Unsubscribe(w.queue, topic); err != nil {
		w.logger.Warn("removing a tool subscription failed; trying again at the next check", "tool", toolName, "error", err)
		return
	}
	w.goneReleased[toolName] = struct{}{}
	delete(w.announcedTools, toolName)
	if held {
		delete(w.subscribedTools, toolName)
		w.logger.Info("removed a tool subscription", "tool", toolName, "why", why)
	}
}
