package server

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Fatpandac/AnyCast/internal/config"
	"github.com/Fatpandac/AnyCast/internal/database"
	"github.com/Fatpandac/AnyCast/internal/downloader"
	"github.com/Fatpandac/AnyCast/scripts"
)

var ytID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
var biliID = regexp.MustCompile(`^/video/(BV[0-9A-Za-z]{10}|av[1-9][0-9]{0,17})$`)
var partID = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)

func canonical(raw string) (string, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || len(raw) > 2048 || u.Scheme != "https" && u.Scheme != "http" || strings.Count(u.RawQuery, "&") >= 64 {
		return "", ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", ""
	}
	host := strings.ToLower(u.Host)
	path := strings.TrimRight(u.EscapedPath(), "/")
	if downloader.IsYouTube(host) {
		id := ""
		if host == "youtu.be" {
			id = strings.TrimPrefix(path, "/")
		} else if path == "/watch" && len(q["v"]) == 1 {
			id = q.Get("v")
		} else {
			for _, prefix := range []string{"/live/", "/shorts/", "/embed/"} {
				if strings.HasPrefix(path, prefix) {
					id = strings.TrimPrefix(path, prefix)
				}
			}
		}
		if ytID.MatchString(id) {
			return "yt-" + id, "https://www.youtube.com/watch?v=" + id
		}
	}
	if host == "www.bilibili.com" || host == "bilibili.com" || host == "m.bilibili.com" {
		p := "1"
		if q.Has("p") {
			p = q.Get("p")
		}
		if m := biliID.FindStringSubmatch(path); m != nil && len(q["p"]) <= 1 && partID.MatchString(p) {
			return "bili-" + m[1] + "-p" + p, "https://www.bilibili.com/video/" + m[1] + "/?p=" + p
		}
	}
	return "", ""
}

var tokenPattern = regexp.MustCompile(`^ac1_([0-9a-f]{24})_[A-Za-z0-9_-]{43}$`)

func legacyToken() string {
	s := os.Getenv("ANYCAST_INBOX_TOKEN")
	if len([]rune(s)) < 32 {
		return ""
	}
	return s
}
func (a *app) validToken(raw string) bool {
	if token := legacyToken(); token != "" && equal(raw, token) {
		return true
	}
	m := tokenPattern.FindStringSubmatch(raw)
	if m == nil {
		return false
	}
	var hash string
	return a.db.QueryRow(`SELECT digest FROM inbox_token WHERE id=?`, m[1]).Scan(&hash) == nil && equal(hash, digest(raw))
}

const summary = "id,source_url,status,title,created_at,attempt,failure_code"

func (a *app) inbox(w http.ResponseWriter, r *http.Request, c config.Config) error {
	if strings.Contains(r.Pattern, "/inbox/tokens") {
		if r.Method == "GET" || r.Method == "HEAD" {
			items, e := database.Rows(a.db, `SELECT id,created_at FROM inbox_token ORDER BY created_at DESC,rowid DESC`)
			if e != nil {
				return e
			}
			return send(w, 200, object{"items": items, "legacy_env_enabled": legacyToken() != ""})
		}
		origin := browserOrigin(c.Admin, r)
		if r.Header.Get("Origin") != origin || r.Header.Get("X-AnyCast-Admin") != "inbox-tokens" || r.Method == "POST" && publicOrigin(c.Admin) != "" && publicOrigin(c.Admin) != origin {
			return fail(403, "请在已登录的绑定域名下管理令牌")
		}
		if r.Method == "DELETE" {
			if _, err := a.db.Exec("DELETE FROM inbox_token WHERE id=?", r.PathValue("key")); err != nil {
				return err
			}
			return send(w, 204, nil)
		}
		key := hex.EncodeToString(random(12))
		token := "ac1_" + key + "_" + b64.EncodeToString(random(32))
		var created string
		if err := a.db.QueryRow(`INSERT INTO inbox_token(id,digest) VALUES(?,?) RETURNING created_at`, key, digest(token)).Scan(&created); err != nil {
			return err
		}
		return send(w, 201, object{"id": key, "created_at": created, "token": token})
	}
	if r.Pattern == "GET /api/admin/inbox" {
		items, e := database.Rows(a.db, `SELECT `+summary+` FROM inbox_item ORDER BY rowid DESC LIMIT 100`)
		if e != nil {
			return e
		}
		return send(w, 200, object{"items": items})
	}
	if r.Pattern == "POST /api/inbox/add" {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !a.validToken(token) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			return fail(401, "请使用收件箱专用令牌")
		}
	}
	key := r.PathValue("key")
	if key != "" {
		attempt, e := strconv.ParseInt(r.URL.Query().Get("attempt"), 10, 64)
		if e != nil || attempt < 0 {
			return fail(422, "重试次数无效")
		}
		if _, e = a.db.Exec(`UPDATE inbox_item SET status='queued',failure_code='' WHERE id=? AND status='failed' AND attempt=?`, key, attempt); e != nil {
			return e
		}
	} else {
		var source string
		key, source = canonical(r.URL.Query().Get("url"))
		if key == "" {
			return fail(422, "请输入 YouTube 或哔哩哔哩单个视频地址")
		}
		if _, e := a.db.Exec(`INSERT INTO inbox_item(id,source_url) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET status='queued',failure_code='' WHERE status='failed'`, key, source); e != nil {
			return e
		}
	}
	list, e := database.Rows(a.db, `SELECT `+summary+` FROM inbox_item WHERE id=?`, key)
	if e != nil {
		return e
	}
	if len(list) == 0 {
		return fail(404, "任务不存在")
	}
	return send(w, 202, list[0])
}

var scriptHost = regexp.MustCompile(`^(?:[A-Za-z0-9][A-Za-z0-9.-]*|\[[a-fA-F0-9:]+\])(?::[0-9]{1,5})?$`)

func script(w http.ResponseWriter, r *http.Request, c config.Config) error {
	body := scripts.Userscript
	if r.URL.Path == "/inbox/install.user.js" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		origin := browserOrigin(c.Admin, r)
		if bound := publicOrigin(c.Admin); bound != "" && bound != origin {
			http.Redirect(w, r, bound+"/inbox", 303)
			return nil
		}
		u, e := url.Parse(origin)
		if e != nil || !scriptHost.MatchString(r.Host) {
			return fail(400, "域名无效")
		}
		host := strings.ToLower(u.Hostname())
		if forbiddenHost(strings.TrimRight(host, ".")) || u.Scheme != "https" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return fail(400, "请从 HTTPS 或本机访问")
		}
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		meta := fmt.Sprintf("// @match        %s://%s/inbox*\n// @connect      %s\n// @downloadURL  none\n", u.Scheme, host, host)
		profile, _ := json.Marshal(object{"origin": origin, "prefix": ""})
		body = strings.Replace(body, "// @connect      *\n", meta, 1)
		body = strings.Replace(body, "null /* install-profile */", string(profile), 1)
	}
	w.Header().Set("Content-Type", "text/javascript")
	_, err := w.Write([]byte(body))
	return err
}
func (a *app) inboxLoop() {
	for a.ctx.Err() == nil {
		err := a.processNext()
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			log.Println("收件箱:", err)
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
func (a *app) processNext() error {
	c, err := config.Load()
	if err != nil {
		return err
	}
	var key, source string
	var attempt int64
	err = a.db.QueryRow(`UPDATE inbox_item SET status='downloading',attempt=attempt+1,failure_code='' WHERE id=(SELECT id FROM inbox_item WHERE status='queued' ORDER BY rowid LIMIT 1) AND status='queued' RETURNING id,source_url,attempt`).Scan(&key, &source, &attempt)
	if err != nil {
		return err
	}
	var info downloader.Video
	if id, canonicalURL := canonical(source); id == "" || id != key {
		err = errors.New("无效收件箱地址")
	} else {
		info, err = a.tools.Download(a.ctx, c.YouTube, nil, canonicalURL, "inbox-media", key, true)
	}
	if a.ctx.Err() != nil {
		return a.ctx.Err()
	}
	if err != nil {
		log.Printf("收件箱 %s 第 %d 次失败: %v", key, attempt, err)
		code := "download_failed"
		if strings.HasPrefix(key, "yt-") && strings.Contains(err.Error(), "403") {
			code = "youtube_forbidden"
			if strings.Contains(strings.ToLower(err.Error()), "cookies are no longer valid") {
				code = "youtube_cookie_expired"
			}
		}
		_, err = a.db.Exec(`UPDATE inbox_item SET status='failed',failure_code=? WHERE id=? AND status='downloading' AND attempt=?`, code, key, attempt)
	} else {
		_, err = a.db.Exec(`UPDATE inbox_item SET status='ready',title=?,description=?,published_at=CURRENT_TIMESTAMP,failure_code='' WHERE id=? AND status='downloading' AND attempt=?`, info.Title, info.Description, key, attempt)
	}
	return err
}
