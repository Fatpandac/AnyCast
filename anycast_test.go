package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLegacyCron(t *testing.T) {
	for _, tc := range []struct{ spec, want string }{
		{"0 12 * * 0", "2026-01-05"}, {"0 12 * * 6", "2026-01-04"}, {"0 12 5 * mon", "2026-01-05"}, {"0 12 * * 0-4", "2026-01-02"},
	} {
		s, err := schedule(tc.spec)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Next(time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC)).Format("2006-01-02"); got != tc.want {
			t.Errorf("%s: got %s", tc.spec, got)
		}
	}
}
func TestVideoIdentity(t *testing.T) {
	for raw, want := range map[string]string{
		"https://www.bilibili.com/video/BV1234567890?p=3": "bili-BV1234567890-p3", "https://m.bilibili.com/video/av88/": "bili-av88-p1", "https://youtu.be/01234567890?list=foo": "yt-01234567890", "https://www.youtube.com/watch?v=01234567890&v=01234567890": "", "https://evil@youtu.be/01234567890": "", "https://bilibili.com/video/av88?p=0": "", "https://youtu.be.evil/01234567890": "",
	} {
		id, _ := canonical(raw)
		if id != want {
			t.Errorf("%s: got %q", raw, id)
		}
	}
}
func TestOldSchemaRollback(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := sql.Open("sqlite", "database.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE podcast(name TEXT PRIMARY KEY); CREATE TABLE episode(id INTEGER PRIMARY KEY, file_name TEXT); INSERT INTO episode VALUES(1,'original')`); err != nil {
		t.Fatal(err)
	}
	if err = upgrade(db); err == nil {
		t.Fatal("incompatible schema accepted")
	}
	var count int
	if err = db.QueryRow(`select count(*) from pragma_table_info('episode')`).Scan(&count); err != nil || count != 2 {
		t.Fatal("partial migration", err, count)
	}
}
func testServer(t *testing.T) *app {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("ANYCAST_ADMIN_USERNAME", "admin")
	t.Setenv("ANYCAST_ADMIN_PASSWORD", "test-password")
	if err := os.WriteFile("config.yaml", []byte("podcasts: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := openDB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return newApp(t.Context(), db)
}
func request(t *testing.T, a *app, method, path, body string, code int) string {
	t.Helper()
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.SetBasicAuth("admin", "test-password")
	r.Header.Set("Origin", "http://localhost")
	r.Header.Set("X-Anycast-Admin", "inbox-tokens")
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	if w.Code != code {
		t.Fatalf("%s %s: got %d: %s", method, path, w.Code, w.Body.String())
	}
	return w.Body.String()
}
func TestAdminAndRetries(t *testing.T) {
	a := testServer(t)
	const route = "/api/admin/podcasts"
	p := `{"name":"demo","url":"https://youtu.be/01234567890","update_period_cron":"0 * * * *"}`
	request(t, a, "POST", route, p, 201)
	request(t, a, "POST", route, p, 409)
	request(t, a, "PUT", route+"/demo", p, 200)
	request(t, a, "GET", "/rss/demo", "", 200)
	request(t, a, "DELETE", route+"/demo", "", 200)
	request(t, a, "GET", "/rss/demo", "", 404)
	request(t, a, "GET", "/media/%2e%2e/config.yaml", "", 404)
	request(t, a, "POST", "/api/admin/inbox?url=https://youtu.be/01234567890", "", 202)
	if _, err := a.db.Exec(`update inbox_item set status='failed',attempt=2`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ n, status string }{{"1", "failed"}, {"2", "queued"}} {
		if !strings.Contains(request(t, a, "POST", "/api/admin/inbox/yt-01234567890/retry?attempt="+tc.n, "", 202), tc.status) {
			t.Fatal(tc)
		}
	}
	data := request(t, a, "POST", "/api/admin/inbox/tokens", "", 201)
	var token struct{ ID, Token string }
	if err := json.Unmarshal([]byte(data), &token); err != nil || !a.validToken(token.Token) {
		t.Fatal("invalid token", err)
	}
	request(t, a, "DELETE", "/api/admin/inbox/tokens/"+token.ID, "", 204)
	if a.validToken(token.Token) {
		t.Fatal("revoked token accepted")
	}
}
func TestBiliSeriesFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/space/fav/season/list":
			w.Write([]byte(`{"code":-404}`))
		case "/x/series/series":
			w.Write([]byte(`{"data":{"meta":{"mid":42,"total":1,"name":"series"}}}`))
		case "/x/series/archives":
			w.Write([]byte(`{"data":{"archives":[{"bvid":"BV1234567890","title":"episode","pubdate":1700000000}]}}`))
		case "/x/web-interface/view":
			w.Write([]byte(`{"data":{"desc":"body"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	meta, eps, err := biliList(context.Background(), srv.URL, "https://space.bilibili.com/42/lists/123?type=series")
	if err != nil || meta.Title != "series" || len(eps) != 1 || eps[0].ID != "BV1234567890" || eps[0].Description != "body" {
		t.Fatal(meta, eps, err)
	}
}
