// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatclient

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/atrest"
)

type memoryRepo struct {
	mu      sync.Mutex
	codes   map[string]string
	refresh map[string]string
}

func newMemoryRepo() *memoryRepo {
	return &memoryRepo{codes: map[string]string{}, refresh: map[string]string{}}
}

func (m *memoryRepo) PutCode(_ context.Context, _, hash, data string, _, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[hash] = data
	return nil
}

func (m *memoryRepo) TakeCode(_ context.Context, _, hash string, _ int64) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.codes[hash]
	delete(m.codes, hash)
	return data, ok, nil
}

func (m *memoryRepo) PutRefresh(_ context.Context, _, hash, _, data string, _, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refresh[hash] = data
	return nil
}

func (m *memoryRepo) GetRefresh(_ context.Context, _, hash string, _ int64) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.refresh[hash]
	return data, ok, nil
}

func (m *memoryRepo) RotateRefresh(_ context.Context, _, oldHash, newHash, data string, _, _ int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.refresh[oldHash]; !ok {
		return false, nil
	}
	delete(m.refresh, oldHash)
	m.refresh[newHash] = data
	return true, nil
}

func (m *memoryRepo) RevokeReplayedFamily(context.Context, string, string) (bool, error) {
	return false, nil
}

func newTestRecords(t *testing.T, repo *memoryRepo, logs *bytes.Buffer) *Records {
	t.Helper()
	box, err := atrest.New("records-test-secret", "chat-oauth")
	if err != nil {
		t.Fatalf("atrest.New() = %v", err)
	}
	return NewRecords(repo, box, "gw-1", slog.New(slog.NewTextHandler(logs, nil)))
}

func TestRecords_StoreOnlyASealedRecordKeyedByTheTokenHash(t *testing.T) {
	t.Parallel()
	repo := newMemoryRepo()
	rec := newTestRecords(t, repo, &bytes.Buffer{})
	ctx := t.Context()
	code := Code{ClientID: "app", RedirectURI: "https://app.example.com/cb", CodeChallenge: "challenge-value",
		AccessToken: "sam-access-secret", IDPRefreshToken: "idp-refresh-secret", Subject: "alice@example.com"}

	if err := rec.PutCode(ctx, "code-secret", code, time.Minute); err != nil {
		t.Fatalf("PutCode() = %v", err)
	}
	if err := rec.PutRefresh(ctx, "refresh-secret", Refresh{ClientID: "app", IDPRefreshToken: "idp-refresh-secret", Subject: "alice@example.com"}, time.Hour); err != nil {
		t.Fatalf("PutRefresh() = %v", err)
	}

	var stored []string
	for hash, data := range repo.codes {
		stored = append(stored, hash, data)
	}
	for hash, data := range repo.refresh {
		stored = append(stored, hash, data)
	}
	rows := strings.Join(stored, "\n")
	for _, secret := range []string{"code-secret", "refresh-secret", "sam-access-secret", "idp-refresh-secret", "alice@example.com", "challenge-value"} {
		if strings.Contains(rows, secret) {
			t.Errorf("the stored rows contain %q in clear", secret)
		}
	}

	got, err := rec.TakeCode(ctx, "code-secret")
	if err != nil {
		t.Fatalf("TakeCode() = %v", err)
	}
	if diff := cmp.Diff(&code, got); diff != "" {
		t.Errorf("TakeCode() mismatch (-want +got):\n%s", diff)
	}
}

func TestRecords_ATamperedRowIsTreatedAsAbsentAndLogged(t *testing.T) {
	t.Parallel()
	for name, tamper := range map[string]func(sealed string) string{
		"flipped byte":       func(s string) string { return s[:len(s)-2] + "AA" },
		"not a sealed value": func(string) string { return "plain" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newMemoryRepo()
			var logs bytes.Buffer
			rec := newTestRecords(t, repo, &logs)
			ctx := t.Context()
			if err := rec.PutCode(ctx, "code", Code{ClientID: "app", AccessToken: "sam-access-secret"}, time.Minute); err != nil {
				t.Fatalf("PutCode() = %v", err)
			}
			if err := rec.PutRefresh(ctx, "refresh", Refresh{ClientID: "app"}, time.Hour); err != nil {
				t.Fatalf("PutRefresh() = %v", err)
			}
			for hash, data := range repo.codes {
				repo.codes[hash] = tamper(data)
			}
			for hash, data := range repo.refresh {
				repo.refresh[hash] = tamper(data)
			}

			code, codeErr := rec.TakeCode(ctx, "code")
			refresh, refreshErr := rec.GetRefresh(ctx, "refresh")

			if code != nil || codeErr != nil || refresh != nil || refreshErr != nil {
				t.Errorf("tampered rows read as code=%v (%v) refresh=%v (%v), want absent without an error", code, codeErr, refresh, refreshErr)
			}
			if !strings.Contains(logs.String(), "treating it as absent") {
				t.Errorf("a tampered row left no warning; logs: %s", logs.String())
			}
			if strings.Contains(logs.String(), "sam-access-secret") {
				t.Errorf("the warning carries the record's content: %s", logs.String())
			}
		})
	}
}
