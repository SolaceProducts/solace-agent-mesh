// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	coreauth "github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/google/uuid"
)

const (
	errArtifactShareNotFound = "Artifact share not found"
	errShareArtifactNotFound = "Artifact not found"
	errInvalidArtifactShare  = "path id must be a 21-character share id"
	artifactShareIDLength    = 21
	artifactShareIDAlphabet  = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_-"
	pathArtifactShares       = "/api/v1/artifactShares"
	pathArtifactShare        = pathArtifactShares + "/{id}"
	pathArtifactSharedWithMe = pathArtifactShares + "/sharedWithMe"
	pathArtifactShareUsers   = pathArtifactShare + "/users"
	msgInvalidArtifactShare  = "invalid artifact share"

	artifactShareRevokeTimeout = 30 * time.Second

	shareEventArtifactShared = "artifact_shared"
)

type artifactShareHandler struct {
	core     *entrypoint.GatewayCore
	links    *store.ArtifactShareLinkRepo
	grants   *store.ResourceAccessShareRepo
	sessions *store.SessionRepo
	artSvc   *artifact.ScopedService
	audit    coreauth.AuditLogger
	logger   *slog.Logger

	userNotifier entrypoint.UserNotifier
}

func (a *HTTPSSEAdapter) registerArtifactShareRoutes(mux *http.ServeMux, core *entrypoint.GatewayCore, db *store.DB) *artifactShareHandler {
	reg := core.Services().FeatureRegistry()
	artSvc := core.Services().Artifacts()
	if reg == nil || !reg.IsEnabled(features.KeyArtifactSharing) || artSvc == nil || db == nil {
		return nil
	}
	var audit coreauth.AuditLogger = coreauth.NoopAuditLogger{}
	if l := core.Services().AuditLogger(); l != nil {
		audit = l
	}
	h := &artifactShareHandler{
		core: core, links: store.NewArtifactShareLinkRepo(db), grants: store.NewResourceAccessShareRepo(db), sessions: store.NewSessionRepo(db),
		artSvc: artSvc, audit: audit, logger: a.logger.With("logger_name", "artifact-share"),
		userNotifier: a.userNotifier,
	}
	a.wireRoute(mux, RouteRegistration{Method: "POST", Path: pathArtifactShares, IsPublic: publicReasonOwnerScoped}, h.handleCreate)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathArtifactShares, IsPublic: publicReasonOwnerScoped}, h.handleList)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathArtifactSharedWithMe, IsPublic: publicReasonShareScoped}, h.handleListSharedWithMe)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathArtifactShare, IsPublic: publicReasonShareScoped}, h.handleGet)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathArtifactShare + "/content", IsPublic: publicReasonShareScoped}, h.handleContent)
	a.wireRoute(mux, RouteRegistration{Method: "PATCH", Path: pathArtifactShare, IsPublic: publicReasonOwnerScoped}, h.handleUpdate)
	a.wireRoute(mux, RouteRegistration{Method: "DELETE", Path: pathArtifactShare, IsPublic: publicReasonOwnerScoped}, h.handleDelete)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathArtifactShareUsers, IsPublic: publicReasonOwnerScoped}, h.handleListUsers)
	a.wireRoute(mux, RouteRegistration{Method: "POST", Path: pathArtifactShareUsers, IsPublic: publicReasonOwnerScoped}, h.handleAddUsers)
	a.wireRoute(mux, RouteRegistration{Method: "DELETE", Path: pathArtifactShareUsers, IsPublic: publicReasonOwnerScoped}, h.handleRemoveUsers)
	return h
}

type ArtifactShareResponse struct {
	ID             string             `json:"id"`
	Filename       string             `json:"filename"`
	Title          string             `json:"title"`
	MIMEType       string             `json:"mimeType"`
	Version        *int               `json:"version"`
	FollowLatest   bool               `json:"followLatest"`
	AllowedDomains []string           `json:"allowedDomains"`
	GeneralAccess  string             `json:"generalAccess"`
	RevocationID   string             `json:"revocationId"`
	ShareURL       string             `json:"shareUrl"`
	IsOwner        bool               `json:"isOwner"`
	SessionID      string             `json:"sessionId,omitempty"`
	Owner          ArtifactShareOwner `json:"owner"`
	Revision       string             `json:"revision"`
	CreatedAt      string             `json:"createdAt"`
	UpdatedAt      string             `json:"updatedAt"`
}

type ArtifactShareOwner struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type ArtifactSharedWithMeItem struct {
	ID       string             `json:"id"`
	Filename string             `json:"filename"`
	Title    string             `json:"title"`
	Owner    ArtifactShareOwner `json:"owner"`
	SharedAt string             `json:"sharedAt"`
	ShareURL string             `json:"shareUrl"`
}

type ArtifactShareUser struct {
	UserEmail   string `json:"userEmail"`
	AccessLevel string `json:"accessLevel"`
	AddedAt     string `json:"addedAt"`
}

type CreateArtifactShareRequest struct {
	SessionID      string   `json:"sessionId"`
	Filename       string   `json:"filename"`
	Version        *int     `json:"version,omitempty"`
	Title          *string  `json:"title,omitempty"`
	AllowedDomains []string `json:"allowedDomains,omitempty"`
	GeneralAccess  string   `json:"generalAccess,omitempty"`
}

type UpdateArtifactShareRequest struct {
	Title          *string   `json:"title"`
	AllowedDomains *[]string `json:"allowedDomains"`
	FollowLatest   *bool     `json:"followLatest"`
	GeneralAccess  *string   `json:"generalAccess"`
}

type artifactSharedEvent struct {
	ShareID      string `json:"shareId,omitempty"`
	RevocationID string `json:"revocationId"`
	Reason       string `json:"reason"`
}

func artifactShareRevocationID(shareID string) string {
	sum := sha256.Sum256([]byte("artifact-share-revocation:" + shareID))
	return hex.EncodeToString(sum[:])
}

func validArtifactShareID(id string) bool {
	return len(id) == artifactShareIDLength && strings.Trim(id, artifactShareIDAlphabet) == ""
}

func (h *artifactShareHandler) toResponse(r *http.Request, l *store.ArtifactShareLink, isOwner bool, revision string) ArtifactShareResponse {
	resp := ArtifactShareResponse{
		ID: l.ShareID, Filename: l.Filename, Title: derefString(l.Title), MIMEType: derefString(l.MIMEType),
		Version: l.ArtifactVersion, FollowLatest: l.ArtifactVersion == nil, AllowedDomains: l.AllowedDomainsList(),
		GeneralAccess: l.GeneralAccessOrDefault(), RevocationID: artifactShareRevocationID(l.ShareID),
		ShareURL: fmt.Sprintf("%s/#/artifactShare/%s", strings.TrimRight(baseURL(r), "/"), l.ShareID),
		IsOwner:  isOwner, Owner: ArtifactShareOwner{Name: derefString(l.OwnerName), Email: derefString(l.OwnerEmail)},
		Revision: revision, CreatedAt: epochMsToISO8601(l.CreatedTime), UpdatedAt: epochMsToISO8601(l.UpdatedTime),
	}
	if isOwner {
		resp.SessionID = l.SessionID
	}
	return resp
}

func optionalString(s string) *string {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return &s
}

func (h *artifactShareHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	var req CreateArtifactShareRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	errs := map[string][]string{}
	if err := validatePathUUID(req.SessionID); err != nil {
		errs["sessionId"] = append(errs["sessionId"], err.Error())
	}
	if req.Filename == "" || path.Base(req.Filename) != req.Filename {
		errs["filename"] = append(errs["filename"], "must be a file name")
	}
	if req.Version != nil && *req.Version < 0 {
		errs["version"] = append(errs["version"], "must be zero or more")
	}
	if err := validateDomainsList(req.AllowedDomains); err != nil {
		errs["allowedDomains"] = append(errs["allowedDomains"], err.Error())
	}
	if req.GeneralAccess != "" && !store.IsValidGeneralAccess(req.GeneralAccess) {
		errs["generalAccess"] = append(errs["generalAccess"], errBadGeneralAccess)
	}
	if len(errs) > 0 {
		writeValidationError(w, h.logger, msgInvalidArtifactShare, errs)
		return
	}
	req.SessionID = uuid.MustParse(req.SessionID).String()

	loc := h.artSvc.Resolve("", userID, req.SessionID, req.Filename)
	versions, err := h.artSvc.Inner.ListVersions(r.Context(), loc)
	if err != nil {
		h.logger.Error("list artifact versions for share", "error", err, "sessionID", req.SessionID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if len(versions) == 0 || (req.Version != nil && !slices.Contains(versions, *req.Version)) {
		writeError(w, http.StatusNotFound, errShareArtifactNotFound)
		return
	}
	meta, err := h.artSvc.Inner.GetVersionMetadata(r.Context(), loc, req.Version)
	if err != nil {
		h.logger.Warn("read shared artifact metadata; storing the link without a MIME type", "error", err, "sessionID", req.SessionID, "filename", req.Filename)
	}
	var mimeType *string
	if meta != nil {
		mimeType = optionalString(meta.MIMEType)
	}
	caller, _ := auth.CallerFromRequest(r)
	link := &store.ArtifactShareLink{
		ShareID: generateShareID(), ResourceID: idgen.New(), UserID: userID, OwnerName: optionalString(caller.Name), OwnerEmail: optionalString(caller.Email),
		AppName: loc.AppName, SessionID: req.SessionID, Filename: req.Filename, ArtifactVersion: req.Version,
		MIMEType: mimeType, AllowedDomains: formatAllowedDomains(req.AllowedDomains),
		GeneralAccess: cmp.Or(req.GeneralAccess, store.GeneralAccessInvited),
	}
	if req.Title != nil {
		link.Title = optionalString(*req.Title)
	}
	inserted, err := h.links.CreateIfAbsent(r.Context(), link)
	if err != nil {
		h.logger.Error("create artifact share", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if !inserted {
		h.respondWithExistingLink(w, r, userID, loc)
		return
	}
	h.logger.Info("artifact share created", "shareID", link.ShareID, "followLatest", link.ArtifactVersion == nil)
	writeJSON(w, http.StatusCreated, h.toResponse(r, link, true, h.revision(r.Context(), link)))
}

func (h *artifactShareHandler) handleList(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	pageNumber, pageSize, err := parsePagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	filter := store.ArtifactShareLinkFilter{SessionID: q.Get("sessionId"), Filename: q.Get("filename")}
	total, err := h.links.CountByUser(r.Context(), userID, filter)
	if err != nil {
		h.logger.Error("count artifact shares", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	links, err := h.links.ListByUser(r.Context(), userID, filter, pageSize, (pageNumber-1)*pageSize)
	if err != nil {
		h.logger.Error("list artifact shares", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	data := make([]ArtifactShareResponse, 0, len(links))
	for _, l := range links {
		data = append(data, h.toResponse(r, l, true, ""))
	}
	writeJSON(w, http.StatusOK, PaginatedResponse[ArtifactShareResponse]{
		Data: data,
		Meta: PaginationMeta{Pagination: newPaginationInfo(pageNumber, pageSize, total)},
	})
}

func (h *artifactShareHandler) handleListSharedWithMe(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	email := recipientKeyFromContext(r.Context())
	if email == "" {
		writeJSON(w, http.StatusOK, unpagedResponse([]ArtifactSharedWithMeItem{}))
		return
	}
	pageNumber, pageSize, err := parsePagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	total, err := h.links.CountSharedWithUser(r.Context(), email, userID)
	if err != nil {
		h.logger.Error("count artifact shares shared with caller", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	rows, err := h.links.ListSharedWithUser(r.Context(), email, userID, pageSize, (pageNumber-1)*pageSize)
	if err != nil {
		h.logger.Error("list artifact shares shared with caller", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	base := strings.TrimRight(baseURL(r), "/")
	data := make([]ArtifactSharedWithMeItem, 0, len(rows))
	for _, row := range rows {
		data = append(data, ArtifactSharedWithMeItem{
			ID: row.ShareID, Filename: row.Filename, Title: derefString(row.Title),
			Owner:    ArtifactShareOwner{Name: derefString(row.OwnerName), Email: cmp.Or(derefString(row.OwnerEmail), row.OwnerUserID)},
			SharedAt: epochMsToISO8601(row.SharedAt), ShareURL: fmt.Sprintf("%s/#/artifactShare/%s", base, row.ShareID),
		})
	}
	writeJSON(w, http.StatusOK, PaginatedResponse[ArtifactSharedWithMeItem]{
		Data: data,
		Meta: PaginationMeta{Pagination: newPaginationInfo(pageNumber, pageSize, total)},
	})
}

func (h *artifactShareHandler) resolveForRead(w http.ResponseWriter, r *http.Request) (*store.ArtifactShareLink, bool, bool) {
	shareID := r.PathValue("id")
	if !validArtifactShareID(shareID) {
		writeError(w, http.StatusBadRequest, errInvalidArtifactShare)
		return nil, false, false
	}
	link, err := h.links.GetByID(r.Context(), shareID)
	if err != nil {
		h.logger.Error("get artifact share", "error", err, "shareID", shareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return nil, false, false
	}
	if link == nil {
		writeError(w, http.StatusNotFound, errArtifactShareNotFound)
		return nil, false, false
	}
	gone, err := h.chatDeleted(r.Context(), link)
	if err != nil {
		h.logger.Error("check artifact share chat", "error", err, "shareID", shareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return nil, false, false
	}
	if gone {
		writeError(w, http.StatusNotFound, errArtifactShareNotFound)
		return nil, false, false
	}
	if artifact.SameOwner(link.UserID, resolveUserID(r, h.core)) {
		return link, true, true
	}
	allowed, reason, err := h.viewerAllowed(r, link)
	if err != nil {
		h.logger.Error("check artifact share access", "error", err, "shareID", shareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return nil, false, false
	}
	if !allowed {
		h.logger.Warn("artifact share access refused", "shareID", shareID, "reason", reason)
		writeError(w, http.StatusNotFound, errArtifactShareNotFound)
		return nil, false, false
	}
	return link, false, true
}

func (h *artifactShareHandler) chatDeleted(ctx context.Context, link *store.ArtifactShareLink) (bool, error) {
	if _, userScoped := artifact.ResolveFilename(link.Filename); userScoped {
		return false, nil
	}
	sess, err := h.sessions.GetByIDIncludingDeleted(ctx, link.SessionID)
	if err != nil {
		return false, fmt.Errorf("look up the shared file's chat: %w", err)
	}
	if sess == nil || sess.DeletedAt == nil {
		return false, nil
	}
	revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), artifactShareRevokeTimeout)
	defer cancel()
	if _, err := h.revokeLink(revokeCtx, link); err != nil {
		h.logger.Warn("revoke artifact share of a deleted chat", "error", err, "shareID", link.ShareID)
	}
	return true, nil
}

func (h *artifactShareHandler) viewerAllowed(r *http.Request, link *store.ArtifactShareLink) (bool, string, error) {
	caller, ok := auth.CallerFromRequest(r)
	if !ok || (caller.Sub == "" && caller.Email == "") {
		return false, "anonymous", nil
	}
	grants, err := h.grants.GetCollaborators(r.Context(), link.ResourceID, store.ResourceTypeArtifactShare)
	if err != nil {
		return false, "", fmt.Errorf("list grants: %w", err)
	}
	key := recipientKeyFromContext(r.Context())
	for _, g := range grants {
		if strings.EqualFold(g.SharedWithUserEmail, key) {
			return true, "", nil
		}
	}
	if link.GeneralAccessOrDefault() == store.GeneralAccessInvited {
		return false, accessReasonNotShared, nil
	}
	domains := link.AllowedDomainsList()
	if len(domains) == 0 {
		return true, "", nil
	}
	userDomain := emailToDomain(normalizeEmail(caller.Email))
	for _, d := range domains {
		if userDomain != "" && strings.EqualFold(strings.TrimSpace(d), userDomain) {
			return true, "", nil
		}
	}
	return false, "domain_mismatch", nil
}

func (h *artifactShareHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	link, isOwner, ok := h.resolveForRead(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.toResponse(r, link, isOwner, h.revision(r.Context(), link)))
}

func (h *artifactShareHandler) respondWithExistingLink(w http.ResponseWriter, r *http.Request, userID string, loc artifact.Locator) {
	existing, err := h.links.GetLiveForArtifact(r.Context(), userID, loc.AppName, loc.SessionID, loc.Filename)
	if err == nil && existing == nil {
		err = errors.New("live link vanished after a conflicting insert")
	}
	if err != nil {
		h.logger.Error("find existing artifact share", "error", err, "sessionID", loc.SessionID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	writeJSON(w, http.StatusOK, h.toResponse(r, existing, true, h.revision(r.Context(), existing)))
}

func (h *artifactShareHandler) ownerLocator(l *store.ArtifactShareLink, filename string) artifact.Locator {
	return artifact.Locator{AppName: l.AppName, UserID: l.UserID, SessionID: l.SessionID, Filename: filename}
}

func (h *artifactShareHandler) latestVersion(ctx context.Context, loc artifact.Locator) (int, bool, error) {
	versions, err := h.artSvc.Inner.ListVersions(ctx, loc)
	if err != nil {
		return 0, false, err
	}
	if len(versions) == 0 {
		return 0, false, nil
	}
	return slices.Max(versions), true, nil
}

func (h *artifactShareHandler) revision(ctx context.Context, l *store.ArtifactShareLink) string {
	if l.ArtifactVersion != nil {
		return strconv.Itoa(*l.ArtifactVersion)
	}
	latest, found, err := h.latestVersion(ctx, h.ownerLocator(l, l.Filename))
	if err != nil {
		h.logger.Warn("list shared artifact versions", "error", err, "shareID", l.ShareID)
	}
	if !found {
		return "-1"
	}
	return strconv.Itoa(latest)
}

func (h *artifactShareHandler) handleContent(w http.ResponseWriter, r *http.Request) {
	link, _, ok := h.resolveForRead(w, r)
	if !ok {
		return
	}
	loc := h.ownerLocator(link, link.Filename)
	rc, mimeType, size, err := h.artSvc.Inner.OpenReader(r.Context(), loc, link.ArtifactVersion)
	if err != nil {
		h.logger.Error("open shared artifact", "error", err, "shareID", link.ShareID)
		writeError(w, http.StatusInternalServerError, artifactLoadFailedMsg)
		return
	}
	if rc == nil {
		writeError(w, http.StatusNotFound, errShareArtifactNotFound)
		return
	}
	defer func() { _ = rc.Close() }()

	mimeType = cmp.Or(mimeType, derefString(link.MIMEType), "application/octet-stream")
	setArtifactDownloadHeaders(w, mimeType, path.Base(link.Filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.WriteHeader(http.StatusOK)
	if written, copyErr := io.Copy(w, rc); copyErr != nil {
		h.logger.Warn("stream shared artifact interrupted", "error", copyErr, "shareID", link.ShareID, "bytes", written)
		panic(http.ErrAbortHandler)
	}
}

func (h *artifactShareHandler) loadOwned(w http.ResponseWriter, r *http.Request) (*store.ArtifactShareLink, string, bool) {
	shareID := r.PathValue("id")
	if !validArtifactShareID(shareID) {
		writeError(w, http.StatusBadRequest, errInvalidArtifactShare)
		return nil, "", false
	}
	userID := resolveUserID(r, h.core)
	link, err := h.links.GetByID(r.Context(), shareID)
	if err != nil {
		h.logger.Error("get artifact share", "error", err, "shareID", shareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return nil, "", false
	}
	if link == nil || !artifact.SameOwner(link.UserID, userID) {
		writeError(w, http.StatusNotFound, errArtifactShareNotFound)
		return nil, "", false
	}
	return link, userID, true
}

func (h *artifactShareHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	link, _, ok := h.loadOwned(w, r)
	if !ok {
		return
	}
	var req UpdateArtifactShareRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	var patch store.ArtifactShareLinkPatch
	if req.AllowedDomains != nil {
		if err := validateDomainsList(*req.AllowedDomains); err != nil {
			writeValidationError(w, h.logger, msgInvalidArtifactShare, map[string][]string{"allowedDomains": {err.Error()}})
			return
		}
		patch.SetAllowedDomains, patch.AllowedDomains = true, formatAllowedDomains(*req.AllowedDomains)
	}
	if req.GeneralAccess != nil {
		if !store.IsValidGeneralAccess(*req.GeneralAccess) {
			writeValidationError(w, h.logger, msgInvalidArtifactShare, map[string][]string{"generalAccess": {errBadGeneralAccess}})
			return
		}
		patch.GeneralAccess = req.GeneralAccess
	}
	if req.Title != nil {
		patch.SetTitle, patch.Title = true, optionalString(*req.Title)
	}
	if req.FollowLatest != nil && (*req.FollowLatest || link.ArtifactVersion == nil) {
		patch.SetArtifactVersion = true
		if !*req.FollowLatest {
			latest, found, err := h.latestVersion(r.Context(), h.ownerLocator(link, link.Filename))
			if err != nil {
				h.logger.Error("list artifact versions for share", "error", err, "shareID", link.ShareID)
				writeError(w, http.StatusInternalServerError, errInternal)
				return
			}
			if !found {
				writeError(w, http.StatusNotFound, errShareArtifactNotFound)
				return
			}
			patch.ArtifactVersion = &latest
		}
	}
	updated, err := h.links.Update(r.Context(), link.ShareID, patch)
	if err != nil {
		h.logger.Error("update artifact share", "error", err, "shareID", link.ShareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if !updated {
		writeError(w, http.StatusNotFound, errArtifactShareNotFound)
		return
	}
	narrowed := (req.GeneralAccess != nil && *req.GeneralAccess != store.GeneralAccessOrganization) || req.AllowedDomains != nil
	if narrowed && link.GeneralAccessOrDefault() == store.GeneralAccessOrganization {
		h.pushOrganizationRevoked(link.ShareID)
	}
	current, err := h.links.GetByID(r.Context(), link.ShareID)
	if err != nil {
		h.logger.Error("reload artifact share", "error", err, "shareID", link.ShareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if current == nil {
		writeError(w, http.StatusNotFound, errArtifactShareNotFound)
		return
	}
	writeJSON(w, http.StatusOK, h.toResponse(r, current, true, h.revision(r.Context(), current)))
}

func (h *artifactShareHandler) pushShareRevoked(link *store.ArtifactShareLink, emails []string) {
	if h.userNotifier == nil {
		return
	}
	evt := artifactSharedEvent{ShareID: link.ShareID, RevocationID: artifactShareRevocationID(link.ShareID), Reason: shareReasonRevoked}
	owner := normalizeEmail(derefString(link.OwnerEmail))
	for _, email := range emails {
		email = normalizeEmail(email)
		if email == "" || email == owner || email == normalizeEmail(link.UserID) {
			continue
		}
		if err := h.userNotifier.SendUserNotification(email, shareEventArtifactShared, evt); err != nil {
			h.logger.Warn("push artifact_shared revoke failed", "shareID", link.ShareID, "error", err)
		}
	}
}

func (h *artifactShareHandler) pushOrganizationRevoked(shareID string) {
	broadcaster, ok := h.userNotifier.(shareRevocationBroadcaster)
	if !ok {
		return
	}
	evt := artifactSharedEvent{RevocationID: artifactShareRevocationID(shareID), Reason: shareReasonRevoked}
	if err := broadcaster.broadcastShareRevocation(shareEventArtifactShared, evt); err != nil {
		h.logger.Warn("push organization-wide artifact revoke failed", "shareID", shareID, "error", err)
	}
}

func (h *artifactShareHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	link, _, ok := h.loadOwned(w, r)
	if !ok {
		return
	}
	deleted, err := h.revokeLink(r.Context(), link)
	if err != nil {
		h.logger.Error("delete artifact share", "error", err, "shareID", link.ShareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, errArtifactShareNotFound)
		return
	}
	h.logger.Info("artifact share deleted", "shareID", link.ShareID)
	w.WriteHeader(http.StatusNoContent)
}

func (h *artifactShareHandler) revokeLink(ctx context.Context, link *store.ArtifactShareLink) (bool, error) {
	invitees, err := h.grants.GetCollaborators(ctx, link.ResourceID, store.ResourceTypeArtifactShare)
	if err != nil {
		h.logger.Warn("list artifact share users before delete; recipients will not be told", "shareID", link.ShareID, "error", err)
	}
	deleted, err := h.links.SoftDeleteWithGrants(ctx, link, h.grants)
	if err != nil || !deleted {
		return deleted, err
	}
	emails := make([]string, 0, len(invitees))
	for _, g := range invitees {
		emails = append(emails, g.SharedWithUserEmail)
	}
	h.pushShareRevoked(link, emails)
	if link.GeneralAccessOrDefault() == store.GeneralAccessOrganization {
		h.pushOrganizationRevoked(link.ShareID)
	}
	return true, nil
}

type artifactShareRevoker interface {
	revokeForArtifact(ctx context.Context, loc artifact.Locator) error
	revokeForSession(ctx context.Context, userID, sessionID string) error
}

func (h *artifactShareHandler) revokeForArtifact(ctx context.Context, loc artifact.Locator) error {
	match := store.LiveShareMatch{AppName: loc.AppName, Filename: loc.Filename}
	if _, userScoped := artifact.ResolveFilename(loc.Filename); !userScoped {
		match.SessionID = loc.SessionID
	}
	return h.revokeMatching(ctx, loc.UserID, match, "artifact deleted")
}

func (h *artifactShareHandler) revokeForSession(ctx context.Context, userID, sessionID string) error {
	return h.revokeMatching(ctx, userID, store.LiveShareMatch{SessionID: sessionID, ExcludeUserScoped: true}, "session deleted")
}

func (h *artifactShareHandler) revokeMatching(ctx context.Context, userID string, match store.LiveShareMatch, reason string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), artifactShareRevokeTimeout)
	defer cancel()
	links, err := h.links.ListLive(ctx, userID, match)
	if err != nil {
		return fmt.Errorf("list artifact shares to revoke: %w", err)
	}
	revoked := 0
	for _, link := range links {
		deleted, err := h.revokeLink(ctx, link)
		if err != nil {
			return fmt.Errorf("revoke artifact share %s after %d of %d: %w", link.ShareID, revoked, len(links), err)
		}
		if deleted {
			revoked++
		}
	}
	if revoked > 0 {
		h.logger.Info("artifact shares revoked", "reason", reason, "count", revoked, "sessionID", match.SessionID)
	}
	return nil
}

func (h *artifactShareHandler) handleListUsers(w http.ResponseWriter, r *http.Request) {
	link, _, ok := h.loadOwned(w, r)
	if !ok {
		return
	}
	grants, err := h.grants.GetCollaborators(r.Context(), link.ResourceID, store.ResourceTypeArtifactShare)
	if err != nil {
		h.logger.Error("list artifact share users", "error", err, "shareID", link.ShareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	users := make([]ArtifactShareUser, 0, len(grants))
	for _, g := range grants {
		users = append(users, ArtifactShareUser{UserEmail: g.SharedWithUserEmail, AccessLevel: g.AccessLevel, AddedAt: epochMsToISO8601(g.SharedAt)})
	}
	writeJSON(w, http.StatusOK, unpagedResponse(users))
}

func (h *artifactShareHandler) handleAddUsers(w http.ResponseWriter, r *http.Request) {
	link, userID, ok := h.loadOwned(w, r)
	if !ok {
		return
	}
	var req BatchAddShareUsersRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	errs := map[string][]string{}
	if len(req.Shares) == 0 {
		errs["shares"] = append(errs["shares"], "must contain at least one user")
	}
	inputs := make([]store.ShareInput, 0, len(req.Shares))
	for i, s := range req.Shares {
		email := normalizeEmail(s.UserEmail)
		if !strings.Contains(email, "@") {
			field := fmt.Sprintf("shares[%d].userEmail", i)
			errs[field] = append(errs[field], "must be an email address")
		}
		inputs = append(inputs, store.ShareInput{UserEmail: email, AccessLevel: accessLevelViewer})
	}
	if len(errs) > 0 {
		writeValidationError(w, h.logger, "invalid artifact share users", errs)
		return
	}
	created, _, err := h.grants.BatchShare(r.Context(), link.ResourceID, store.ResourceTypeArtifactShare, inputs, recipientKeyFromContext(r.Context()))
	if err != nil {
		h.logger.Error("grant artifact share", "error", err, "shareID", link.ShareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	for _, g := range created {
		h.audit.LogShareGrant(r.Context(), coreauth.ShareGrantEvent{
			Actor: userID, ResourceType: store.ResourceTypeArtifactShare, ResourceID: link.ShareID,
			RecipientEmail: g.SharedWithUserEmail, AccessLevel: g.AccessLevel,
		})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *artifactShareHandler) handleRemoveUsers(w http.ResponseWriter, r *http.Request) {
	link, userID, ok := h.loadOwned(w, r)
	if !ok {
		return
	}
	var req BatchDeleteShareUsersRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	if len(req.UserEmails) == 0 {
		writeValidationError(w, h.logger, "invalid artifact share users", map[string][]string{"userEmails": {"must contain at least one email"}})
		return
	}
	_, removed, err := h.grants.BatchUnshare(r.Context(), link.ResourceID, store.ResourceTypeArtifactShare, req.UserEmails)
	if err != nil {
		h.logger.Error("revoke artifact share", "error", err, "shareID", link.ShareID)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	for _, email := range removed {
		h.audit.LogShareRevoke(r.Context(), coreauth.ShareRevokeEvent{
			Actor: userID, ResourceType: store.ResourceTypeArtifactShare, ResourceID: link.ShareID, RecipientEmail: email,
		})
	}
	h.pushShareRevoked(link, removed)
	w.WriteHeader(http.StatusNoContent)
}
