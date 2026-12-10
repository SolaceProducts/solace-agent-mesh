// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

type shareCutoff struct {
	at      int64
	limited bool
}

var noShareCutoff = shareCutoff{}

func linkCutoff(link *store.SharedLink) shareCutoff {
	return shareCutoff{at: linkSnapshotTime(link), limited: true}
}

func inviteeCutoff(invitee *store.SharedLinkUser) shareCutoff {
	if invitee.AccessLevel == accessLevelEditor {
		return noShareCutoff
	}
	return shareCutoff{at: invitee.AddedAt, limited: true}
}

func (h *shareLinkHandler) viewerCutoff(ctx context.Context, link *store.SharedLink, userEmail string) (shareCutoff, error) {
	if userEmail == "" {
		return linkCutoff(link), nil
	}
	invitee, err := h.linkUserRepo.GetByShareAndEmail(ctx, link.ShareID, userEmail)
	if err != nil {
		return noShareCutoff, fmt.Errorf("read the invitee's snapshot for share %s: %w", link.ShareID, err)
	}
	if invitee == nil {
		return linkCutoff(link), nil
	}
	return inviteeCutoff(invitee), nil
}

var errPreviewedInviteeNotFound = errors.New("previewed invitee not found")

type readerView struct {
	cutoff    shareCutoff
	previewOf *store.SharedLinkUser
}

func (h *shareLinkHandler) readerView(r *http.Request, link *store.SharedLink, isOwner bool) (readerView, error) {
	inviteeID := r.URL.Query().Get(previewInviteeParam)
	if !isOwner || inviteeID == "" {
		_, userEmail := auth.UserIDFromContext(r.Context())
		cutoff, err := h.viewerCutoff(r.Context(), link, userEmail)
		return readerView{cutoff: cutoff}, err
	}
	invitee, err := h.linkUserRepo.GetByShareAndID(r.Context(), link.ShareID, inviteeID)
	if err != nil {
		return readerView{}, fmt.Errorf("read the previewed invitee for share %s: %w", link.ShareID, err)
	}
	if invitee == nil {
		return readerView{}, errPreviewedInviteeNotFound
	}
	return readerView{cutoff: inviteeCutoff(invitee), previewOf: invitee}, nil
}

func (h *shareLinkHandler) writeReaderViewError(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, errPreviewedInviteeNotFound) {
		writeError(w, http.StatusNotFound, errShareUserNotFound)
		return
	}
	writeInternalError(w, h.logger, errInternal, what, err)
}

func (c shareCutoff) visibleTasks(link *store.SharedLink, tasks []*store.ChatTask) []*store.ChatTask {
	if !c.limited {
		return tasks
	}
	out := make([]*store.ChatTask, 0, len(tasks))
	for _, t := range tasks {
		if t.UserID == link.UserID && t.CreatedTime <= c.at {
			out = append(out, t)
		}
	}
	return out
}

func (c shareCutoff) appliesTo(filename string) bool {
	_, userScoped := artifact.ResolveFilename(filename)
	return c.limited && !userScoped
}

func (c shareCutoff) iso() *string {
	if !c.limited {
		return nil
	}
	s := epochMsToISO8601(c.at)
	return &s
}

func (h *shareLinkHandler) hasMessagesAfter(ctx context.Context, link *store.SharedLink, cutoff shareCutoff) bool {
	return cutoff.limited && h.hasUnsharedMessages(ctx, link, cutoff.at)
}

func (h *shareLinkHandler) hasUnsharedMessages(ctx context.Context, link *store.SharedLink, snapshotAt int64) bool {
	unshared, err := h.chatRepo.HasTaskAfter(ctx, link.SessionID, link.UserID, snapshotAt)
	if err != nil {
		h.logger.Warn("share link: could not tell whether the chat has unshared messages", "shareID", link.ShareID, "error", err)
		return false
	}
	return unshared
}

type fileAtCutoff struct {
	version int
	count   int
	meta    *artifact.VersionMetadata
}

func (c shareCutoff) fileVersion(ctx context.Context, artSvc *artifact.ScopedService, link *store.SharedLink, filename string) (fileAtCutoff, bool, error) {
	loc := artSvc.Resolve("", link.UserID, link.SessionID, filename)
	versions, err := artSvc.Inner.ListVersions(ctx, loc)
	if err != nil {
		return fileAtCutoff{}, false, err
	}
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		meta, metaErr := artSvc.Inner.GetVersionMetadata(ctx, loc, &v)
		if metaErr != nil {
			return fileAtCutoff{}, false, metaErr
		}
		if !c.limited || savedAtOrBefore(meta, c.at) {
			return fileAtCutoff{version: v, count: i + 1, meta: meta}, true, nil
		}
	}
	return fileAtCutoff{}, false, nil
}

func (h *shareLinkHandler) sharedArtifactAtCutoff(ctx context.Context, link *store.SharedLink, cutoff shareCutoff, info SharedArtifactInfo) (SharedArtifactInfo, bool) {
	if !cutoff.appliesTo(info.Filename) || savedBy(info.LastModified, cutoff.at) || h.artSvc == nil {
		return info, true
	}
	at, found, err := cutoff.fileVersion(ctx, h.artSvc, link, info.Filename)
	if err != nil {
		h.logger.Warn("share link: could not find the file version at the snapshot, leaving the file out",
			"shareID", link.ShareID, "error", err)
		return SharedArtifactInfo{}, false
	}
	if !found {
		return SharedArtifactInfo{}, false
	}
	return withVersion(info, at), true
}

func savedAtOrBefore(meta *artifact.VersionMetadata, cutoffMs int64) bool {
	return meta != nil && !meta.ModifiedAt.IsZero() && meta.ModifiedAt.UnixMilli() <= cutoffMs
}

func savedBy(lastModified *string, cutoffMs int64) bool {
	if lastModified == nil {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, *lastModified)
	if err != nil {
		return false
	}
	return t.UnixMilli() <= cutoffMs
}

func withVersion(info SharedArtifactInfo, at fileAtCutoff) SharedArtifactInfo {
	out := info
	version := at.version
	out.Version = &version
	count := at.count
	out.VersionCount = &count
	if at.meta == nil {
		return out
	}
	out.Size = at.meta.SizeBytes
	if at.meta.MIMEType != "" {
		out.MIMEType = at.meta.MIMEType
	}
	if !at.meta.ModifiedAt.IsZero() {
		s := at.meta.ModifiedAt.UTC().Format(time.RFC3339Nano)
		out.LastModified = &s
	}
	return out
}

func (h *shareLinkHandler) pinForkVersions(ctx context.Context, link *store.SharedLink, scope *shareArtifactScope, keys []string, cutoff shareCutoff) ([]string, map[string]int, error) {
	pinned := map[string]int{}
	kept := make([]string, 0, len(keys))
	for _, key := range keys {
		if version := scope.pinnedVersion(key); version != nil {
			pinned[key] = *version
			kept = append(kept, key)
			continue
		}
		if !cutoff.appliesTo(key) || h.artSvc == nil {
			kept = append(kept, key)
			continue
		}
		at, found, err := cutoff.fileVersion(ctx, h.artSvc, link, key)
		if err != nil {
			return nil, nil, err
		}
		if found {
			pinned[key] = at.version
			kept = append(kept, key)
		}
	}
	return kept, pinned, nil
}
