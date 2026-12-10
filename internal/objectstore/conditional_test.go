// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectstore

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"google.golang.org/api/googleapi"
)

func TestPutIfAbsentKeepsTheFirstWriter(t *testing.T) {
	t.Parallel()
	for _, storageType := range []string{"filesystem", "memory"} {
		t.Run(storageType, func(t *testing.T) {
			t.Parallel()
			client, err := NewFromConfig(map[string]any{"type": storageType, "base_path": t.TempDir()})
			if err != nil {
				t.Fatalf("NewFromConfig(%s): %v", storageType, err)
			}
			store := NewStore(client)
			ctx := context.Background()
			const key = "ws/scope/v/0000000001.json"

			firstErr := store.PutIfAbsent(ctx, key, strings.NewReader("first"))
			secondErr := store.PutIfAbsent(ctx, key, strings.NewReader("second"))

			if firstErr != nil {
				t.Fatalf("first PutIfAbsent(%q): %v", key, firstErr)
			}
			if !IsAlreadyExists(secondErr) {
				t.Errorf("second PutIfAbsent(%q) error = %v, want ErrAlreadyExists", key, secondErr)
			}
			rc, err := store.Get(ctx, key)
			if err != nil {
				t.Fatalf("Get(%q): %v", key, err)
			}
			defer func() { _ = rc.Close() }()
			got, err := io.ReadAll(rc)
			if err != nil {
				t.Fatalf("read %q: %v", key, err)
			}
			if string(got) != "first" {
				t.Errorf("stored content = %q, want %q", got, "first")
			}
			keys, err := store.List(ctx, "ws/")
			if err != nil {
				t.Fatalf("List(ws/): %v", err)
			}
			if len(keys) != 1 || keys[0] != key {
				t.Errorf("List(ws/) = %v, want only %q", keys, key)
			}
		})
	}
}

func TestPutIfAbsentGCSKeepsTheFirstWriter(t *testing.T) {
	store, fake := newFakeGCSStore(t)
	ctx := t.Context()
	const key = "_sam/volumes/u/v1/v/0000000001.json"

	firstErr := store.PutIfAbsent(ctx, key, strings.NewReader("first"))
	secondErr := store.PutIfAbsent(ctx, key, strings.NewReader("second"))

	if firstErr != nil {
		t.Fatalf("first PutIfAbsent(%q): %v", key, firstErr)
	}
	if !IsAlreadyExists(secondErr) {
		t.Errorf("second PutIfAbsent(%q) error = %v, want ErrAlreadyExists", key, secondErr)
	}
	fake.mu.Lock()
	got := string(fake.objects[key].body)
	fake.mu.Unlock()
	if got != "first" {
		t.Errorf("stored content = %q, want %q", got, "first")
	}
}

func TestPutIfAbsentGCSAbortsWhenTheSourceFails(t *testing.T) {
	store, _ := newFakeGCSStore(t)
	ctx := t.Context()
	const key = "manifest.json"
	body := io.MultiReader(strings.NewReader("partial"), failingReader{})
	if err := store.PutIfAbsent(ctx, key, body); !errors.Is(err, errUploadSource) {
		t.Errorf("PutIfAbsent(%q) error = %v, want %v", key, err, errUploadSource)
	}
	if _, err := store.Head(ctx, key); !IsNotFound(err) {
		t.Errorf("Head(%q) after the failed write error = %v, want not found", key, err)
	}
	if err := store.PutIfAbsent(ctx, key, strings.NewReader("complete")); err != nil {
		t.Fatalf("PutIfAbsent(%q) retry error = %v, want nil", key, err)
	}
	checkStoredBody(t, store, key, "complete")
}

func TestPutIfAbsentGCSMapsUploadErrors(t *testing.T) {
	tests := []struct {
		name       string
		bodySize   int
		uploadType string
		status     int
		wantExists bool
	}{
		{"resumable upload hits an existing key", 17 << 20, "resumable", http.StatusPreconditionFailed, true},
		{"multipart upload is forbidden", 1, "multipart", http.StatusForbidden, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newGCSStoreForHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.Query().Get("uploadType"); got != tt.uploadType {
					t.Errorf("GCS uploadType = %q, want %q", got, tt.uploadType)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, `{"error":{"message":"upload refused"}}`)
			}))
			err := store.PutIfAbsent(t.Context(), "blob", strings.NewReader(strings.Repeat("a", tt.bodySize)))
			if IsAlreadyExists(err) != tt.wantExists {
				t.Errorf("PutIfAbsent(blob) error = %v, want already-exists %v", err, tt.wantExists)
			}
			if !tt.wantExists {
				if apiErr, ok := errors.AsType[*googleapi.Error](err); !ok || apiErr.Code != tt.status {
					t.Errorf("PutIfAbsent(blob) error = %v, want GCS status %d", err, tt.status)
				}
			}
		})
	}
}

func TestPutIfAbsentConcurrentWritersPublishOnlyTheWinner(t *testing.T) {
	t.Run("filesystem", func(t *testing.T) {
		t.Parallel()
		checkConcurrentWriters(t, NewStore(NewFilesystemClient(t.TempDir())))
	})
	t.Run("memory", func(t *testing.T) {
		t.Parallel()
		client, err := NewFromConfig(map[string]any{"type": "memory"})
		if err != nil {
			t.Fatalf("NewFromConfig(memory): %v", err)
		}
		checkConcurrentWriters(t, NewStore(client))
	})
	t.Run("GCS", func(t *testing.T) {
		store, _ := newFakeGCSStore(t)
		checkConcurrentWriters(t, store)
	})
	t.Run("S3", func(t *testing.T) {
		t.Setenv("AWS_ACCESS_KEY_ID", "")
		t.Setenv("AWS_SECRET_ACCESS_KEY", "")
		store, _ := newFakeS3Store(t, fakeS3Behaviour{})
		checkConcurrentWriters(t, store)
	})
	t.Run("Azure", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		var stored string
		store := newAzureStoreForHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch r.Method {
			case http.MethodPut:
				if stored != "" && r.Header.Get("If-None-Match") == "*" {
					w.Header().Set("x-ms-error-code", "BlobAlreadyExists")
					w.WriteHeader(http.StatusConflict)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				stored = string(body)
				w.WriteHeader(http.StatusCreated)
			case http.MethodGet:
				w.Header().Set("Content-Length", strconv.Itoa(len(stored)))
				_, _ = io.WriteString(w, stored)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		checkConcurrentWriters(t, store)
	})
}

func checkConcurrentWriters(t *testing.T, store *Store) {
	t.Helper()
	const key = "volume/manifest.json"
	const writers = 8
	type result struct {
		body string
		err  error
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := make(chan struct{})
	results := make(chan result, writers)
	for i := range writers {
		go func() {
			body := "writer " + strconv.Itoa(i)
			<-start
			results <- result{body: body, err: store.PutIfAbsent(ctx, key, strings.NewReader(body))}
		}()
	}
	close(start)
	var winningBody string
	var winners int
	for range writers {
		select {
		case <-ctx.Done():
			t.Fatalf("PutIfAbsent(%q) writers did not finish: %v", key, ctx.Err())
		case result := <-results:
			if result.err == nil {
				winners++
				winningBody = result.body
			} else if !IsAlreadyExists(result.err) {
				t.Errorf("PutIfAbsent(%q) for %s error = %v, want already-exists", key, result.body, result.err)
			}
		}
	}
	if winners != 1 {
		t.Fatalf("PutIfAbsent(%q) successful writes = %d, want 1", key, winners)
	}
	checkStoredBody(t, store, key, winningBody)
}

func checkStoredBody(t *testing.T, store *Store, key, want string) {
	t.Helper()
	rc, err := store.Get(t.Context(), key)
	if err != nil {
		t.Fatalf("Get(%q): %v", key, err)
	}
	defer func() { _ = rc.Close() }()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read %q: %v", key, err)
	}
	if string(got) != want {
		t.Errorf("Get(%q) body = %q, want %q", key, got, want)
	}
}

func TestPutIfAbsentAzureSendsIfNoneMatchAndMapsConflicts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		status     int
		errorCode  string
		wantExists bool
		wantErr    bool
	}{
		{"created", http.StatusCreated, "", false, false},
		{"blob already exists", http.StatusConflict, "BlobAlreadyExists", true, true},
		{"condition not met", http.StatusPreconditionFailed, "ConditionNotMet", true, true},
		{"authorization failure", http.StatusForbidden, "AuthorizationFailure", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var finalIfNoneMatch string
			store := newAzureStoreForHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if r.URL.Query().Get("comp") == "block" {
					w.WriteHeader(http.StatusCreated)
					return
				}
				mu.Lock()
				finalIfNoneMatch = r.Header.Get("If-None-Match")
				mu.Unlock()
				if tt.errorCode != "" {
					w.Header().Set("x-ms-error-code", tt.errorCode)
				}
				w.WriteHeader(tt.status)
			}))

			err := store.PutIfAbsent(t.Context(), "_sam/volumes/u/v1/v/0000000001.json", strings.NewReader("{}"))

			mu.Lock()
			gotIfNoneMatch := finalIfNoneMatch
			mu.Unlock()
			if gotIfNoneMatch != "*" {
				t.Errorf("If-None-Match on the write that creates the blob = %q, want *", gotIfNoneMatch)
			}
			if (err != nil) != tt.wantErr || IsAlreadyExists(err) != tt.wantExists {
				t.Errorf("PutIfAbsent error = %v, want error %v and already-exists %v", err, tt.wantErr, tt.wantExists)
			}
		})
	}
}

func newAzureStoreForHandler(t *testing.T, handler http.Handler) *Store {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	connStr := "DefaultEndpointsProtocol=http;AccountName=acct;AccountKey=" +
		base64.StdEncoding.EncodeToString([]byte("key")) + ";BlobEndpoint=" + srv.URL + "/acct;"
	client, err := newAzureFromConfig(map[string]any{"bucket_name": "c", "connection_string": connStr})
	if err != nil {
		t.Fatalf("newAzureFromConfig: %v", err)
	}
	return NewStore(client)
}

func TestPutIfAbsentFilesystemLeavesNoTempFileOnConflict(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	store := NewStore(NewFilesystemClient(base))
	ctx := context.Background()
	if err := store.PutIfAbsent(ctx, "k/a", strings.NewReader("1")); err != nil {
		t.Fatalf("PutIfAbsent(k/a): %v", err)
	}
	if err := store.PutIfAbsent(ctx, "k/a", strings.NewReader("2")); !IsAlreadyExists(err) {
		t.Fatalf("second PutIfAbsent(k/a) error = %v, want ErrAlreadyExists", err)
	}

	entries, err := os.ReadDir(base + "/k")
	if err != nil {
		t.Fatalf("ReadDir(k): %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "a" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("files under k = %v, want only a", names)
	}
}

type listingReader struct {
	io.Reader
	list func()
}

func (r listingReader) Read(p []byte) (int, error) {
	r.list()
	return r.Reader.Read(p)
}

func TestFilesystemListOmitsStagingFilesDuringWrites(t *testing.T) {
	t.Parallel()
	store := NewStore(NewFilesystemClient(t.TempDir()))
	ctx := t.Context()
	const existing = "k/.existing.tmp.123"
	if err := store.Put(ctx, existing, strings.NewReader("published")); err != nil {
		t.Fatalf("Put(%q): %v", existing, err)
	}
	listDuringWrite := func() {
		t.Helper()
		keys, err := store.List(ctx, "k/")
		if err != nil || len(keys) != 1 || keys[0] != existing {
			t.Errorf("List(k/) during a write = %v, %v, want [%s] and nil", keys, err, existing)
		}
	}
	const key = "k/manifest.json"
	const payload = "pending"
	body := listingReader{Reader: strings.NewReader(payload), list: listDuringWrite}
	if err := store.PutIfAbsent(ctx, key, body); err != nil {
		t.Fatalf("PutIfAbsent(%q): %v", key, err)
	}
	if err := store.Delete(ctx, key); err != nil {
		t.Fatalf("Delete(%q): %v", key, err)
	}
	body.Reader = strings.NewReader(payload)
	if err := store.Put(ctx, key, body); err != nil {
		t.Fatalf("Put(%q): %v", key, err)
	}
}

func TestPutIfAbsentS3SendsIfNoneMatchAndMapsPreconditionFailed(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	tests := []struct {
		name       string
		status     int
		body       string
		wantExists bool
		wantErr    bool
	}{
		{"created", http.StatusOK, "", false, false},
		{"already exists", http.StatusPreconditionFailed, "<Error><Code>PreconditionFailed</Code><Message>m</Message></Error>", true, true},
		{"concurrent conditional write", http.StatusConflict, "<Error><Code>ConditionalRequestConflict</Code><Message>m</Message></Error>", false, true},
		{"access denied", http.StatusForbidden, "<Error><Code>AccessDenied</Code><Message>m</Message></Error>", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotIfNoneMatch string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotIfNoneMatch = r.Header.Get("If-None-Match")
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(srv.Close)
			client, err := newS3FromConfig(map[string]any{
				"bucket_name":           "b",
				"endpoint_url":          srv.URL,
				"aws_access_key_id":     "k",
				"aws_secret_access_key": "s",
				"retry_max_attempts":    1,
			})
			if err != nil {
				t.Fatalf("newS3FromConfig: %v", err)
			}

			err = NewStore(client).PutIfAbsent(context.Background(), "ws/s/v/0000000001.json", strings.NewReader("{}"))

			if gotIfNoneMatch != "*" {
				t.Errorf("If-None-Match header = %q, want *", gotIfNoneMatch)
			}
			if (err != nil) != tt.wantErr || IsAlreadyExists(err) != tt.wantExists {
				t.Errorf("PutIfAbsent error = %v, want error %v and already-exists %v", err, tt.wantErr, tt.wantExists)
			}
			if tt.wantErr && !tt.wantExists {
				if respErr, ok := errors.AsType[*awshttp.ResponseError](err); !ok || respErr.HTTPStatusCode() != tt.status {
					t.Errorf("PutIfAbsent error = %v, want S3 status %d", err, tt.status)
				}
			}
		})
	}
}

type fakeS3Behaviour struct {
	ignoreIfNoneMatch          bool
	putStatus                  int
	secondPutStatus            int
	laterKeyExistsStatus       int
	overlappingLaterWritersWin bool
	deleteStatus               int
}

type fakeS3Bucket struct {
	behaviour fakeS3Behaviour
	mu        sync.Mutex
	objects   map[string]string
	keyOrder  []string
	arrivals  map[string]int
	overlap   map[string]chan struct{}
}

func (f *fakeS3Bucket) isLaterKey(key string) bool {
	if !slices.Contains(f.keyOrder, key) {
		f.keyOrder = append(f.keyOrder, key)
	}
	return f.keyOrder[0] != key
}

func (f *fakeS3Bucket) putOverlapping(w http.ResponseWriter, r *http.Request, body []byte) {
	key := r.URL.Path
	f.mu.Lock()
	if _, exists := f.objects[key]; exists {
		f.mu.Unlock()
		writeS3Error(w, http.StatusPreconditionFailed, "PreconditionFailed")
		return
	}
	if f.overlap[key] == nil {
		f.overlap[key] = make(chan struct{})
	}
	f.arrivals[key]++
	overlapping := f.overlap[key]
	if f.arrivals[key] == 2 {
		close(overlapping)
	}
	f.mu.Unlock()
	select {
	case <-overlapping:
	case <-r.Context().Done():
		return
	}
	f.mu.Lock()
	f.objects[key] = string(body)
	f.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (f *fakeS3Bucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	if r.Method == http.MethodPut && f.behaviour.overlappingLaterWritersWin && f.isLaterKey(r.URL.Path) {
		f.mu.Unlock()
		f.putOverlapping(w, r, body)
		return
	}
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		if f.behaviour.putStatus != 0 {
			writeS3Error(w, f.behaviour.putStatus, "AccessDenied")
			return
		}
		_, exists := f.objects[r.URL.Path]
		if exists && f.behaviour.secondPutStatus != 0 {
			writeS3Error(w, f.behaviour.secondPutStatus, "InternalError")
			return
		}
		if exists && f.behaviour.laterKeyExistsStatus != 0 && f.isLaterKey(r.URL.Path) {
			writeS3Error(w, f.behaviour.laterKeyExistsStatus, "ConditionalRequestConflict")
			return
		}
		if exists && r.Header.Get("If-None-Match") == "*" && !f.behaviour.ignoreIfNoneMatch {
			writeS3Error(w, http.StatusPreconditionFailed, "PreconditionFailed")
			return
		}
		f.objects[r.URL.Path] = string(body)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		stored, exists := f.objects[r.URL.Path]
		if !exists {
			writeS3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		_, _ = io.WriteString(w, stored)
	case http.MethodDelete:
		if f.behaviour.deleteStatus != 0 {
			writeS3Error(w, f.behaviour.deleteStatus, "AccessDenied")
			return
		}
		delete(f.objects, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func writeS3Error(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<Error><Code>"+code+"</Code><Message>m</Message></Error>")
}

func newFakeS3Store(t *testing.T, behaviour fakeS3Behaviour) (*Store, *fakeS3Bucket) {
	t.Helper()
	fake := &fakeS3Bucket{behaviour: behaviour, objects: map[string]string{}, arrivals: map[string]int{}, overlap: map[string]chan struct{}{}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	client, err := newS3FromConfig(map[string]any{
		"bucket_name":           "b",
		"endpoint_url":          srv.URL,
		"aws_access_key_id":     "k",
		"aws_secret_access_key": "s",
		"retry_max_attempts":    1,
	})
	if err != nil {
		t.Fatalf("newS3FromConfig: %v", err)
	}
	return NewStore(client), fake
}

func TestProbeConditionalWriteOnS3(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	tests := []struct {
		name            string
		behaviour       fakeS3Behaviour
		wantErr         bool
		wantUnsupported bool
		wantObjectsLeft int
	}{
		{"store honours If-None-Match", fakeS3Behaviour{}, false, false, 0},
		{"store overwrites despite If-None-Match", fakeS3Behaviour{ignoreIfNoneMatch: true}, true, true, 0},
		{"store refuses writes", fakeS3Behaviour{putStatus: http.StatusForbidden}, true, false, 0},
		{"second write fails for another reason", fakeS3Behaviour{secondPutStatus: http.StatusInternalServerError}, true, false, 0},
		{"store refuses deletes", fakeS3Behaviour{deleteStatus: http.StatusForbidden}, true, false, 1},
		{"store overwrites and refuses deletes", fakeS3Behaviour{ignoreIfNoneMatch: true, deleteStatus: http.StatusForbidden}, true, true, 1},
		{"store lets overlapping writers both create the object", fakeS3Behaviour{overlappingLaterWritersWin: true}, true, true, 0},
		{"store refuses concurrent losers with a conflict", fakeS3Behaviour{laterKeyExistsStatus: http.StatusConflict}, false, false, 0},
		{"concurrent losers fail for another reason", fakeS3Behaviour{laterKeyExistsStatus: http.StatusInternalServerError}, true, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, fake := newFakeS3Store(t, tt.behaviour)

			err := store.ProbeConditionalWrite(t.Context())

			if (err != nil) != tt.wantErr || errors.Is(err, ErrConditionalWriteUnsupported) != tt.wantUnsupported {
				t.Errorf("ProbeConditionalWrite() error = %v, want error %v and unsupported %v", err, tt.wantErr, tt.wantUnsupported)
			}
			fake.mu.Lock()
			left := slices.Collect(maps.Keys(fake.objects))
			fake.mu.Unlock()
			if len(left) != tt.wantObjectsLeft {
				t.Errorf("objects left in the bucket = %d, want %d", len(left), tt.wantObjectsLeft)
			}
			for _, key := range left {
				if !strings.HasPrefix(key, "/b/_sam/volumes/probe/") {
					t.Errorf("probe left %q, want every probe key under _sam/volumes/probe/", key)
				}
			}
		})
	}
}

func TestProbeConditionalWritePassesAndCleansUpOnLocalStores(t *testing.T) {
	t.Parallel()
	for _, storageType := range []string{"filesystem", "memory"} {
		t.Run(storageType, func(t *testing.T) {
			t.Parallel()
			client, err := NewFromConfig(map[string]any{"type": storageType, "base_path": t.TempDir()})
			if err != nil {
				t.Fatalf("NewFromConfig(%s): %v", storageType, err)
			}
			store := NewStore(client)

			if probeErr := store.ProbeConditionalWrite(t.Context()); probeErr != nil {
				t.Fatalf("ProbeConditionalWrite() error = %v, want nil", probeErr)
			}
			keys, err := store.List(t.Context(), "_sam/")
			if err != nil {
				t.Fatalf("List(_sam/): %v", err)
			}
			if len(keys) != 0 {
				t.Errorf("keys left under _sam/ = %v, want none", keys)
			}
		})
	}
}

type failingReader struct{}

var errUploadSource = errors.New("upload source broke")

func (failingReader) Read([]byte) (int, error) {
	return 0, errUploadSource
}

func TestPutIfAbsentRefusesWithoutPublishingAnything(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		storageType string
		key         string
		body        io.Reader
	}{
		{"filesystem reader fails", "filesystem", "k/a", failingReader{}},
		{"memory reader fails", "memory", "k/a", failingReader{}},
		{"filesystem key escapes the base path", "filesystem", "../escape", strings.NewReader("x")},
		{"filesystem key names the store root", "filesystem", ".", strings.NewReader("x")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			client, err := NewFromConfig(map[string]any{"type": tt.storageType, "base_path": base + "/root"})
			if err != nil {
				t.Fatalf("NewFromConfig(%s): %v", tt.storageType, err)
			}
			store := NewStore(client)

			err = store.PutIfAbsent(t.Context(), tt.key, tt.body)

			if err == nil || IsAlreadyExists(err) {
				t.Errorf("PutIfAbsent(%q) error = %v, want a failure that is not already-exists", tt.key, err)
			}
			keys, err := store.List(t.Context(), "")
			if err != nil {
				t.Fatalf("List(): %v", err)
			}
			if len(keys) != 0 {
				t.Errorf("keys after the failed write = %v, want none", keys)
			}
			if _, statErr := os.Stat(base + "/escape"); !os.IsNotExist(statErr) {
				t.Errorf("Stat(escape) error = %v, want not-exist", statErr)
			}
		})
	}
}

func TestPutIfAbsentRefusesAnUnknownStorageType(t *testing.T) {
	t.Parallel()
	store := NewStore(&Client{storageType: "ftp"})

	err := store.PutIfAbsent(t.Context(), "k", strings.NewReader("x"))

	if err == nil || IsAlreadyExists(err) {
		t.Errorf("PutIfAbsent on storage type ftp error = %v, want an unsupported-type failure", err)
	}
}
