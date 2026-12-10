// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

type ArtifactShareLink struct {
	ShareID         string  `db:"share_id"`
	ResourceID      string  `db:"resource_id"`
	UserID          string  `db:"user_id"`
	OwnerName       *string `db:"owner_name"`
	OwnerEmail      *string `db:"owner_email"`
	AppName         string  `db:"app_name"`
	SessionID       string  `db:"session_id"`
	Filename        string  `db:"filename"`
	ArtifactVersion *int    `db:"artifact_version"`
	Title           *string `db:"title"`
	MIMEType        *string `db:"mime_type"`
	AllowedDomains  *string `db:"allowed_domains"`
	GeneralAccess   string  `db:"general_access"`
	CreatedTime     int64   `db:"created_time"`
	UpdatedTime     int64   `db:"updated_time"`
	DeletedAt       *int64  `db:"deleted_at"`
}

func (l *ArtifactShareLink) GeneralAccessOrDefault() string {
	if IsValidGeneralAccess(l.GeneralAccess) {
		return l.GeneralAccess
	}
	return GeneralAccessInvited
}

func (l *ArtifactShareLink) AllowedDomainsList() []string {
	if l.AllowedDomains == nil || *l.AllowedDomains == "" {
		return []string{}
	}
	if parts := splitCSV(*l.AllowedDomains); parts != nil {
		return parts
	}
	return []string{}
}

const artifactShareLinkColumns = `share_id, resource_id, user_id, owner_name, owner_email, app_name, session_id, filename, artifact_version,
	title, mime_type, allowed_domains, general_access, created_time, updated_time, deleted_at`

type ArtifactShareLinkRepo struct {
	db *DB
}

func NewArtifactShareLinkRepo(db *DB) *ArtifactShareLinkRepo {
	return &ArtifactShareLinkRepo{db: db}
}

type ArtifactShareLinkFilter struct {
	SessionID string
	Filename  string
}

func (r *ArtifactShareLinkRepo) Create(ctx context.Context, l *ArtifactShareLink) error {
	now := time.Now().UnixMilli()
	l.CreatedTime, l.UpdatedTime = now, now
	l.GeneralAccess = l.GeneralAccessOrDefault()
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO artifact_share_links (`+artifactShareLinkColumns+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
		l.ShareID, l.ResourceID, l.UserID, l.OwnerName, l.OwnerEmail, l.AppName, l.SessionID, l.Filename, l.ArtifactVersion,
		l.Title, l.MIMEType, l.AllowedDomains, l.GeneralAccess, l.CreatedTime, l.UpdatedTime,
	)
	if err != nil {
		return fmt.Errorf("ArtifactShareLinkRepo.Create(%s): %w", l.ShareID, err)
	}
	return nil
}

func (r *ArtifactShareLinkRepo) CreateIfAbsent(ctx context.Context, l *ArtifactShareLink) (bool, error) {
	now := time.Now().UnixMilli()
	l.CreatedTime, l.UpdatedTime = now, now
	l.GeneralAccess = l.GeneralAccessOrDefault()
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO artifact_share_links (`+artifactShareLinkColumns+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)
		 ON CONFLICT (user_id, app_name, session_id, filename) WHERE deleted_at IS NULL DO NOTHING`,
		l.ShareID, l.ResourceID, l.UserID, l.OwnerName, l.OwnerEmail, l.AppName, l.SessionID, l.Filename, l.ArtifactVersion,
		l.Title, l.MIMEType, l.AllowedDomains, l.GeneralAccess, l.CreatedTime, l.UpdatedTime,
	)
	if err != nil {
		return false, fmt.Errorf("ArtifactShareLinkRepo.CreateIfAbsent(%s): %w", l.ShareID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("ArtifactShareLinkRepo.CreateIfAbsent(%s) rows: %w", l.ShareID, err)
	}
	return n > 0, nil
}

func (r *ArtifactShareLinkRepo) GetByID(ctx context.Context, shareID string) (*ArtifactShareLink, error) {
	link, err := dbutil.QueryRow[ArtifactShareLink](ctx, r.db,
		`SELECT `+artifactShareLinkColumns+` FROM artifact_share_links WHERE share_id = ? AND deleted_at IS NULL`, shareID)
	if err != nil {
		return nil, fmt.Errorf("ArtifactShareLinkRepo.GetByID(%s): %w", shareID, err)
	}
	return link, nil
}

func (r *ArtifactShareLinkRepo) GetLiveForArtifact(ctx context.Context, userID, appName, sessionID, filename string) (*ArtifactShareLink, error) {
	link, err := dbutil.QueryRow[ArtifactShareLink](ctx, r.db,
		`SELECT `+artifactShareLinkColumns+` FROM artifact_share_links
		 WHERE user_id = ? AND app_name = ? AND session_id = ? AND filename = ? AND deleted_at IS NULL
		 ORDER BY created_time ASC, share_id ASC LIMIT 1`,
		userID, appName, sessionID, filename)
	if err != nil {
		return nil, fmt.Errorf("ArtifactShareLinkRepo.GetLiveForArtifact: %w", err)
	}
	return link, nil
}

type LiveShareMatch struct {
	AppName           string
	SessionID         string
	Filename          string
	ExcludeUserScoped bool
}

var ErrEmptyLiveShareMatch = errors.New("a live share match needs a user and a session or a filename")

func (r *ArtifactShareLinkRepo) ListLive(ctx context.Context, userID string, m LiveShareMatch) ([]*ArtifactShareLink, error) {
	if userID == "" || (m.SessionID == "" && m.Filename == "") {
		return nil, ErrEmptyLiveShareMatch
	}
	where, args := "user_id = ? AND deleted_at IS NULL", []any{userID}
	for _, f := range []struct{ column, value string }{{"app_name", m.AppName}, {"session_id", m.SessionID}, {"filename", m.Filename}} {
		if f.value != "" {
			where += " AND " + f.column + " = ?"
			args = append(args, f.value)
		}
	}
	if m.ExcludeUserScoped {
		where += " AND substr(filename, 1, 5) <> 'user:'"
	}
	links, err := dbutil.QueryRowPtrs[ArtifactShareLink](ctx, r.db,
		`SELECT `+artifactShareLinkColumns+` FROM artifact_share_links WHERE `+where+` ORDER BY created_time ASC, share_id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("ArtifactShareLinkRepo.ListLive: %w", err)
	}
	return links, nil
}

func (r *ArtifactShareLinkRepo) ListByUser(ctx context.Context, userID string, filter ArtifactShareLinkFilter, limit, offset int) ([]*ArtifactShareLink, error) {
	where, args := artifactShareListWhere(userID, filter)
	links, err := dbutil.QueryRowPtrs[ArtifactShareLink](ctx, r.db,
		`SELECT `+artifactShareLinkColumns+` FROM artifact_share_links
		 WHERE `+where+` ORDER BY created_time DESC, share_id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("ArtifactShareLinkRepo.ListByUser: %w", err)
	}
	return links, nil
}

func (r *ArtifactShareLinkRepo) CountByUser(ctx context.Context, userID string, filter ArtifactShareLinkFilter) (int, error) {
	where, args := artifactShareListWhere(userID, filter)
	n, err := dbutil.QueryVal[int](ctx, r.db, `SELECT COUNT(*) FROM artifact_share_links WHERE `+where, args...)
	if err != nil {
		return 0, fmt.Errorf("ArtifactShareLinkRepo.CountByUser: %w", err)
	}
	return n, nil
}

func artifactShareListWhere(userID string, filter ArtifactShareLinkFilter) (string, []any) {
	clauses := []string{"user_id = ?", "deleted_at IS NULL", artifactShareChatLive("artifact_share_links")}
	args := []any{userID}
	if filter.SessionID != "" {
		clauses = append(clauses, "session_id = ?")
		args = append(args, filter.SessionID)
	}
	if filter.Filename != "" {
		clauses = append(clauses, "filename = ?")
		args = append(args, filter.Filename)
	}
	return strings.Join(clauses, " AND "), args
}

type ArtifactSharedWithUserRow struct {
	ShareID     string  `db:"share_id"`
	Filename    string  `db:"filename"`
	Title       *string `db:"title"`
	OwnerUserID string  `db:"owner_user_id"`
	OwnerName   *string `db:"owner_name"`
	OwnerEmail  *string `db:"owner_email"`
	SharedAt    int64   `db:"shared_at"`
}

func artifactShareChatLive(table string) string {
	return "(substr(" + table + ".filename, 1, 5) = 'user:' OR NOT EXISTS (SELECT 1 FROM sessions s WHERE CAST(s.id AS TEXT) = " + table + ".session_id AND s.deleted_at IS NOT NULL))"
}

var artifactSharedWithUserFrom = `FROM artifact_share_links l
	INNER JOIN resource_access_shares ras ON ras.resource_id = l.resource_id AND ras.resource_type = ?
	WHERE ras.shared_with_user_email = ? AND LOWER(l.user_id) <> ? AND l.deleted_at IS NULL AND ` + artifactShareChatLive("l")

func (r *ArtifactShareLinkRepo) ListSharedWithUser(ctx context.Context, userEmail, ownerUserID string, limit, offset int) ([]*ArtifactSharedWithUserRow, error) {
	rows, err := dbutil.QueryRowPtrs[ArtifactSharedWithUserRow](ctx, r.db,
		`SELECT l.share_id, l.filename, l.title, l.user_id AS owner_user_id, l.owner_name, l.owner_email, ras.shared_at AS shared_at `+
			artifactSharedWithUserFrom+` ORDER BY ras.shared_at DESC, l.share_id DESC LIMIT ? OFFSET ?`,
		ResourceTypeArtifactShare, strings.ToLower(userEmail), strings.ToLower(ownerUserID), limit, offset)
	if err != nil {
		return nil, fmt.Errorf("ArtifactShareLinkRepo.ListSharedWithUser: %w", err)
	}
	return rows, nil
}

func (r *ArtifactShareLinkRepo) CountSharedWithUser(ctx context.Context, userEmail, ownerUserID string) (int, error) {
	n, err := dbutil.QueryVal[int](ctx, r.db, `SELECT COUNT(*) `+artifactSharedWithUserFrom,
		ResourceTypeArtifactShare, strings.ToLower(userEmail), strings.ToLower(ownerUserID))
	if err != nil {
		return 0, fmt.Errorf("ArtifactShareLinkRepo.CountSharedWithUser: %w", err)
	}
	return n, nil
}

type ArtifactShareLinkPatch struct {
	SetTitle           bool
	Title              *string
	SetAllowedDomains  bool
	AllowedDomains     *string
	GeneralAccess      *string
	SetArtifactVersion bool
	ArtifactVersion    *int
}

func (r *ArtifactShareLinkRepo) Update(ctx context.Context, shareID string, p ArtifactShareLinkPatch) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE artifact_share_links SET
		   title = CASE WHEN ? THEN ? ELSE title END,
		   allowed_domains = CASE WHEN ? THEN ? ELSE allowed_domains END,
		   general_access = COALESCE(?, general_access),
		   artifact_version = CASE WHEN ? THEN ? ELSE artifact_version END,
		   updated_time = ?
		 WHERE share_id = ? AND deleted_at IS NULL`,
		p.SetTitle, p.Title, p.SetAllowedDomains, p.AllowedDomains, p.GeneralAccess,
		p.SetArtifactVersion, p.ArtifactVersion, time.Now().UnixMilli(), shareID,
	)
	if err != nil {
		return false, fmt.Errorf("ArtifactShareLinkRepo.Update(%s): %w", shareID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("ArtifactShareLinkRepo.Update(%s) rows: %w", shareID, err)
	}
	return n > 0, nil
}

func (r *ArtifactShareLinkRepo) SoftDeleteWithGrants(ctx context.Context, l *ArtifactShareLink, grants *ResourceAccessShareRepo) (bool, error) {
	shareID := l.ShareID
	return dbutil.WithTxVal(ctx, r.db.DB, func(tx *dbutil.Tx) (bool, error) {
		now := time.Now().UnixMilli()
		res, err := tx.ExecContext(ctx,
			`UPDATE artifact_share_links SET deleted_at = ?, updated_time = ? WHERE share_id = ? AND deleted_at IS NULL`,
			now, now, shareID)
		if err != nil {
			return false, fmt.Errorf("ArtifactShareLinkRepo.SoftDelete(%s): %w", shareID, err)
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return false, err
		}
		if err := grants.DeleteAllForResourceTx(ctx, tx, l.ResourceID, ResourceTypeArtifactShare); err != nil {
			return false, err
		}
		return true, nil
	})
}
