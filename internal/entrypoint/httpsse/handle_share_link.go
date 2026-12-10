// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

type shareLinkHandler struct {
	core         *entrypoint.GatewayCore
	linkRepo     *store.SharedLinkRepo
	linkUserRepo *store.SharedLinkUserRepo
	artifactRepo *store.SharedArtifactRepo
	sessRepo     *store.SessionRepo
	chatRepo     *store.ChatTaskRepo
	taskRepo     *store.TaskRepo
	eventRepo    *store.TaskEventRepo
	artSvc       *artifact.ScopedService
	userNotifier entrypoint.UserNotifier
	logger       *slog.Logger
}

type SharedLinkResponse struct {
	ID                    string   `json:"id"`
	SessionID             string   `json:"sessionId"`
	Title                 string   `json:"title"`
	IsPublic              bool     `json:"isPublic"`
	RequireAuthentication bool     `json:"requireAuthentication"`
	AllowedDomains        []string `json:"allowedDomains"`
	AccessType            string   `json:"accessType"`
	GeneralAccess         string   `json:"generalAccess"`
	CreatedTime           string   `json:"createdAt"`
	SnapshotTime          string   `json:"snapshotTime"`
	ShareURL              string   `json:"shareUrl"`

	HasUnsharedMessages *bool `json:"hasUnsharedMessages,omitempty"`
}

type ShareLinkItem struct {
	ID                    string   `json:"id"`
	SessionID             string   `json:"sessionId"`
	Title                 string   `json:"title"`
	IsPublic              bool     `json:"isPublic"`
	RequireAuthentication bool     `json:"requireAuthentication"`
	AllowedDomains        []string `json:"allowedDomains"`
	AccessType            string   `json:"accessType"`
	GeneralAccess         string   `json:"generalAccess"`
	CreatedTime           string   `json:"createdAt"`
	MessageCount          int      `json:"messageCount"`
}

type CreateShareLinkRequest struct {
	RequireAuthentication bool     `json:"requireAuthentication"`
	AllowedDomains        []string `json:"allowedDomains,omitempty"`
	GeneralAccess         string   `json:"generalAccess,omitempty"`
}

type UpdateShareLinkRequest struct {
	RequireAuthentication *bool     `json:"requireAuthentication"`
	AllowedDomains        *[]string `json:"allowedDomains"`
	GeneralAccess         *string   `json:"generalAccess"`
}

type ForkSharedChatResponse struct {
	SessionID   string `json:"sessionId"`
	SessionName string `json:"sessionName"`
	Message     string `json:"message"`
}

type AddShareUserRequest struct {
	UserEmail   string `json:"userEmail"`
	AccessLevel string `json:"accessLevel"`
}

type BatchAddShareUsersRequest struct {
	Shares        []AddShareUserRequest `json:"shares"`
	GeneralAccess string                `json:"generalAccess,omitempty"`
}

type SharedLinkUserInfo struct {
	ID                  string  `json:"id"`
	UserEmail           string  `json:"userEmail"`
	AccessLevel         string  `json:"accessLevel"`
	AddedAt             string  `json:"addedAt"`
	OriginalAccessLevel *string `json:"originalAccessLevel"`
	OriginalAddedAt     *string `json:"originalAddedAt"`

	HasUnsharedMessages *bool `json:"hasUnsharedMessages,omitempty"`
}

type ShareUsersResponse struct {
	ID            string               `json:"id"`
	OwnerEmail    string               `json:"ownerEmail"`
	Users         []SharedLinkUserInfo `json:"users"`
	GeneralAccess string               `json:"generalAccess"`
	CanManage     bool                 `json:"canManage"`
}

type BatchAddShareUsersResponse struct {
	AddedCount int                  `json:"addedCount"`
	Users      []SharedLinkUserInfo `json:"users"`
}

type BatchDeleteShareUsersRequest struct {
	UserEmails []string `json:"userEmails"`
}

type BatchDeleteShareUsersResponse struct {
	DeletedCount int `json:"deletedCount"`
}

type SharedWithMeItem struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	OwnerEmail  string  `json:"ownerEmail"`
	AccessLevel string  `json:"accessLevel"`
	SharedAt    string  `json:"sharedAt"`
	ShareURL    string  `json:"shareUrl"`
	SessionID   *string `json:"sessionId"`
	ViewedAt    *string `json:"viewedAt"`
}

type UpdateSnapshotRequest struct {
	UserEmail *string `json:"userEmail,omitempty"`
}

type UpdateSnapshotResponse struct {
	SnapshotTime string `json:"snapshotTime"`
}

type MarkShareViewedResponse struct {
	ViewedAt string `json:"viewedAt"`
}

type SuccessResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type SharedArtifactInfo struct {
	Filename     string  `json:"filename"`
	MIMEType     string  `json:"mimeType"`
	Size         int64   `json:"size"`
	LastModified *string `json:"lastModified"`
	Version      *int    `json:"version"`
	VersionCount *int    `json:"versionCount"`
	Description  *string `json:"description"`
	Source       *string `json:"source"`
}

type SharedSessionView struct {
	ID            string               `json:"id"`
	Title         string               `json:"title"`
	OwnerEmail    string               `json:"ownerEmail"`
	CreatedTime   string               `json:"createdAt"`
	AccessType    string               `json:"accessType"`
	GeneralAccess string               `json:"generalAccess"`
	Tasks         []map[string]any     `json:"tasks"`
	Artifacts     []SharedArtifactInfo `json:"artifacts"`
	TaskEvents    map[string]any       `json:"taskEvents"`
	IsOwner       bool                 `json:"isOwner"`
	SessionID     *string              `json:"sessionId"`
	SnapshotTime  *string              `json:"snapshotTime"`
	RevocationID  string               `json:"revocationId"`

	HasUnsharedMessages *bool                   `json:"hasUnsharedMessages,omitempty"`
	PreviewOf           *SharedSessionPreviewOf `json:"previewOf,omitempty"`
}

type SharedSessionPreviewOf struct {
	ID        string `json:"id"`
	UserEmail string `json:"userEmail"`
}

const (
	errShareLinkNotFound = "Share link not found"
	errInternal          = "internal error"
	errAccessDenied      = "Access denied"
	errNoChatAccess      = "You don't have access to this chat"

	errOnlyOwnerUpdatesSnapshot = "Only the owner can update the snapshot"
	errUnknownChatAccessLevel   = "accessLevel must be \"resource_viewer\" or \"resource_editor\""
	errBadGeneralAccess         = "generalAccess must be \"invited\" or \"organization\""

	headerWWWAuthenticate = "WWW-Authenticate"
	wwwAuthenticateBearer = "Bearer"

	errShareUserNotFound = "Share user not found"

	previewInviteeParam = "viewer"

	notifySourceChatShare = "chat_share"

	notifyShareActionLabel = "View shared chat"

	accessLevelViewer = "resource_viewer"
	accessLevelEditor = "resource_editor"

	sharedWithMeDefaultLimit = 100

	notifyPublishTimeout = 5 * time.Second
)

func (h *shareLinkHandler) resolveShareForRead(w http.ResponseWriter, r *http.Request, shareID, anonymousMessage string) (link *store.SharedLink, isOwner bool, ok bool) {
	link, err := h.linkRepo.GetByID(r.Context(), shareID)
	if err != nil {
		h.logger.Error("get share link", "error", err, "shareID", shareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return nil, false, false
	}
	if link == nil {
		writeError(w, http.StatusNotFound, errShareLinkNotFound)
		return nil, false, false
	}

	userID, userEmail := auth.UserIDFromContext(r.Context())
	isOwner = userID != "" && link.UserID == userID
	if isOwner {
		return link, true, true
	}
	if !h.enforceShareAccess(w, r, link, userID, userEmail, anonymousMessage) {
		return nil, false, false
	}
	return link, false, true
}

func (h *shareLinkHandler) enforceShareAccess(w http.ResponseWriter, r *http.Request, link *store.SharedLink, userID, userEmail, anonymousMessage string) bool {
	if userID == "" {
		w.Header().Set(headerWWWAuthenticate, wwwAuthenticateBearer)
		writeError(w, http.StatusUnauthorized, anonymousMessage)
		return false
	}
	ok, reason := h.checkAccess(r.Context(), link, userID, userEmail)
	if ok {
		return true
	}
	msg := errAccessDenied
	switch reason {
	case accessReasonDomainMismatch:
		msg = "Access restricted to authorized domains"
	case accessReasonInvalidEmail:
		msg = "Invalid email format"
	case accessReasonNotShared:
		msg = errNoChatAccess
	}
	writeError(w, http.StatusForbidden, msg)
	return false
}

func baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		scheme = proto
	}
	host := r.Host
	if fwdHost := r.Header.Get("X-Forwarded-Host"); fwdHost != "" {
		host = fwdHost
	}
	return fmt.Sprintf("%s://%s", scheme, host)
}

func buildShareURL(shareID string, r *http.Request) string {
	return fmt.Sprintf("%s/#/share/%s", strings.TrimRight(baseURL(r), "/"), shareID)
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func recipientKeyFromContext(ctx context.Context) string {
	userID, email := auth.UserIDFromContext(ctx)
	if key := normalizeEmail(email); key != "" {
		return key
	}
	return normalizeEmail(userID)
}

func shareOwnerEmail(ownerUserID string) string {
	return ownerUserID
}

func titleOrUntitled(t *string) string {
	if t == nil || strings.TrimSpace(*t) == "" {
		return "Untitled"
	}
	return *t
}

func formatAllowedDomains(domains []string) *string {
	cleaned := make([]string, 0, len(domains))
	for _, d := range domains {
		if v := strings.TrimSpace(d); v != "" {
			cleaned = append(cleaned, v)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	joined := strings.Join(cleaned, ",")
	return &joined
}

func validateDomainsList(domains []string) error {
	for _, d := range domains {
		v := strings.TrimSpace(d)
		if v == "" {
			continue
		}
		if strings.Contains(v, " ") || !strings.Contains(v, ".") {
			return fmt.Errorf("invalid domain: %q", d)
		}
	}
	return nil
}

func linkSnapshotTime(s *store.SharedLink) int64 {
	if s.SnapshotTime == 0 {
		return s.CreatedTime
	}
	return s.SnapshotTime
}

func sharedLinkToResponse(s *store.SharedLink, r *http.Request) SharedLinkResponse {
	return SharedLinkResponse{
		ID:                    s.ShareID,
		SessionID:             s.SessionID,
		Title:                 titleOrUntitled(s.Title),
		IsPublic:              s.IsPublic,
		RequireAuthentication: s.RequireAuthentication,
		AllowedDomains:        s.GetAllowedDomainsList(),
		AccessType:            s.GetAccessType(),
		GeneralAccess:         s.GeneralAccessOrDefault(),
		CreatedTime:           epochMsToISO8601(s.CreatedTime),
		SnapshotTime:          epochMsToISO8601(linkSnapshotTime(s)),
		ShareURL:              buildShareURL(s.ShareID, r),
	}
}

func sharedLinkUserToInfo(u *store.SharedLinkUser) SharedLinkUserInfo {
	return SharedLinkUserInfo{
		ID:                  u.ID,
		UserEmail:           u.UserEmail,
		AccessLevel:         u.AccessLevel,
		AddedAt:             epochMsToISO8601(u.AddedAt),
		OriginalAccessLevel: u.OriginalAccessLevel,
		OriginalAddedAt:     optionalISO8601(u.OriginalAddedAt),
	}
}

func emailToDomain(email string) string {
	if at := strings.LastIndex(email, "@"); at >= 0 {
		return strings.ToLower(email[at+1:])
	}
	return ""
}

const shareAPIPrefix = "/api/v1/share/"

func sharePathSegments(path string) []string {
	rest := strings.TrimPrefix(path, shareAPIPrefix)
	rest = strings.TrimSuffix(rest, "/")
	if rest == "" {
		return nil
	}
	return strings.Split(rest, "/")
}

func (h *shareLinkHandler) handleShareGetDispatch(w http.ResponseWriter, r *http.Request) {
	segs := sharePathSegments(r.URL.Path)

	switch {
	case len(segs) == 0:
		h.handleList(w, r)

	case len(segs) == 1 && segs[0] == "sharedWithMe":
		h.handleListSharedWithMe(w, r)

	case len(segs) == 2 && segs[0] == "link":
		r.SetPathValue("id", segs[1])
		h.handleGetBySession(w, r)

	case len(segs) == 2 && segs[1] == "users":
		r.SetPathValue("id", segs[0])
		h.handleListUsers(w, r)

	case len(segs) >= 3 && segs[1] == "artifacts":
		r.SetPathValue("id", segs[0])
		r.SetPathValue("filename", strings.Join(segs[2:], "/"))
		h.handleSharedArtifactContent(w, r)

	case len(segs) == 1:
		r.SetPathValue("id", segs[0])
		h.handleView(w, r)

	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (h *shareLinkHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if err := validatePathUUID(sessionID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	userID, _ := auth.UserIDFromContext(r.Context())
	if userID == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	sess, err := h.sessRepo.GetByID(r.Context(), sessionID)
	if err != nil {
		h.logger.Error("load session for share", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if sess == nil || sess.UserID != userID {
		writeError(w, http.StatusNotFound, fmt.Sprintf("Session %s not found or access denied", sessionID))
		return
	}

	existing, err := h.linkRepo.GetBySessionAndUser(r.Context(), sessionID, userID)
	if err != nil {
		h.logger.Error("check existing share", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if existing != nil {
		writeJSON(w, http.StatusOK, sharedLinkToResponse(existing, r))
		return
	}

	var req CreateShareLinkRequest
	if r.Body != nil {
		if decErr := decodeJSON(r, &req); decErr != nil && decErr.Error() != "EOF" {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	req.RequireAuthentication = true
	generalAccess := req.GeneralAccess
	if generalAccess != "" && !store.IsValidGeneralAccess(generalAccess) {
		writeError(w, http.StatusBadRequest, errBadGeneralAccess)
		return
	}

	if len(req.AllowedDomains) > 0 {
		if domErr := validateDomainsList(req.AllowedDomains); domErr != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid domains: %s", domErr.Error()))
			return
		}
	}

	title := "Untitled Session"
	if sess.Name != nil && strings.TrimSpace(*sess.Name) != "" {
		title = *sess.Name
	}

	link := &store.SharedLink{
		ShareID:               generateShareID(),
		SessionID:             sessionID,
		UserID:                userID,
		Title:                 &title,
		IsPublic:              true,
		RequireAuthentication: true,
		AllowedDomains:        formatAllowedDomains(req.AllowedDomains),
		GeneralAccess:         generalAccess,
	}

	if createErr := h.linkRepo.Create(r.Context(), link); createErr != nil {
		h.logger.Error("create share link", "error", createErr)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	created, err := h.linkRepo.GetByID(r.Context(), link.ShareID)
	if err != nil || created == nil {
		h.logger.Error("read created share link", "shareID", link.ShareID, "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}

	writeJSON(w, http.StatusCreated, sharedLinkToResponse(created, r))
}

func (h *shareLinkHandler) handleGetBySession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if err := validatePathUUID(sessionID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID, _ := auth.UserIDFromContext(r.Context())

	link, err := h.linkRepo.GetBySessionAndUser(r.Context(), sessionID, userID)
	if err != nil {
		h.logger.Error("get share by session", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if link == nil {
		writeError(w, http.StatusNotFound, "No share link found for this session")
		return
	}

	resp := sharedLinkToResponse(link, r)
	unshared := h.hasUnsharedMessages(r.Context(), link, linkSnapshotTime(link))
	resp.HasUnsharedMessages = &unshared
	writeJSON(w, http.StatusOK, resp)
}

func (h *shareLinkHandler) handleList(w http.ResponseWriter, r *http.Request) {
	userID, _ := auth.UserIDFromContext(r.Context())

	pageNumber := queryInt(r, "pageNumber", 1)
	pageSize := queryInt(r, "pageSize", 20)
	if pageNumber < 1 {
		pageNumber = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	offset := (pageNumber - 1) * pageSize

	links, err := h.linkRepo.ListByUser(r.Context(), userID, pageSize, offset)
	if err != nil {
		writeInternalError(w, h.logger, errInternal, "list shares", err)
		return
	}

	total := offset + len(links)

	items := make([]ShareLinkItem, 0, len(links))
	for _, l := range links {
		msgCount := 0
		if tasks, tErr := h.chatRepo.ListBySession(r.Context(), l.SessionID); tErr == nil {
			for _, t := range tasks {
				msgCount += countMessageBubbles(t.MessageBubbles)
			}
		}
		items = append(items, ShareLinkItem{
			ID:                    l.ShareID,
			SessionID:             l.SessionID,
			Title:                 titleOrUntitled(l.Title),
			IsPublic:              l.IsPublic,
			RequireAuthentication: l.RequireAuthentication,
			AllowedDomains:        l.GetAllowedDomainsList(),
			AccessType:            l.GetAccessType(),
			GeneralAccess:         l.GeneralAccessOrDefault(),
			CreatedTime:           epochMsToISO8601(l.CreatedTime),
			MessageCount:          msgCount,
		})
	}

	writeJSON(w, http.StatusOK, PaginatedResponse[ShareLinkItem]{
		Data: items,
		Meta: PaginationMeta{Pagination: newPaginationInfo(pageNumber, pageSize, total)},
	})
}

func countMessageBubbles(bubbles string) int {
	if bubbles == "" {
		return 0
	}
	var arr []any
	if err := json.Unmarshal([]byte(bubbles), &arr); err != nil {
		return 0
	}
	return len(arr)
}

func (h *shareLinkHandler) handleListSharedWithMe(w http.ResponseWriter, r *http.Request) {
	email := recipientKeyFromContext(r.Context())
	if email == "" {
		writeJSON(w, http.StatusOK, unpagedResponse([]SharedWithMeItem{}))
		return
	}

	if hasPaginationParams(r) {
		page, pageSize, pageErr := parsePagination(r)
		if pageErr != nil {
			writeError(w, http.StatusBadRequest, pageErr.Error())
			return
		}
		items, err := h.listSharedWithMeItems(r.Context(), email, pageSize, (page-1)*pageSize, r)
		if err != nil {
			writeInternalError(w, h.logger, errInternal, "list shared-with-me page", err)
			return
		}
		total, err := h.linkRepo.CountSharedWithUser(r.Context(), email)
		if err != nil {
			writeInternalError(w, h.logger, errInternal, "count shared-with-me", err)
			return
		}
		writeJSON(w, http.StatusOK, PaginatedResponse[SharedWithMeItem]{
			Data: nonNilList(items),
			Meta: PaginationMeta{Pagination: newPaginationInfo(page, pageSize, total)},
		})
		return
	}

	items, err := h.listSharedWithMeItems(r.Context(), email, sharedWithMeDefaultLimit, 0, r)
	if err != nil {
		writeInternalError(w, h.logger, errInternal, "list shared-with-me", err)
		return
	}

	total, err := h.linkRepo.CountSharedWithUser(r.Context(), email)
	if err != nil {
		writeInternalError(w, h.logger, errInternal, "count shared-with-me", err)
		return
	}
	writeJSON(w, http.StatusOK, PaginatedResponse[SharedWithMeItem]{
		Data: nonNilList(items),
		Meta: PaginationMeta{Pagination: newPaginationInfo(1, sharedWithMeDefaultLimit, total)},
	})
}

func (h *shareLinkHandler) listSharedWithMeItems(ctx context.Context, userEmail string, limit, offset int, r *http.Request) ([]SharedWithMeItem, error) {
	rows, err := h.linkRepo.ListSharedWithUser(ctx, userEmail, limit, offset)
	if err != nil {
		return nil, err
	}
	items := make([]SharedWithMeItem, 0, len(rows))
	for _, row := range rows {
		item := SharedWithMeItem{
			ID:          row.ShareID,
			Title:       titleOrUntitled(row.Title),
			OwnerEmail:  shareOwnerEmail(row.OwnerUserID),
			AccessLevel: row.AccessLevel,
			SharedAt:    epochMsToISO8601(row.AddedAt),
			ShareURL:    buildShareURL(row.ShareID, r),
			ViewedAt:    optionalISO8601(row.ViewedAt),
		}
		if row.AccessLevel == accessLevelEditor {
			item = h.withEditorSession(ctx, item, row.SessionID)
		}
		items = append(items, item)
	}
	return items, nil
}

func (h *shareLinkHandler) withEditorSession(ctx context.Context, item SharedWithMeItem, sessionID string) SharedWithMeItem {
	out := item
	sid := sessionID
	out.SessionID = &sid
	if sess, err := h.sessRepo.GetByID(ctx, sessionID); err == nil && sess != nil && sess.Name != nil && *sess.Name != "" {
		out.Title = *sess.Name
	}
	return out
}

func (h *shareLinkHandler) handleView(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	link, isOwner, ok := h.resolveShareForRead(w, r, shareID, "Authentication required to view this shared session")
	if !ok {
		return
	}
	userID, _ := auth.UserIDFromContext(r.Context())
	reader, err := h.readerView(r, link, isOwner)
	if err != nil {
		h.writeReaderViewError(w, err, "read viewer cutoff for share")
		return
	}
	cutoff := reader.cutoff

	tasks, err := h.chatRepo.ListBySession(r.Context(), link.SessionID)
	if err != nil {
		writeInternalError(w, h.logger, errInternal, "list chat tasks for share", err)
		return
	}
	filtered := cutoff.visibleTasks(link, tasks)

	anonymized := make([]map[string]any, 0, len(filtered))
	for _, t := range filtered {
		anonymized = append(anonymized, anonymizeChatTask(t))
	}

	artifacts := h.listSharedArtifacts(r.Context(), link, h.scopeFromLoadedTasks(userID, link, filtered), cutoff)

	resp := SharedSessionView{
		ID:            link.ShareID,
		Title:         titleOrUntitled(link.Title),
		CreatedTime:   epochMsToISO8601(link.CreatedTime),
		AccessType:    link.GetAccessType(),
		GeneralAccess: link.GeneralAccessOrDefault(),
		RevocationID:  shareRevocationID(link.ShareID),
		Tasks:         anonymized,
		Artifacts:     artifacts,
		TaskEvents:    h.buildSharedTaskEvents(r.Context(), filtered),
		IsOwner:       isOwner,
		OwnerEmail:    shareOwnerEmail(link.UserID),
	}
	if isOwner {
		sid := link.SessionID
		resp.SessionID = &sid
		unshared := h.hasMessagesAfter(r.Context(), link, cutoff)
		resp.HasUnsharedMessages = &unshared
		if reader.previewOf != nil {
			resp.PreviewOf = &SharedSessionPreviewOf{ID: reader.previewOf.ID, UserEmail: reader.previewOf.UserEmail}
		}
	}
	resp.SnapshotTime = cutoff.iso()

	writeJSON(w, http.StatusOK, resp)
}

var pathTraversalRE = regexp.MustCompile(`(?:^|[/\\])\.\.(?:[/\\]|$)`)

func (h *shareLinkHandler) handleSharedArtifactContent(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	filename := r.PathValue("filename")

	if filename == "" ||
		strings.HasPrefix(filename, "/") ||
		strings.HasPrefix(filename, "\\") ||
		strings.ContainsRune(filename, '\x00') ||
		pathTraversalRE.MatchString(filename) ||
		path.Clean(filename) != filename {
		writeError(w, http.StatusBadRequest, "Invalid filename")
		return
	}

	link, scope, cutoff, ok := h.resolveSharedArtifactAccess(w, r, shareID, filename)
	if !ok {
		return
	}

	artifacts := h.listSharedArtifactsExcept(r.Context(), link, func(name string) bool { return name != filename }, cutoff)
	var artInfo *SharedArtifactInfo
	for i := range artifacts {
		if artifacts[i].Filename == filename {
			artInfo = &artifacts[i]
			break
		}
	}
	if artInfo == nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("Artifact %q not found in shared session", filename))
		return
	}
	if h.artSvc == nil {
		writeError(w, http.StatusNotFound, "Artifact content not found")
		return
	}

	loc := h.artSvc.Resolve("", link.UserID, link.SessionID, filename)
	version := scope.pinnedVersion(filename)
	if version == nil && cutoff.appliesTo(filename) {
		version = artInfo.Version
	}
	content, mimeType, loadErr := h.artSvc.Inner.Load(r.Context(), loc, version)
	if loadErr != nil {
		h.logger.Error("load shared artifact", "error", loadErr, "filename", filename)
		writeError(w, http.StatusInternalServerError, artifactLoadFailedMsg)
		return
	}
	if content == nil {
		writeError(w, http.StatusNotFound, "Artifact content not found")
		return
	}

	if mimeType == "" {
		if artInfo.MIMEType != "" {
			mimeType = artInfo.MIMEType
		} else {
			mimeType = "application/octet-stream"
		}
	}

	safeName := stripControlChars(path.Base(filename))
	contentType, inline := artifact.InlineContentType(mimeType)
	dispositionType := "inline"
	if !inline {
		contentType = mimeType
		dispositionType = "attachment"
		w.Header().Set("Content-Security-Policy", "sandbox")
	}
	disposition := fmt.Sprintf("%s; filename=%q", dispositionType, safeName)
	if !isASCII(safeName) {
		disposition += fmt.Sprintf(`; filename*=UTF-8''%s`, url.PathEscape(safeName))
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

func (h *shareLinkHandler) resolveSharedArtifactAccess(w http.ResponseWriter, r *http.Request, shareID, filename string) (*store.SharedLink, *shareArtifactScope, shareCutoff, bool) {
	link, isOwner, ok := h.resolveShareForRead(w, r, shareID, "Authentication required to access this artifact")
	if !ok {
		return nil, nil, noShareCutoff, false
	}
	reader, err := h.readerView(r, link, isOwner)
	if err != nil {
		h.writeReaderViewError(w, err, "read viewer cutoff for shared artifact")
		return nil, nil, noShareCutoff, false
	}
	scope, ok := h.admitSharedArtifact(w, r, link, filename, reader.cutoff)
	return link, scope, reader.cutoff, ok
}

func (h *shareLinkHandler) admitSharedArtifact(w http.ResponseWriter, r *http.Request, link *store.SharedLink, filename string, cutoff shareCutoff) (*shareArtifactScope, bool) {
	userID, _ := auth.UserIDFromContext(r.Context())
	scope := h.scopeFromStoredTasks(r.Context(), userID, link, cutoff)
	refused := scope.refuses(r.Context(), filename)
	if failure := scope.unavailable(); failure != nil {
		h.logger.Error("shared artifact: could not decide whether the shared session references the file",
			"shareID", link.ShareID, "userID", userID, "error", failure)
		writeError(w, http.StatusInternalServerError, errInternal)
		return nil, false
	}
	if refused {
		h.logger.Warn("shared artifact refused: user-scoped file not referenced by the shared session", "shareID", link.ShareID, "userID", userID)
		writeError(w, http.StatusNotFound, artifactNotFoundMsg)
		return nil, false
	}
	return scope, true
}

func stripControlChars(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			continue
		}
		b = append(b, c)
	}
	return string(b)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func chatTaskA2AID(t *store.ChatTask) string {
	if t.TaskMetadata != nil && *t.TaskMetadata != "" {
		var meta map[string]any
		if err := json.Unmarshal([]byte(*t.TaskMetadata), &meta); err == nil {
			if tid, ok := meta["taskId"].(string); ok && tid != "" {
				return tid
			}
			if tid, ok := meta["task_id"].(string); ok && tid != "" {
				return tid
			}
		}
	}
	return t.ID
}

func anonymizeChatTask(t *store.ChatTask) map[string]any {
	var bubbles any = []any{}
	if t.MessageBubbles != "" {
		var arr []map[string]any
		if err := json.Unmarshal([]byte(t.MessageBubbles), &arr); err == nil {
			for _, b := range arr {
				if m, ok := b["metadata"].(map[string]any); ok {
					delete(m, "userId")
					delete(m, "sessionId")
				}
			}
			bubbles = arr
		}
	}

	workflowTaskID := chatTaskA2AID(t)
	var taskMetadata any
	if t.TaskMetadata != nil && *t.TaskMetadata != "" {
		var meta map[string]any
		if err := json.Unmarshal([]byte(*t.TaskMetadata), &meta); err == nil {
			taskMetadata = meta
		} else {
			taskMetadata = *t.TaskMetadata
		}
	}

	return map[string]any{
		"id":             t.ID,
		"sessionId":      anonymizeSessionID(t.SessionID),
		"userId":         "anonymous",
		"userMessage":    t.UserMessage,
		"messageBubbles": bubbles,
		"taskMetadata":   taskMetadata,
		"createdAt":      epochMsToISO8601(t.CreatedTime),
		"updatedAt":      optionalISO8601(t.UpdatedTime),
		"workflowTaskId": workflowTaskID,
	}
}

func anonymizeSessionID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return fmt.Sprintf("session_%x", sum[:8])
}

func (h *shareLinkHandler) listSharedArtifacts(ctx context.Context, link *store.SharedLink, scope *shareArtifactScope, cutoff shareCutoff) []SharedArtifactInfo {
	out := h.listSharedArtifactsExcept(ctx, link, func(filename string) bool { return scope.refuses(ctx, filename) }, cutoff)
	if failure := scope.unavailable(); failure != nil {
		h.logger.Warn("list shared artifacts: user-scoped files left out, could not decide whether the shared session references them",
			"shareID", link.ShareID, "userID", scope.requester, "error", failure)
	}
	return out
}

func (h *shareLinkHandler) listSharedArtifactsExcept(ctx context.Context, link *store.SharedLink, leaveOut func(filename string) bool, cutoff shareCutoff) []SharedArtifactInfo {
	userID, sessionID := link.UserID, link.SessionID
	if h.artSvc == nil {
		return []SharedArtifactInfo{}
	}
	infos, err := listScopeArtifactInfos(ctx, h.artSvc, userID, sessionID)
	if err != nil {
		h.logger.Warn("list shared artifacts", "error", err, "userID", userID, "sessionID", sessionID)
		return []SharedArtifactInfo{}
	}
	out := make([]SharedArtifactInfo, 0, len(infos))
	for _, info := range infos {
		if leaveOut(info.Filename) {
			continue
		}
		shared := SharedArtifactInfo{
			Filename:     info.Filename,
			Size:         info.Size,
			LastModified: info.LastModified,
			Version:      info.Version,
			VersionCount: info.VersionCount,
			Description:  info.Description,
			Source:       info.Source,
		}
		if info.MIMEType != nil {
			shared.MIMEType = *info.MIMEType
		}
		visible, ok := h.sharedArtifactAtCutoff(ctx, link, cutoff, shared)
		if !ok {
			continue
		}
		out = append(out, visible)
	}
	return out
}

func (h *shareLinkHandler) buildSharedTaskEvents(ctx context.Context, tasks []*store.ChatTask) map[string]any {
	if h.taskRepo == nil || h.eventRepo == nil || len(tasks) == 0 {
		return nil
	}
	seeds := make([]string, 0, len(tasks))
	for _, t := range tasks {
		seeds = append(seeds, chatTaskA2AID(t))
	}
	entries, _, err := collectTaskEvents(ctx, h.taskRepo, h.eventRepo, seeds, false, h.logger)
	if err != nil {
		h.logger.Error("build shared task events", "error", err)
		return nil
	}
	out := make(map[string]any, len(entries))
	for id, entry := range entries {
		if evts, ok := entry["events"].([]map[string]any); ok && len(evts) == 0 {
			continue
		}
		out[id] = entry
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (h *shareLinkHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	userID, _ := auth.UserIDFromContext(r.Context())

	link, err := h.linkRepo.GetByID(r.Context(), shareID)
	if err != nil {
		h.logger.Error("get share for update", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if link == nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("Share link %s not found", shareID))
		return
	}
	if link.UserID != userID {
		writeError(w, http.StatusForbidden, "Not authorized to modify this share link")
		return
	}

	var req UpdateShareLinkRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.AllowedDomains != nil {
		wantAuth := link.RequireAuthentication
		if req.RequireAuthentication != nil {
			wantAuth = *req.RequireAuthentication
		}
		if len(*req.AllowedDomains) > 0 && !wantAuth {
			writeError(w, http.StatusBadRequest, "Domain restrictions require authentication to be enabled")
			return
		}
		if len(*req.AllowedDomains) > 0 {
			if err := validateDomainsList(*req.AllowedDomains); err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid domains: %s", err.Error()))
				return
			}
		}
		link.AllowedDomains = formatAllowedDomains(*req.AllowedDomains)
	}
	if req.RequireAuthentication != nil {
		link.RequireAuthentication = *req.RequireAuthentication
	}
	wasOpenToOrganization := openToOrganization(link)
	if req.GeneralAccess != nil {
		if !store.IsValidGeneralAccess(*req.GeneralAccess) {
			writeError(w, http.StatusBadRequest, errBadGeneralAccess)
			return
		}
		link.GeneralAccess = *req.GeneralAccess
	}

	if err := h.linkRepo.Update(r.Context(), link, req.GeneralAccess); err != nil {
		h.logger.Error("update share", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if wasOpenToOrganization && (!openToOrganization(link) || req.AllowedDomains != nil) {
		h.pushOrganizationRevoked(link.ShareID)
	}

	writeJSON(w, http.StatusOK, sharedLinkToResponse(link, r))
}

func (h *shareLinkHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	userID, _ := auth.UserIDFromContext(r.Context())

	link, err := h.linkRepo.GetByID(r.Context(), shareID)
	if err != nil {
		h.logger.Error("get share for delete", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if link == nil {
		writeError(w, http.StatusNotFound, errShareLinkNotFound)
		return
	}
	if link.UserID != userID {
		writeError(w, http.StatusForbidden, "Not authorized to delete this share link")
		return
	}

	recipients, err := h.linkUserRepo.ListByShareID(r.Context(), shareID)
	if err != nil {
		h.logger.Warn("list share users before delete; recipients will not be told", "shareID", shareID, "error", err)
	}

	_ = h.artifactRepo.DeleteByShareID(r.Context(), shareID)

	if err := h.linkRepo.SoftDelete(r.Context(), shareID); err != nil {
		h.logger.Error("soft delete share", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	h.pushShareRevoked(link, recipientEmails(recipients))
	if openToOrganization(link) {
		h.pushOrganizationRevoked(link.ShareID)
	}

	writeJSON(w, http.StatusOK, SuccessResponse{Success: true, Message: "Share link deleted successfully"})
}

func (h *shareLinkHandler) handleFork(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	userID, userEmail := auth.UserIDFromContext(r.Context())
	if userID == "" {
		w.Header().Set(headerWWWAuthenticate, wwwAuthenticateBearer)
		writeError(w, http.StatusUnauthorized, "Authentication required to fork this chat")
		return
	}

	link, err := h.linkRepo.GetByID(r.Context(), shareID)
	if err != nil || link == nil {
		writeError(w, http.StatusNotFound, errShareLinkNotFound)
		return
	}

	if link.UserID != userID {
		ok, _ := h.checkAccess(r.Context(), link, userID, userEmail)
		if !ok {
			writeError(w, http.StatusForbidden, errAccessDenied)
			return
		}
	}

	origSession, err := h.sessRepo.GetByID(r.Context(), link.SessionID)
	if err != nil || origSession == nil {
		writeError(w, http.StatusNotFound, "original session not found")
		return
	}

	allTasks, err := h.chatRepo.ListBySession(r.Context(), link.SessionID)
	if err != nil {
		writeInternalError(w, h.logger, errInternal, "list tasks for fork", err)
		return
	}
	cutoff, err := h.viewerCutoff(r.Context(), link, userEmail)
	if err != nil {
		writeInternalError(w, h.logger, errInternal, "read viewer cutoff for fork", err)
		return
	}
	origTasks := cutoff.visibleTasks(link, allTasks)
	if len(origTasks) == 0 {
		writeError(w, http.StatusNotFound, "No messages found in the shared session")
		return
	}

	artifactKeys, pinned, err := h.planForkArtifacts(r.Context(), link, userID, origTasks, cutoff)
	if err != nil {
		h.logger.Error("fork: could not decide which files of the shared session to copy", "shareID", shareID, "userID", userID, "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}

	title := titleOrUntitled(link.Title) + " (forked)"
	newSessionID := idgen.New()
	newSession := &store.Session{
		ID:     newSessionID,
		Name:   &title,
		UserID: userID,
	}
	if createErr := h.sessRepo.Create(r.Context(), newSession); createErr != nil {
		h.logger.Error("create forked session", "error", createErr)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}

	now := time.Now().UnixMilli()
	for _, t := range origTasks {
		forked := &store.ChatTask{
			ID:             idgen.New(),
			SessionID:      newSessionID,
			UserID:         userID,
			UserMessage:    t.UserMessage,
			MessageBubbles: t.MessageBubbles,
			TaskMetadata:   forkedTaskMetadata(t, link.SessionID, link.UserID),
			CreatedTime:    now,
		}
		if err := h.chatRepo.Create(r.Context(), forked); err != nil {
			h.logger.Warn("copy chat task during fork", "error", err)
		}
	}

	copySessionArtifacts(r.Context(), forkCopy{
		artSvc:    h.artSvc,
		srcUserID: link.UserID, srcSessionID: link.SessionID,
		dstUserID: userID, dstSessionID: newSessionID,
		logger: h.logger,
	}, artifactKeys, pinned)

	writeJSON(w, http.StatusOK, ForkSharedChatResponse{
		SessionID:   newSessionID,
		SessionName: title,
		Message:     fmt.Sprintf("Chat forked successfully with %d messages", len(origTasks)),
	})
}

func (h *shareLinkHandler) planForkArtifacts(ctx context.Context, link *store.SharedLink, forker string, tasks []*store.ChatTask, cutoff shareCutoff) ([]string, map[string]int, error) {
	scope := h.scopeFromLoadedTasks(forker, link, tasks)
	keys, leftOut, err := forkableArtifacts(ctx, h.artSvc, link.UserID, link.SessionID, func(filename string) bool {
		return scope.refuses(ctx, filename)
	})
	if err == nil {
		err = scope.unavailable()
	}
	if err != nil {
		return nil, nil, err
	}
	if leftOut > 0 {
		h.logger.Debug("fork left out user-scoped files the shared session does not reference", "shareID", link.ShareID, "userID", forker, "count", leftOut)
	}
	return h.pinForkVersions(ctx, link, scope, keys, cutoff)
}

func forkedTaskMetadata(src *store.ChatTask, origSessionID, origOwnerID string) *string {
	newTaskID := idgen.New()
	meta := map[string]any{
		"taskId":                      newTaskID,
		"forkedFrom":                  src.ID,
		"forkedFromSessionId":         origSessionID,
		entrypoint.ForkedFromOwnerKey: origOwnerID,
	}
	if src.TaskMetadata != nil && *src.TaskMetadata != "" {
		var existing map[string]any
		if err := json.Unmarshal([]byte(*src.TaskMetadata), &existing); err == nil {
			delete(existing, "task_id")
			maps.DeleteFunc(existing, func(key string, _ any) bool { return entrypoint.IsForkMarkerKey(key) })
			for k, v := range existing {
				if k == "status" {
					continue
				}
				if _, reserved := meta[k]; !reserved {
					meta[k] = v
				}
			}
		}
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

func (h *shareLinkHandler) handleUpdateSnapshot(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	userID, _ := auth.UserIDFromContext(r.Context())

	link, err := h.linkRepo.GetByID(r.Context(), shareID)
	if err != nil {
		h.logger.Error("get share for snapshot", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if link == nil {
		writeError(w, http.StatusNotFound, errShareLinkNotFound)
		return
	}

	var req UpdateSnapshotRequest
	if r.ContentLength != 0 && r.Body != nil {
		if decodeErr := decodeJSON(r, &req); decodeErr != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	if userID == "" || link.UserID != userID {
		writeError(w, http.StatusForbidden, notOwnerSnapshotMessage(userID))
		return
	}
	if req.UserEmail != nil {
		h.markRecipientUpdated(w, r, shareID, *req.UserEmail)
		return
	}

	newTime := time.Now().UnixMilli()
	ok, updErr := h.linkRepo.UpdateLinkSnapshotTime(r.Context(), shareID, newTime)
	if updErr != nil {
		h.logger.Error("update link snapshot", "error", updErr, "shareID", shareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errShareLinkNotFound)
		return
	}
	writeJSON(w, http.StatusOK, UpdateSnapshotResponse{SnapshotTime: epochMsToISO8601(newTime)})
}

func (h *shareLinkHandler) markRecipientUpdated(w http.ResponseWriter, r *http.Request, shareID, email string) {
	targetEmail := normalizeEmail(email)
	if targetEmail == "" {
		writeError(w, http.StatusBadRequest, "userEmail is required")
		return
	}
	newTime := time.Now().UnixMilli()
	ok, err := h.linkUserRepo.UpdateSnapshotTime(r.Context(), shareID, targetEmail, newTime)
	if err != nil {
		h.logger.Error("update snapshot", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errShareUserNotFound)
		return
	}
	writeJSON(w, http.StatusOK, UpdateSnapshotResponse{SnapshotTime: epochMsToISO8601(newTime)})
}

func (h *shareLinkHandler) handleMarkShareViewed(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	lookup := recipientKeyFromContext(r.Context())
	if lookup == "" {
		writeError(w, http.StatusUnauthorized, "Authentication required")
		return
	}

	viewedAt := time.Now().UnixMilli()
	ok, err := h.linkUserRepo.MarkViewed(r.Context(), shareID, lookup, viewedAt)
	if err != nil {
		h.logger.Error("mark share viewed", "shareID", shareID, "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errShareUserNotFound)
		return
	}

	writeJSON(w, http.StatusOK, MarkShareViewedResponse{ViewedAt: epochMsToISO8601(viewedAt)})
}

func (h *shareLinkHandler) handleListUsers(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	userID, _ := auth.UserIDFromContext(r.Context())

	link, err := h.linkRepo.GetByID(r.Context(), shareID)
	if err != nil {
		writeInternalError(w, h.logger, errInternal, "get share link", err)
		return
	}
	if link == nil {
		writeError(w, http.StatusNotFound, errShareLinkNotFound)
		return
	}
	if userID == "" || link.UserID != userID {
		writeError(w, http.StatusForbidden, "Not authorized to view share users")
		return
	}

	users, err := h.linkUserRepo.ListByShareID(r.Context(), shareID)
	if err != nil {
		writeInternalError(w, h.logger, errInternal, "list share users", err)
		return
	}

	ownerEmail := link.UserID
	if sess, sErr := h.sessRepo.GetByID(r.Context(), link.SessionID); sErr == nil && sess != nil {
		ownerEmail = sess.UserID
	}

	infos := make([]SharedLinkUserInfo, 0, len(users))
	for i := range users {
		info := sharedLinkUserToInfo(&users[i])
		unshared := h.hasMessagesAfter(r.Context(), link, inviteeCutoff(&users[i]))
		info.HasUnsharedMessages = &unshared
		infos = append(infos, info)
	}

	writeJSON(w, http.StatusOK, ShareUsersResponse{
		ID:            shareID,
		OwnerEmail:    ownerEmail,
		Users:         infos,
		GeneralAccess: link.GeneralAccessOrDefault(),
		CanManage:     true,
	})
}

func (h *shareLinkHandler) handleAddUsers(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	userID, _ := auth.UserIDFromContext(r.Context())

	link, err := h.linkRepo.GetByID(r.Context(), shareID)
	if err != nil || link == nil {
		writeError(w, http.StatusNotFound, errShareLinkNotFound)
		return
	}
	if link.UserID != userID {
		writeError(w, http.StatusForbidden, "Not authorized to add share users")
		return
	}

	var req BatchAddShareUsersRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.GeneralAccess != "" && !store.IsValidGeneralAccess(req.GeneralAccess) {
		writeError(w, http.StatusBadRequest, errBadGeneralAccess)
		return
	}
	if !knownChatAccessLevels(req.Shares) {
		writeError(w, http.StatusBadRequest, errUnknownChatAccessLevel)
		return
	}
	if req.GeneralAccess != "" {
		if err := h.linkRepo.SetGeneralAccessIfUnset(r.Context(), shareID, req.GeneralAccess); err != nil {
			h.logger.Error("keep general access before adding share users", "shareID", shareID, "error", err)
			writeError(w, http.StatusInternalServerError, errInternal)
			return
		}
	}

	added := make([]SharedLinkUserInfo, 0, len(req.Shares))
	for _, s := range req.Shares {
		email := strings.ToLower(strings.TrimSpace(s.UserEmail))
		if email == "" || store.IsReservedInviteeEmail(email) {
			continue
		}
		if info, ok := h.addOrChangeShareUser(r, link, email, chatAccessLevel(s.AccessLevel), userID); ok {
			added = append(added, info)
		}
	}

	writeJSON(w, http.StatusOK, BatchAddShareUsersResponse{
		AddedCount: len(added),
		Users:      added,
	})
}

const shareEventChatShared = "chat_shared"

const shareReasonShared = "shared"

const shareReasonRevoked = "revoked"

const shareReasonAccessChanged = "access_changed"

func chatAccessLevel(requested string) string {
	if requested == "" {
		return accessLevelViewer
	}
	return requested
}

func knownChatAccessLevels(shares []AddShareUserRequest) bool {
	for _, s := range shares {
		switch chatAccessLevel(s.AccessLevel) {
		case accessLevelViewer, accessLevelEditor:
		default:
			return false
		}
	}
	return true
}

func (h *shareLinkHandler) addOrChangeShareUser(r *http.Request, link *store.SharedLink, email, level, ownerUserID string) (SharedLinkUserInfo, bool) {
	existing, err := h.linkUserRepo.GetByShareAndEmail(r.Context(), link.ShareID, email)
	if err != nil {
		h.logger.Error("lookup existing share user", "error", err)
		return SharedLinkUserInfo{}, false
	}
	if existing != nil {
		return h.changeShareUserLevel(r.Context(), link, existing, level)
	}

	u := &store.SharedLinkUser{
		ShareID:       link.ShareID,
		UserEmail:     email,
		AccessLevel:   level,
		AddedByUserID: ownerUserID,
	}
	if _, addErr := h.linkUserRepo.Add(r.Context(), u); addErr != nil {
		h.logger.Error("add share user", "error", addErr)
		return SharedLinkUserInfo{}, false
	}
	h.notifyShared(r.Context(), link, email, level, ownerUserID, r)
	h.pushShareEvent(link, email, level, shareReasonShared, u.AddedAt)
	return sharedLinkUserToInfo(u), true
}

func (h *shareLinkHandler) changeShareUserLevel(ctx context.Context, link *store.SharedLink, existing *store.SharedLinkUser, level string) (SharedLinkUserInfo, bool) {
	if existing.AccessLevel == level {
		return SharedLinkUserInfo{}, false
	}
	updated, err := h.linkUserRepo.UpdateAccessLevel(ctx, link.ShareID, existing.UserEmail, level)
	if err != nil {
		h.logger.Error("update share user access", "error", err)
		return SharedLinkUserInfo{}, false
	}
	if updated == nil {
		return SharedLinkUserInfo{}, false
	}
	h.pushShareEvent(link, existing.UserEmail, level, shareReasonAccessChanged, updated.AddedAt)
	return sharedLinkUserToInfo(updated), true
}

type chatSharedEvent struct {
	ShareID      string  `json:"shareId,omitempty"`
	RevocationID string  `json:"revocationId,omitempty"`
	Title        string  `json:"title,omitempty"`
	OwnerEmail   string  `json:"ownerEmail,omitempty"`
	AccessLevel  string  `json:"accessLevel,omitempty"`
	SessionID    *string `json:"sessionId,omitempty"`
	SharedAt     string  `json:"sharedAt,omitempty"`
	Reason       string  `json:"reason"`
}

func (h *shareLinkHandler) notifyShared(ctx context.Context, link *store.SharedLink, recipientEmail, accessLevel, ownerUserID string, r *http.Request) {
	if recipientEmail == strings.ToLower(strings.TrimSpace(ownerUserID)) {
		return
	}
	if reg := h.core.Services().FeatureRegistry(); reg == nil || !reg.IsEnabled(features.KeyNotifyService) {
		return
	}

	shareURL := buildShareURL(link.ShareID, r)
	title := titleOrUntitled(link.Title)
	metadata := map[string]any{
		"share_id":     link.ShareID,
		"share_url":    shareURL,
		"owner_email":  ownerUserID,
		"access_level": accessLevel,
		"link_label":   notifyShareActionLabel,
	}
	if accessLevel == accessLevelEditor {
		metadata["session_id"] = link.SessionID
	}
	req := a2a.NotifyRequest{
		RequestID:       idgen.New(),
		RecipientUserID: recipientEmail,
		Mode:            a2a.NotifyModeNotify,
		SenderUserID:    ownerUserID,
		SenderAgent:     notifySourceChatShare,
		Category:        a2a.CategoryChatShare,
		Title:           ownerUserID + " shared a chat with you",
		Message:         fmt.Sprintf("%q\n%s", title, shareURL),
		Metadata:        metadata,
	}
	pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyPublishTimeout)
	defer cancel()

	if err := h.core.PublishNotification(pubCtx, recipientEmail, req); err != nil {
		h.logger.Warn("share notification publish failed", "shareID", link.ShareID, "error", err)
		return
	}
	h.logger.Debug("share notification published", "shareID", link.ShareID)
}

func (h *shareLinkHandler) pushShareEvent(link *store.SharedLink, recipientEmail, accessLevel, reason string, addedAt int64) {
	if h.userNotifier == nil {
		return
	}
	if recipientEmail == normalizeEmail(link.UserID) {
		return
	}
	evt := chatSharedEvent{
		ShareID:     link.ShareID,
		Title:       titleOrUntitled(link.Title),
		OwnerEmail:  link.UserID,
		AccessLevel: accessLevel,
		Reason:      reason,
	}
	if accessLevel == accessLevelEditor {
		sid := link.SessionID
		evt.SessionID = &sid
	}
	if addedAt > 0 {
		evt.SharedAt = epochMsToISO8601(addedAt)
	}
	if err := h.userNotifier.SendUserNotification(recipientEmail, shareEventChatShared, evt); err != nil {
		h.logger.Warn("push chat_shared event failed", "shareID", link.ShareID, "error", err)
	}
}

func invitedAmong(invitees []store.SharedLinkUser, emails []string) []string {
	invited := make(map[string]bool, len(invitees))
	for _, u := range invitees {
		invited[normalizeEmail(u.UserEmail)] = true
	}
	out := make([]string, 0, len(emails))
	for _, email := range emails {
		if e := normalizeEmail(email); invited[e] {
			invited[e] = false
			out = append(out, e)
		}
	}
	return out
}

func (h *shareLinkHandler) pushShareRevoked(link *store.SharedLink, recipientEmails []string) {
	for _, email := range recipientEmails {
		h.pushShareEvent(link, normalizeEmail(email), "", shareReasonRevoked, 0)
	}
}

type shareRevocationBroadcaster interface {
	broadcastShareRevocation(eventType string, data any) error
}

func shareRevocationID(shareID string) string {
	sum := sha256.Sum256([]byte("share-revocation:" + shareID))
	return hex.EncodeToString(sum[:])
}

func (h *shareLinkHandler) pushOrganizationRevoked(shareID string) {
	broadcaster, ok := h.userNotifier.(shareRevocationBroadcaster)
	if !ok {
		return
	}
	evt := chatSharedEvent{RevocationID: shareRevocationID(shareID), Reason: shareReasonRevoked}
	if err := broadcaster.broadcastShareRevocation(shareEventChatShared, evt); err != nil {
		h.logger.Warn("push organization-wide revoke failed", "shareID", shareID, "error", err)
	}
}

func openToOrganization(link *store.SharedLink) bool {
	return link.GeneralAccessOrDefault() == store.GeneralAccessOrganization
}

func (h *shareLinkHandler) handleRemoveUsers(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	userID, _ := auth.UserIDFromContext(r.Context())

	link, err := h.linkRepo.GetByID(r.Context(), shareID)
	if err != nil || link == nil {
		writeError(w, http.StatusNotFound, errShareLinkNotFound)
		return
	}
	if link.UserID != userID {
		writeError(w, http.StatusForbidden, "Not authorized to remove share users")
		return
	}

	var req BatchDeleteShareUsersRequest
	if decErr := decodeJSON(r, &req); decErr != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if pinErr := h.linkRepo.PinGeneralAccess(r.Context(), shareID); pinErr != nil {
		h.logger.Error("pin general access before removing share users", "shareID", shareID, "error", pinErr)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	invitees, err := h.linkUserRepo.ListByShareID(r.Context(), shareID)
	if err != nil {
		h.logger.Error("list share users before removing them", "shareID", shareID, "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	n, err := h.linkUserRepo.BatchRemove(r.Context(), shareID, req.UserEmails)
	if err != nil {
		h.logger.Error("remove share users", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	h.pushShareRevoked(link, invitedAmong(invitees, req.UserEmails))

	writeJSON(w, http.StatusOK, BatchDeleteShareUsersResponse{DeletedCount: n})
}

func handleAuthMe(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{}
	id, ok := auth.SubjectFromContext(r.Context())
	if !ok || id == nil {
		userID, userEmail := auth.UserIDFromContext(r.Context())
		resp["id"] = userID
		resp["email"] = userEmail
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp["id"] = id.UserID()
	resp["email"] = id.Email()
	if id.Name() != "" {
		resp["name"] = id.Name()
	}
	if id.EnrichmentStatus() != "" {
		resp["enrichmentStatus"] = string(id.EnrichmentStatus())
	}
	if id.EnrichmentReason() != "" {
		resp["enrichmentReason"] = id.EnrichmentReason()
	}
	if id.Profile() != nil {
		resp["profile"] = id.Profile()
	}
	writeJSON(w, http.StatusOK, resp)
}

func generateShareID() string {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_-"
	const size = 21
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	for i := range b {
		b[i] = alphabet[b[i]%byte(len(alphabet))]
	}
	return string(b)
}

func recipientEmails(users []store.SharedLinkUser) []string {
	emails := make([]string, 0, len(users))
	for _, u := range users {
		emails = append(emails, u.UserEmail)
	}
	return emails
}
