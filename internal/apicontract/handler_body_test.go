// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apicontract

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type uploadWidgetRequest struct {
	ID    string       `path:"id" json:"-"`
	File  UploadedFile `form:"file" json:"-"`
	Notes string       `form:"notes" json:"-"`
}

type putWidgetChunkRequest struct {
	WidgetID string  `path:"widgetId" json:"-"`
	Index    int     `path:"id" json:"-"`
	Chunk    RawBody `json:"-"`
}

type getBuiltinWidgetRequest struct {
	ID string `path:"id,builtin" json:"-"`
}

func bodyMux(got *any) *http.ServeMux {
	mux := http.NewServeMux()
	for pattern, h := range map[string]Handler{
		"PUT /widgets/{id}/bundle": Handle(func(_ context.Context, req uploadWidgetRequest) (widget, error) {
			*got = req
			return widget{ID: req.ID, Type: "widget"}, nil
		}, "Unable to upload widget bundle"),
		"PUT /widgets/{widgetId}/chunks/{id}": Handle(func(_ context.Context, req putWidgetChunkRequest) (struct{}, error) {
			*got = req
			return struct{}{}, nil
		}, "Unable to store chunk"),
		"GET /widgets/{id}": Handle(func(_ context.Context, req getBuiltinWidgetRequest) (widget, error) {
			*got = req
			return widget{ID: req.ID, Type: "widget"}, nil
		}, "Unable to get widget"),
		"GET /widgets/{id}/bundle": Handle(func(_ context.Context, req getWidgetRequest) (FileResponse, error) {
			if req.ID != widgetID {
				return FileResponse{}, errors.New("no bundle")
			}
			return FileResponse{ContentType: "application/zip", Filename: "my widget.zip", Size: 3, Headers: map[string]string{"X-Truncated": "true", "Content-Security-Policy": "default-src *", "X-Content-Type-Options": "sniff"}, Body: io.NopCloser(strings.NewReader("zip"))}, nil
		}, "Unable to download widget bundle"),
	} {
		mux.HandleFunc(pattern, h.serve)
	}
	return mux
}

func multipartRequest(t *testing.T, target string, files, values map[string]string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for name, content := range files {
		part, err := mw.CreateFormFile(name, name+".zip")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte(content))
	}
	for name, value := range values {
		if err := mw.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPut, target, &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

func TestHandle_BindsMultipartForm(t *testing.T) {
	var got any
	mux := bodyMux(&got)
	rec := serveWidgetRequest(mux, multipartRequest(t, "/widgets/"+widgetID+"/bundle",
		map[string]string{"file": "PK-bytes"}, map[string]string{"notes": "v2"}))
	expectStatus(t, rec, http.StatusOK)
	req := got.(uploadWidgetRequest)
	if req.File.Name != "file.zip" || string(req.File.Data) != "PK-bytes" || req.Notes != "v2" || req.ID != widgetID {
		t.Errorf("bound %+v", req)
	}
}

func TestHandle_MultipartFormProblems(t *testing.T) {
	mux := bodyMux(new(any))
	target := "/widgets/" + widgetID + "/bundle"

	missing := serveWidgetRequest(mux, multipartRequest(t, target, nil, map[string]string{"notes": "v2"}))
	expectDetail(t, missing, http.StatusUnprocessableEntity, "file")

	both := serveWidgetRequest(mux, multipartRequest(t, target, nil, map[string]string{"extra": "x"}))
	body := decodeError(t, both)
	expectStatus(t, both, http.StatusBadRequest)
	if body.ValidationDetails["extra"] == nil || body.ValidationDetails["file"] == nil {
		t.Errorf("want both the unknown and the missing part listed, got %v", body.ValidationDetails)
	}

	misplaced := serveWidgetRequest(mux, multipartRequest(t, target, map[string]string{"file": "a", "notes": "b"}, nil))
	expectDetail(t, misplaced, http.StatusBadRequest, "notes")

	notMultipart := serveWidget(mux, http.MethodPut, target, `{"file":"x"}`)
	expectStatus(t, notMultipart, http.StatusBadRequest)
	decodeError(t, notMultipart)
}

func TestHandle_BindsRawBodyAndIndex(t *testing.T) {
	var got any
	mux := bodyMux(&got)
	rec := serveWidget(mux, http.MethodPut, "/widgets/"+widgetID+"/chunks/3", "chunk-bytes")
	expectStatus(t, rec, http.StatusNoContent)
	if req := got.(putWidgetChunkRequest); req.Index != 3 || string(req.Chunk) != "chunk-bytes" {
		t.Errorf("bound %+v", req)
	}
	for _, bad := range []string{"-1", "03", "x", "9999999999999999999999"} {
		expectDetail(t, serveWidget(mux, http.MethodPut, "/widgets/"+widgetID+"/chunks/"+bad, "c"), http.StatusBadRequest, "id")
	}
}

func TestHandle_BuiltinPathTakesAUUIDOrABuiltinID(t *testing.T) {
	var got any
	mux := bodyMux(&got)
	for _, id := range []string{widgetID, "builtin_artifact_tools", "sam-docs"} {
		expectStatus(t, serveWidget(mux, http.MethodGet, "/widgets/"+id, ""), http.StatusOK)
		if req := got.(getBuiltinWidgetRequest); req.ID != id {
			t.Errorf("bound %q, want %q", req.ID, id)
		}
	}
	for _, bad := range []string{"Sam-Docs", "sam--docs", "sam_docs_", "a.b"} {
		expectDetail(t, serveWidget(mux, http.MethodGet, "/widgets/"+bad, ""), http.StatusBadRequest, "id")
	}
}

func TestHandle_FileResponse(t *testing.T) {
	mux := bodyMux(new(any))
	rec := serveWidget(mux, http.MethodGet, "/widgets/"+widgetID+"/bundle", "")
	expectStatus(t, rec, http.StatusOK)
	for header, want := range map[string]string{
		"Content-Type":            "application/zip",
		"Content-Disposition":     "attachment; filename*=UTF-8''my%20widget.zip",
		"Content-Length":          "3",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"X-Truncated":             "true",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if rec.Body.String() != "zip" {
		t.Errorf("body %q", rec.Body.String())
	}

	failed := serveWidget(mux, http.MethodGet, "/widgets/019f9b46-77bc-76ba-a494-017487b5f5c5/bundle", "")
	expectStatus(t, failed, http.StatusInternalServerError)
	if decodeError(t, failed).Message != "Unable to download widget bundle" {
		t.Errorf("a failure before streaming sends the envelope, got %s", failed.Body.String())
	}
}

func TestWriteBodyReadError_TooLargeIs413(t *testing.T) {
	rec := httptest.NewRecorder()
	writeBodyReadError(rec, &http.MaxBytesError{Limit: 1})
	expectStatus(t, rec, http.StatusRequestEntityTooLarge)
	if decodeError(t, rec).Message != MsgBodyTooLarge {
		t.Errorf("message %s", rec.Body.String())
	}
}

func streamedFileServer(t *testing.T, file func() StreamedFile) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux, "", []Route{{Method: http.MethodGet, Path: "/export",
		Handler: Handle(func(context.Context, struct{}) (StreamedFile, error) { return file(), nil }, "Unable to export")}},
		func(_ Route, next http.HandlerFunc) http.HandlerFunc { return next }, nil)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestHandle_StreamedFileAnnouncesItsTrailersAndSendsThemAfterTheFile(t *testing.T) {
	srv := streamedFileServer(t, func() StreamedFile {
		return StreamedFile{ContentType: "text/csv", Filename: "my export.csv",
			Headers:  map[string]string{"Content-Type": "text/html", "X-Rows-Estimate": "2"},
			Trailers: []string{"X-Rows"},
			Write: func(w io.Writer, flush func()) (map[string]string, error) {
				_, err := io.WriteString(w, "a,b\n")
				flush()
				return map[string]string{"X-Rows": "1"}, err
			}}
	})

	resp, err := srv.Client().Get(srv.URL + "/export")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, announced := resp.Trailer["X-Rows"]
	body, err := io.ReadAll(resp.Body)

	if err != nil || string(body) != "a,b\n" || !announced || resp.Trailer.Get("X-Rows") != "1" {
		t.Errorf("body %q (error %v), X-Rows announced %v and sent as %q; want the file, then trailer 1", body, err, announced, resp.Trailer.Get("X-Rows"))
	}
	for header, want := range map[string]string{
		"Content-Type":            "text/csv",
		"Content-Disposition":     "attachment; filename*=UTF-8''my%20export.csv",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"X-Rows-Estimate":         "2",
	} {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q, since a route's own headers never override the file headers", header, got, want)
		}
	}
}

func TestHandle_AStreamedFileThatFailsPartwayBreaksTheTransfer(t *testing.T) {
	srv := streamedFileServer(t, func() StreamedFile {
		return StreamedFile{ContentType: "text/csv", Filename: "x.csv", Trailers: []string{"X-Rows"},
			Write: func(w io.Writer, flush func()) (map[string]string, error) {
				_, _ = io.WriteString(w, "a,b\n")
				flush()
				return nil, errors.New("statement timeout")
			}}
	})

	resp, err := srv.Client().Get(srv.URL + "/export")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, readErr := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK || readErr == nil || resp.Trailer.Get("X-Rows") != "" {
		t.Errorf("status %d, read error %v, X-Rows %q; want 200, a broken transfer and no trailer", resp.StatusCode, readErr, resp.Trailer.Get("X-Rows"))
	}
}

func TestHandle_AStreamedFileIsNotBuiltForAHeadRequest(t *testing.T) {
	var built atomic.Int32
	srv := streamedFileServer(t, func() StreamedFile {
		built.Add(1)
		return StreamedFile{ContentType: "text/csv", Filename: "x.csv",
			Write: func(io.Writer, func()) (map[string]string, error) { return nil, nil }}
	})

	resp, err := srv.Client().Head(srv.URL + "/export")
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodGet || built.Load() != 0 {
		t.Errorf("HEAD answered %d with Allow %q and built the file %d times; want 405, GET and never", resp.StatusCode, resp.Header.Get("Allow"), built.Load())
	}
}

func TestHandle_AStreamedFileWriteFailsWhenTheClientStopsReading(t *testing.T) {
	writeErr := make(chan error, 1)
	srv := streamedFileServer(t, func() StreamedFile {
		return StreamedFile{ContentType: "text/csv", Filename: "x.csv", StallTimeout: 100 * time.Millisecond,
			Write: func(w io.Writer, _ func()) (map[string]string, error) {
				chunk := bytes.Repeat([]byte("a"), 64<<10)
				for range 4096 {
					if _, err := w.Write(chunk); err != nil {
						writeErr <- err
						return nil, err
					}
				}
				writeErr <- nil
				return nil, nil
			}}
	})
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := io.WriteString(conn, "GET /export HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatalf("send request: %v", err)
	}

	select {
	case err := <-writeErr:
		if err == nil {
			t.Error("a client that never read took the whole file, want a write that fails once it stalls")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a write to a client that stopped reading never failed")
	}
}
