package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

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
