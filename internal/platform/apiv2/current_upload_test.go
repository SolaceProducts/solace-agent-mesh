// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const testUploadHash = "test-upload"

func currentToolsetHash(t *testing.T, db *store.DB, name string) string {
	t.Helper()
	repo := store.NewToolPackageRepo(db)
	pkg, err := repo.GetByName(t.Context(), name)
	if err != nil || pkg == nil {
		t.Fatalf("GetByName(%q) = %v, %v", name, pkg, err)
	}
	if pkg.ContentHash != nil && *pkg.ContentHash != "" {
		return *pkg.ContentHash
	}
	if err := db.WithTx(t.Context(), func(tx *dbutil.Tx) error { return repo.SetContentHashInTx(t.Context(), tx, pkg.ID, testUploadHash) }); err != nil {
		t.Fatalf("SetContentHash(%q): %v", name, err)
	}
	return testUploadHash
}

func currentSkillHash(t *testing.T, db *store.DB, name string) string {
	t.Helper()
	repo := store.NewSkillRepo(db)
	skill, err := repo.GetByName(t.Context(), name)
	if err != nil || skill == nil {
		t.Fatalf("GetByName(%q) = %v, %v", name, skill, err)
	}
	if skill.ContentHash != nil && *skill.ContentHash != "" {
		return *skill.ContentHash
	}
	if err := db.WithTx(t.Context(), func(tx *dbutil.Tx) error { return repo.SetContentHashInTx(t.Context(), tx, name, testUploadHash) }); err != nil {
		t.Fatalf("SetContentHash(%q): %v", name, err)
	}
	return testUploadHash
}

func announceCurrentTool(t *testing.T, db *store.DB, svc *entplatform.ToolsetService, prefixed, description string, meta entplatform.ToolInitMeta) {
	t.Helper()
	bundle, _, _ := strings.Cut(prefixed, "__")
	meta.ContentHash = currentToolsetHash(t, db, bundle)
	meta.PackageComplete = true
	svc.HandleToolInit(t.Context(), prefixed, description, meta)
}

func initCurrentSkill(t *testing.T, db *store.DB, svc *entplatform.SkillService, params remotetool.SkillInitParams) {
	t.Helper()
	params.ContentHash = currentSkillHash(t, db, params.SkillName)
	svc.UpsertFromInit(t.Context(), params)
}
