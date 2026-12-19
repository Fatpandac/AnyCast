package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenNewAndExistingDatabase(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := openDB()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO inbox_item(id,source_url,status) VALUES ('yt-01234567890','https://youtu.be/01234567890','ready')`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var state string
	var attempt int
	var code string
	if err = db.QueryRow(`SELECT status,attempt,failure_code FROM inbox_item`).Scan(&state, &attempt, &code); err != nil || state != "ready" || attempt != 0 || code != "" {
		t.Fatal(state, attempt, code, err)
	}
}
func TestPublicFeedsAndOrigin(t *testing.T) {
	a := testServer(t)
	if err := os.WriteFile("config.yaml", []byte(`admin:
  passkey_origin: https://pod.example.com
  passkeys: [{id: abc, public_key: xyz, sign_count: 0}]
podcasts:
  - name: demo
    url: https://www.youtube.com/playlist?list=demo
    update_period_cron: '0 1 * * 1'
    yt_dlp_options:
      http_headers: {Authorization: private-value}
`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/podcasts", "/podcasts/demo"} {
		if strings.Contains(request(t, a, "GET", path, "", 200), "private-value") {
			t.Error("public API leaked private downloader options", path)
		}
	}
	for _, path := range []string{"/api/admin/settings", "/api/admin/passkeys/register/options", "/settings"} {
		method := "GET"
		if strings.Contains(path, "register") {
			method = "POST"
		}
		r := httptest.NewRequest(method, "http://localhost"+path, nil)
		w := httptest.NewRecorder()
		a.routes().ServeHTTP(w, r)
		if w.Code != 401 && w.Code != 303 {
			t.Errorf("%s: unauthenticated %d", path, w.Code)
		}
	}
	request(t, a, "POST", "/api/admin/passkeys/login/options", "", 403)
	request(t, a, "GET", "/inbox/install.user.js", "", 303)
	request(t, a, "PUT", "/api/admin/settings/passkey-origin", `{"origin":"https://www.youtube.com"}`, 422)
	request(t, a, "PUT", "/api/admin/settings/passkey-origin", `{"origin":"https://else.example.com"}`, 200)
	if !strings.Contains(request(t, a, "PUT", "/api/admin/settings/passkey-origin", `{"origin":"https://pod.example.com"}`, 200), `"passkey_count":1`) {
		t.Fatal("legacy credential was lost")
	}
}
func TestLogPagingAndCookieConflicts(t *testing.T) {
	a := testServer(t)
	if err := os.Mkdir("logs", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("first\n"+strings.Repeat("entry\n", 100)), 0600); err != nil {
		t.Fatal(err)
	}
	var page struct {
		Before, After string
		Lines         []string
	}
	if err := json.Unmarshal([]byte(request(t, a, "GET", "/api/admin/logs", "", 200)), &page); err != nil || len(page.Lines) != 100 {
		t.Fatal(page, err)
	}
	if !strings.Contains(request(t, a, "GET", "/api/admin/logs?before="+page.Before, "", 200), "first") {
		t.Fatal("lost older lines")
	}
	if _, err := (runtimeLog{}).Write([]byte("fresh\n")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(request(t, a, "GET", "/api/admin/logs?after="+page.After, "", 200), `["fresh"]`) {
		t.Fatal("cursor did not advance")
	}
	if err := os.WriteFile("cookies", []byte("# Netscape HTTP Cookie File\n"), 0600); err != nil {
		t.Fatal(err)
	}
	request(t, a, "PUT", "/api/admin/settings", `{"server":{"port":9000,"host":"localhost"},"youtube":{"cookies_file":"cookies"}}`, 200)
	body := request(t, a, "GET", "/api/admin/settings/cookies", "", 200)
	if err := os.WriteFile("cookies", []byte("# HTTP Cookie File\n"), 0600); err != nil {
		t.Fatal(err)
	}
	request(t, a, "PUT", "/api/admin/settings/cookies", body, 409)
}
func TestDownloadIdentityAndRecovery(t *testing.T) {
	a := testServer(t)
	tool, err := filepath.Abs("yt-dlp")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(tool, []byte(`#!/bin/sh
case " $* " in *" --version "*) echo 2026.12.1; exit;; esac
while [ "$1" != '--paths' ]; do shift || exit 1; done
printf 'new' > "$2/audio.m4a"
echo '{"id":"BV1234567890_p1","title":"part 1"}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	y := youtube{Binary: tool}
	if err = checkVersion(t.Context(), tool); err != nil {
		t.Fatal(err)
	}
	if _, err = a.download(y, nil, "https://www.bilibili.com/video/BV1234567890/?p=2", "inbox-media", "bili-BV1234567890-p2", true); err == nil {
		t.Fatal("published wrong part")
	}
	if _, err = a.download(y, nil, "https://www.bilibili.com/video/BV1234567890/?p=1", "inbox-media", "bili-BV1234567890-p1", true); err != nil {
		t.Fatal(err)
	}
	if _, err = a.download(y, nil, "https://www.bilibili.com/video/BV1234567891", "downloads/demo", "BV1234567891", false); err == nil {
		t.Fatal("published different BV")
	}
}
