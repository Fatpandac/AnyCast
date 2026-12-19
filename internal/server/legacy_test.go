package server

import (
	"database/sql"
	"encoding/xml"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Fatpandac/AnyCast/internal/database"
)

// Use the previous release's schema and password/token formats, not the current Go writers.
func TestLegacyInstallation(t *testing.T) {
	fixture, err := os.ReadFile("testdata/legacy.sql")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("ANYCAST_ADMIN_USERNAME", "admin")
	t.Setenv("ANYCAST_INBOX_TOKEN", "")
	const config = `admin:
  password_hash: pbkdf2_sha256$200000$6d0bd50e912d85e4658bef83f4640e3b$50fcf3690201bb7d565c6099bf1ba9b712d09ec90998b13acef0ee3b82a5cb64
podcasts:
  - name: demo
    url: https://www.youtube.com/playlist?list=example
    update_period_cron: '0 6 * * 0'
`
	if err := os.MkdirAll("downloads/demo", 0700); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{"config.yaml": config, "downloads/demo/A #1.m4a": "original"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old, err := sql.Open("sqlite", "database.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(string(fixture)); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := database.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := newApp(t.Context(), db)
	handler := a.routes()
	admin := httptest.NewRequest("GET", "http://localhost/api/admin/podcasts", nil)
	admin.SetBasicAuth("admin", "fixture-password")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, admin)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"episode_count":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	var feed struct {
		ID    string    `xml:"channel>item>guid"`
		Audio enclosure `xml:"channel>item>enclosure"`
	}
	if err := xml.Unmarshal([]byte(request(t, a, "GET", "/rss/demo", "", 200)), &feed); err != nil || feed.ID != "abcdefghijk" || feed.Audio.Length != 8 {
		t.Fatal(feed, err)
	}
	r := httptest.NewRequest("GET", feed.Audio.URL, nil)
	r.Header.Set("Range", "bytes=1-3")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "rig" {
		t.Fatal(w.Code, w.Body.String())
	}
	r = httptest.NewRequest("POST", "http://localhost/api/inbox/add?url=https://youtu.be/01234567890", nil)
	r.Header.Set("Authorization", "Bearer ac1_"+strings.Repeat("a", 24)+"_"+strings.Repeat("b", 43))
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 202 || !strings.Contains(w.Body.String(), `"status":"ready"`) || !strings.Contains(w.Body.String(), `"attempt":0`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
