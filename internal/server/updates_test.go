package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func tarball(t *testing.T, script string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "anycast", Mode: 0755, Size: int64(len(script)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte(script))
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestApplicationUpdate(t *testing.T) {
	const next = "20990101-000000"
	script := "#!/bin/sh\necho " + next + "\n"
	archive := tarball(t, script)
	sum := sha256.Sum256(archive)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q,"target_commitish":"bbbb","assets":[{"name":"anycast-%s-%s-%s.tar.gz","browser_download_url":"http://%s/asset","digest":%q}]}`, next, next, runtime.GOOS, runtime.GOARCH, r.Host, digest)
		case "/compare/aaaa...bbbb":
			w.Write([]byte(`{"commits":[{"sha":"1111111aaa","commit":{"message":"Older change","author":{"date":"2099-01-01T00:00:00Z"}}},{"sha":"2222222bbb","commit":{"message":"Fix downloads\n\nbody","author":{"date":"2099-01-02T00:00:00Z"}}}]}`))
		case "/asset":
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	oldAPI, oldVersion, oldCommit := releaseAPI, Version, Commit
	releaseAPI, Version, Commit = gh.URL, "20260101-000000", "aaaa"
	t.Cleanup(func() { releaseAPI, Version, Commit = oldAPI, oldVersion, oldCommit })

	a := testServer(t)
	body := request(t, a, "POST", "/api/admin/updates/check", "", 200)
	for _, want := range []string{`"update_available":true`, `"can_update":true`, `"latest_version":"` + next, "2222222 · 2099-01-02T00:00:00Z\\nFix downloads\\n\\nbody\\n\\n1111111"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
	request(t, a, "POST", "/api/admin/updates/install", `{"target":"20990102-000000"}`, 409)

	exe := filepath.Join(t.TempDir(), "anycast")
	os.WriteFile(exe, []byte("old"), 0755)
	if err := replaceBinary(t.Context(), gh.URL+"/asset", "sha256:00", next, exe); err == nil {
		t.Fatal("accepted a tarball with the wrong digest")
	}
	if err := replaceBinary(t.Context(), gh.URL+"/asset", digest, "20990102-000000", exe); err == nil {
		t.Fatal("accepted a binary reporting the wrong version")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatal("failed update changed the executable")
	}
	if err := replaceBinary(t.Context(), gh.URL+"/asset", digest, next, exe); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != script {
		t.Fatal("executable not replaced")
	}
	if b, _ := os.ReadFile(exe + ".previous"); string(b) != "old" {
		t.Fatal("previous executable not kept")
	}
}
