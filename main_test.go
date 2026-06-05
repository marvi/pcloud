package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func TestNormalizePCloudPath(t *testing.T) {
	tests := map[string]string{
		"":              "/",
		".":             "/",
		"/":             "/",
		"Shared":        "/Shared",
		"/Shared//docs": "/Shared/docs",
		`Shared\docs`:   "/Shared/docs",
	}

	for input, want := range tests {
		got := normalizePCloudPath(input)
		if got != want {
			t.Fatalf("normalizePCloudPath(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestJoinPCloudPath(t *testing.T) {
	got := joinPCloudPath("/Shared/", "photos/2026", ".", "image.jpg")
	want := "/Shared/photos/2026/image.jpg"
	if got != want {
		t.Fatalf("joinPCloudPath returned %q, want %q", got, want)
	}
}

func TestSplitPCloudPath(t *testing.T) {
	got := splitPCloudPath("/Shared/photos")
	want := []string{"Shared", "photos"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("splitPCloudPath returned %#v, want %#v", got, want)
	}
}

func TestUniqueName(t *testing.T) {
	ts := time.Date(2026, 6, 5, 12, 13, 14, 0, time.UTC)
	got := uniqueName("docs", ts)
	want := "docs-20260605-121314"
	if got != want {
		t.Fatalf("uniqueName returned %q, want %q", got, want)
	}
}

func TestUploadFileUsesPutWithContentLength(t *testing.T) {
	const contents = "test upload contents"
	dir := t.TempDir()
	localPath := filepath.Join(dir, "example file.txt")
	if err := os.WriteFile(localPath, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPut {
			t.Errorf("method = %s, want PUT", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected Authorization header")
		}
		if r.ContentLength != int64(len(contents)) {
			t.Errorf("ContentLength = %d, want %d", r.ContentLength, len(contents))
		}
		query := r.URL.Query()
		if query.Get("folderid") != "42" || query.Get("filename") != "example file.txt" {
			t.Errorf("unexpected upload query: %s", r.URL.RawQuery)
		}
		if query.Get("renameifexists") != "1" || query.Get("nopartial") != "1" {
			t.Errorf("missing upload options: %s", r.URL.RawQuery)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != contents {
			t.Errorf("body = %q, want %q", body, contents)
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(
				`{"result":0,"fileids":[123],"metadata":[{"name":"example file.txt","path":"/Shared/example file.txt","fileid":123}]}`,
			)),
			Request: r,
		}, nil
	})}

	pc := &client{
		baseURL: "https://example.invalid",
		token:   "test-token",
		http:    httpClient,
	}
	meta, err := pc.uploadFile(context.Background(), 42, localPath, true)
	if err != nil {
		t.Fatal(err)
	}
	if meta.FileID != 123 {
		t.Fatalf("FileID = %d, want 123", meta.FileID)
	}
}
