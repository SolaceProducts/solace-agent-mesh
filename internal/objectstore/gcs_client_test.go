// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectstore

import (
	"encoding/base64"
	"encoding/json"
	"hash/crc32"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const fakeGCSBucket = "sam-test-bucket"

type fakeGCSObject struct {
	body        []byte
	contentType string
	metadata    map[string]string
	hashHeader  string
}

type fakeGCSServer struct {
	mu      sync.Mutex
	objects map[string]*fakeGCSObject
}

func crc32cHeader(body []byte) string {
	sum := crc32.Checksum(body, crc32.MakeTable(crc32.Castagnoli))
	raw := []byte{byte(sum >> 24), byte(sum >> 16), byte(sum >> 8), byte(sum)}
	return "crc32c=" + base64.StdEncoding.EncodeToString(raw)
}

func (f *fakeGCSServer) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeGCSServer) notFound(w http.ResponseWriter) {
	f.writeJSON(w, http.StatusNotFound, map[string]any{
		"error": map[string]any{"code": http.StatusNotFound, "message": "No such object"},
	})
}

func (f *fakeGCSServer) resource(name string, obj *fakeGCSObject) map[string]any {
	return map[string]any{
		"name":        name,
		"bucket":      fakeGCSBucket,
		"contentType": obj.contentType,
		"metadata":    obj.metadata,
		"size":        strconv.Itoa(len(obj.body)),
		"crc32c":      strings.TrimPrefix(crc32cHeader(obj.body), "crc32c="),
	}
}

func (f *fakeGCSServer) upload(w http.ResponseWriter, r *http.Request) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		http.Error(w, "unexpected upload content type "+mediaType, http.StatusBadRequest)
		return
	}
	reader := multipart.NewReader(r.Body, params["boundary"])
	metaPart, err := reader.NextPart()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var meta struct {
		Name        string            `json:"name"`
		ContentType string            `json:"contentType"`
		Metadata    map[string]string `json:"metadata"`
	}
	if err = json.NewDecoder(metaPart).Decode(&meta); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	dataPart, err := reader.NextPart()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(dataPart)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	obj := &fakeGCSObject{body: body, contentType: meta.ContentType, metadata: meta.Metadata, hashHeader: crc32cHeader(body)}
	f.mu.Lock()
	_, exists := f.objects[meta.Name]
	if exists && r.URL.Query().Get("ifGenerationMatch") == "0" {
		f.mu.Unlock()
		f.writeJSON(w, http.StatusPreconditionFailed, map[string]any{
			"error": map[string]any{"code": http.StatusPreconditionFailed, "message": "conditionNotMet"},
		})
		return
	}
	f.objects[meta.Name] = obj
	f.mu.Unlock()
	f.writeJSON(w, http.StatusOK, f.resource(meta.Name, obj))
}

func (f *fakeGCSServer) jsonAPI(w http.ResponseWriter, r *http.Request) {
	objectsPath := "/storage/v1/b/" + fakeGCSBucket + "/o"
	name, isObject := strings.CutPrefix(r.URL.Path, objectsPath+"/")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == objectsPath && r.Method == http.MethodGet:
		prefix := r.URL.Query().Get("prefix")
		items := []map[string]any{}
		for key, obj := range f.objects {
			if strings.HasPrefix(key, prefix) {
				items = append(items, f.resource(key, obj))
			}
		}
		f.writeJSON(w, http.StatusOK, map[string]any{"items": items})
	case isObject && r.Method == http.MethodGet:
		obj, ok := f.objects[name]
		if !ok {
			f.notFound(w)
			return
		}
		f.writeJSON(w, http.StatusOK, f.resource(name, obj))
	case isObject && r.Method == http.MethodDelete:
		if _, ok := f.objects[name]; !ok {
			f.notFound(w)
			return
		}
		delete(f.objects, name)
		w.WriteHeader(http.StatusNoContent)
	default:
		f.notFound(w)
	}
}

func (f *fakeGCSServer) download(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutPrefix(r.URL.Path, "/"+fakeGCSBucket+"/")
	f.mu.Lock()
	obj, found := f.objects[name]
	f.mu.Unlock()
	if !ok || !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", obj.contentType)
	w.Header().Set("X-Goog-Hash", obj.hashHeader)
	w.Header().Set("Content-Length", strconv.Itoa(len(obj.body)))
	_, _ = w.Write(obj.body)
}

func (f *fakeGCSServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/upload/storage/v1/"):
		f.upload(w, r)
	case strings.HasPrefix(r.URL.Path, "/storage/v1/"):
		f.jsonAPI(w, r)
	default:
		f.download(w, r)
	}
}

func newFakeGCSStore(t *testing.T) (*Store, *fakeGCSServer) {
	t.Helper()
	fake := &fakeGCSServer{objects: map[string]*fakeGCSObject{}}
	return newGCSStoreForHandler(t, fake), fake
}

func newGCSStoreForHandler(t *testing.T, handler http.Handler) *Store {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse test server url: %v", err)
	}
	t.Setenv("STORAGE_EMULATOR_HOST", u.Host)
	t.Setenv("GCS_CREDENTIALS_JSON", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("GCS_PROJECT", "")
	client, err := NewFromConfig(map[string]any{"type": "gcs", "bucket_name": fakeGCSBucket})
	if err != nil {
		t.Fatalf("NewFromConfig(gcs): %v", err)
	}
	t.Cleanup(func() { _ = client.GCSClient().Close() })
	return NewStore(client)
}

func TestGCSStore_RoundTripThroughStorageClient(t *testing.T) {
	rs, _ := newFakeGCSStore(t)
	ctx := t.Context()
	key := "skills/test/skill.zip"
	md := map[string]string{"samtesthash": "abcdef"}

	if err := rs.PutWithMetadata(ctx, key, strings.NewReader("payload"), md); err != nil {
		t.Fatalf("PutWithMetadata: %v", err)
	}

	got, err := rs.Head(ctx, key)
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	if got["samtesthash"] != "abcdef" {
		t.Errorf("metadata samtesthash = %q, want abcdef", got["samtesthash"])
	}

	rc, err := rs.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	body, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if err = rc.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}
	if string(body) != "payload" {
		t.Errorf("body = %q, want payload", body)
	}

	keys, err := rs.List(ctx, "skills/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(keys) != 1 || keys[0] != key {
		t.Errorf("List = %v, want [%s]", keys, key)
	}

	if err := rs.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := rs.Head(ctx, key); !IsNotFound(err) {
		t.Errorf("Head after delete: want NotFoundError, got %T %v", err, err)
	}
}

func TestGCSStore_MissingObjectIsNotFound(t *testing.T) {
	rs, _ := newFakeGCSStore(t)
	ctx := t.Context()

	if _, err := rs.Head(ctx, "missing/key"); !IsNotFound(err) {
		t.Errorf("Head: want NotFoundError, got %T %v", err, err)
	}
	if _, err := rs.Get(ctx, "missing/key"); !IsNotFound(err) {
		t.Errorf("Get: want NotFoundError, got %T %v", err, err)
	}
	if err := rs.Delete(ctx, "missing/key"); err != nil {
		t.Errorf("Delete of a missing key must be a no-op, got %v", err)
	}
}

func TestGCSStore_CorruptedDownloadFailsChecksum(t *testing.T) {
	rs, fake := newFakeGCSStore(t)
	ctx := t.Context()
	key := "bundles/corrupt.bin"
	if err := rs.Put(ctx, key, strings.NewReader("payload")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	fake.mu.Lock()
	fake.objects[key].hashHeader = crc32cHeader([]byte("different"))
	fake.mu.Unlock()

	rc, err := rs.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	defer func() { _ = rc.Close() }()
	_, err = io.ReadAll(rc)
	if err == nil {
		t.Fatal("expected a checksum error reading a corrupted object")
	}
	if !strings.Contains(err.Error(), "bad CRC on read") {
		t.Errorf("error = %q, want it to report a bad CRC", err)
	}
}
