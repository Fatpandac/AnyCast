package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Fatpandac/AnyCast/internal/config"
	"github.com/Fatpandac/AnyCast/internal/database"
	"github.com/Fatpandac/AnyCast/internal/web"
)

type object = map[string]any

var adminName = regexp.MustCompile(`^[\pL\pN_-]{1,64}$`)

type problem struct {
	status  int
	message string
}

func (p problem) Error() string           { return p.message }
func fail(code int, message string) error { return problem{code, message} }
func send(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status == 204 {
		return nil
	}
	return json.NewEncoder(w).Encode(v)
}
func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return fail(422, "请求格式无效")
	}
	return nil
}

type endpoint func(http.ResponseWriter, *http.Request, config.Config) error

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	assets, _ := fs.Sub(web.Assets, "dist")
	mux.Handle("GET /assets/", http.FileServerFS(assets))
	route := func(pattern string, fn endpoint) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := a.handle(w, r, fn); err != nil {
				var p problem
				if !errors.As(err, &p) {
					log.Printf("%s: %v", r.Pattern, err)
					p = problem{500, "操作失败，请查看运行日志"}
				}
				send(w, p.status, object{"detail": p.message})
			}
		})
	}
	for _, path := range []string{"/{$}", "/login", "/basic", "/settings", "/inbox", "/podcast/{name}"} {
		route("GET "+path, spa)
	}
	route("GET /health", func(w http.ResponseWriter, r *http.Request, c config.Config) error {
		return send(w, 200, object{"status": "ok", "podcast_count": len(c.Podcasts)})
	})
	route("GET /api/public-origin", func(w http.ResponseWriter, r *http.Request, c config.Config) error {
		return send(w, 200, object{"public_origin": publicOrigin(c.Admin)})
	})
	for _, p := range []string{"GET /podcasts", "GET /podcasts/{name}", "GET /api/admin/podcasts", "GET /api/admin/podcasts/{name}", "POST /api/admin/podcasts", "PUT /api/admin/podcasts/{name}", "DELETE /api/admin/podcasts/{name}", "POST /api/admin/podcasts/{name}/update"} {
		route(p, a.podcasts)
	}
	for _, p := range []string{"GET /api/admin/settings", "PUT /api/admin/settings", "PUT /api/admin/settings/password", "PUT /api/admin/settings/public-origin", "PUT /api/admin/settings/passkey-origin", "GET /api/admin/settings/cookies", "PUT /api/admin/settings/cookies"} {
		route(p, settings)
	}
	route("POST /api/admin/passkeys/{kind}/{step}", a.passkey)
	for _, p := range []string{"GET /api/admin/inbox", "POST /api/admin/inbox", "POST /api/admin/inbox/{key}/retry", "POST /api/inbox/add", "GET /api/admin/inbox/tokens", "POST /api/admin/inbox/tokens", "DELETE /api/admin/inbox/tokens/{key}"} {
		route(p, a.inbox)
	}
	route("GET /inbox/anycast.user.js", script)
	route("GET /inbox/install.user.js", script)
	route("GET /rss/{name}", a.feed)
	route("GET /inbox/feed.xml", a.feed)
	route("GET /media/{name}/{file}", a.media)
	route("GET /inbox/media/{file}", a.media)
	route("GET /artwork/{name}/{id}/{file}", a.artwork)
	route("GET /api/admin/logs", logs)
	for _, p := range []string{"GET /api/admin/updates", "POST /api/admin/updates/check", "POST /api/admin/updates/install"} {
		route(p, a.updateAPI)
	}
	route("GET /api/admin/ytdlp", func(w http.ResponseWriter, r *http.Request, c config.Config) error {
		var warning any
		if msg := a.tools.Warning(); msg != "" {
			warning = msg
		}
		return send(w, 200, object{"update_error": warning})
	})
	return mux
}
func (a *app) handle(w http.ResponseWriter, r *http.Request, fn endpoint) error {
	path := r.URL.Path
	write := r.Method != "GET" && r.Method != "HEAD"
	if write {
		a.writes.Lock()
		defer a.writes.Unlock()
		r.Body = http.MaxBytesReader(w, r.Body, 7<<20)
	}
	c, err := config.Load()
	if err != nil {
		return err
	}
	// Use the matched pattern, not an escaped URL, for all authorization decisions.
	adminAPI := strings.Contains(r.Pattern, " /api/admin/")
	privatePage := r.Pattern == "GET /{$}" || r.Pattern == "GET /inbox" || r.Pattern == "GET /settings" || r.Pattern == "GET /podcast/{name}" || r.Pattern == "GET /basic"
	if adminAPI || privatePage || strings.HasPrefix(path, "/api/") {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
	}
	login := r.Pattern == "POST /api/admin/passkeys/{kind}/{step}" && r.PathValue("kind") == "login"
	if privatePage || adminAPI && !login {
		if err = authorize(c.Admin, w, r, privatePage); err != nil {
			return err
		}
	}
	if adminAPI && (write || path == "/api/admin/settings/cookies") {
		if origin := r.Header.Get("Origin"); origin != "" {
			u, e := url.Parse(origin)
			if e != nil || u.Host != r.Host || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
				return fail(403, "拒绝跨站管理请求")
			}
		}
	}
	return fn(w, r, c)
}
func spa(w http.ResponseWriter, r *http.Request, c config.Config) error {
	if r.URL.Path == "/basic" {
		dest := "/"
		if r.URL.Query().Get("next") == "inbox" {
			dest = "/inbox"
		}
		http.Redirect(w, r, dest, 303)
		return nil
	}
	b, err := web.Assets.ReadFile("dist/index.html")
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err = w.Write(b)
	return err
}
func (a *app) podcasts(w http.ResponseWriter, r *http.Request, c config.Config) error {
	name := r.PathValue("name")
	i := c.Find(name)
	if name != "" && i < 0 {
		return fail(404, "播客不存在")
	}
	switch r.Pattern {
	case "GET /podcasts":
		// Per-subscription headers, proxy URLs and cookie paths are private.
		for j := range c.Podcasts {
			c.Podcasts[j].Options = object{}
		}
		return send(w, 200, object{"podcasts": c.Podcasts})
	case "GET /podcasts/{name}":
		c.Podcasts[i].Options = object{}
		return send(w, 200, object{"name": name, "rss": browserOrigin(c.Admin, r) + "/rss/" + url.PathEscape(name), "config": c.Podcasts[i]})
	case "GET /api/admin/podcasts":
		for j, p := range c.Podcasts {
			var count int
			if err := a.db.QueryRow("SELECT count(*) FROM episode WHERE podcast_name=?", p.Name).Scan(&count); err != nil {
				return err
			}
			c.Podcasts[j].Count = &count
		}
		return send(w, 200, object{"podcasts": c.Podcasts, "uses_default_password": defaultPassword(c.Admin)})
	case "GET /api/admin/podcasts/{name}":
		eps, e := database.Rows(a.db, "SELECT * FROM episode WHERE podcast_name=? ORDER BY COALESCE(published_at,created_at) DESC", name)
		if e != nil {
			return e
		}
		return send(w, 200, object{"podcast": c.Podcasts[i], "episodes": eps})
	case "DELETE /api/admin/podcasts/{name}":
		c.Podcasts = append(c.Podcasts[:i], c.Podcasts[i+1:]...)
		if e := c.Save(); e != nil {
			return e
		}
		return send(w, 200, object{"status": "removed"})
	case "POST /api/admin/podcasts/{name}/update":
		if !a.startPodcast(c.Podcasts[i], c.YouTube) {
			return fail(409, "更新任务已提交")
		}
		return send(w, 202, object{"status": "queued"})
	}
	p := config.Podcast{Page: 20}
	if e := decode(r, &p); e != nil {
		return e
	}
	if !adminName.MatchString(p.Name) || p.Page < 1 {
		return fail(422, "名称或分页无效")
	}
	p.Options = object{}
	p.Defaults()
	if e := p.Validate(); e != nil {
		return fail(422, e.Error())
	}
	code := 201
	if i < 0 {
		if c.Find(p.Name) >= 0 {
			return fail(409, "播客已存在")
		}
		c.Podcasts = append(c.Podcasts, p)
	} else {
		if name != p.Name {
			return fail(400, "不能修改播客名称")
		}
		p.Options = c.Podcasts[i].Options
		p.Extra = c.Podcasts[i].Extra
		c.Podcasts[i] = p
		code = 200
	}
	if err := database.SyncPodcast(a.db, p); err != nil {
		return err
	}
	if err := c.Save(); err != nil {
		return err
	}
	return send(w, code, object{"podcast": p})
}

var validHost = regexp.MustCompile(`^[A-Za-z0-9.:-]{1,255}$`)

func settings(w http.ResponseWriter, r *http.Request, c config.Config) error {
	switch r.URL.Path {
	case "/api/admin/settings/password":
		var in struct {
			Current string `json:"current_password"`
			New     string `json:"new_password"`
		}
		if e := decode(r, &in); e != nil {
			return e
		}
		if !verifyPassword(c.Admin, in.Current) {
			return fail(403, "当前密码错误")
		}
		n := utf8.RuneCountInString(in.New)
		if n < 12 || n > 128 || in.New == in.Current || in.New == "adminadmin" {
			return fail(422, "新密码应为 12–128 字符且不能与旧密码相同")
		}
		c.Admin.Hash = passwordHash(in.New, random(16))
		if c.Admin.Hash == "" {
			return fail(500, "无法保存密码")
		}
		if e := c.Save(); e != nil {
			return e
		}
		return send(w, 200, object{"status": "updated"})
	case "/api/admin/settings/public-origin", "/api/admin/settings/passkey-origin":
		legacy := strings.HasSuffix(r.URL.Path, "/passkey-origin")
		if !legacy && (r.Header.Get("Origin") != browserOrigin(c.Admin, r) || r.Header.Get("X-AnyCast-Admin") != "public-origin") {
			return fail(403, "请在后台绑定域名")
		}
		var in struct {
			Origin  *string
			Confirm bool `json:"confirm_change"`
		}
		if decode(r, &in) != nil || in.Origin == nil {
			return fail(422, "缺少域名")
		}
		origin, e := normalize(*in.Origin)
		if e != nil {
			return e
		}
		if e = bindOrigin(&c.Admin, origin, legacy || in.Confirm); e != nil {
			return e
		}
		if e = c.Save(); e != nil {
			return e
		}
		return send(w, 200, adminSummary(c.Admin))
	case "/api/admin/settings/cookies":
		return cookies(w, r, c.YouTube.Cookies)
	}
	if r.Method == "PUT" {
		var in struct {
			Server  config.Server
			Youtube *config.YouTube
		}
		if decode(r, &in) != nil || !validHost.MatchString(in.Server.Host) || in.Server.Port < 1 || in.Server.Port > 65535 || in.Youtube == nil || in.Youtube.Cookies != "" && in.Youtube.Browser != "" {
			return fail(422, "服务地址或 Cookie 配置无效")
		}
		c.Server.Host = in.Server.Host
		c.Server.Port = in.Server.Port
		c.YouTube.Browser = in.Youtube.Browser
		c.YouTube.Cookies = in.Youtube.Cookies
		if err := c.Save(); err != nil {
			return err
		}
	}
	return send(w, 200, object{"admin": adminSummary(c.Admin), "server": c.Server, "youtube": c.YouTube})
}
func cookies(w http.ResponseWriter, r *http.Request, path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fail(404, "Cookie 文件不存在或不是普通文件")
	}
	if info.Size() > 1<<20 {
		return fail(422, "Cookie 文件超过 1 MiB")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !utf8.Valid(b) || !strings.HasPrefix(string(b), "# Netscape HTTP Cookie File") && !strings.HasPrefix(string(b), "# HTTP Cookie File") {
		return fail(422, "需要 Netscape 格式 Cookie")
	}
	rev := digest(string(b))
	if r.Method == "GET" {
		return send(w, 200, object{"path": path, "content": string(b), "revision": rev})
	}
	var in struct{ Path, Content, Revision string }
	if decode(r, &in) != nil || len(in.Content) > 1<<20 || !strings.HasPrefix(in.Content, "# Netscape HTTP Cookie File") && !strings.HasPrefix(in.Content, "# HTTP Cookie File") {
		return fail(422, "Cookie 内容无效")
	}
	if path != in.Path || in.Revision != rev {
		return fail(409, "文件已改变，请刷新")
	}
	if err = config.AtomicWrite(path, []byte(in.Content)); err != nil {
		return err
	}
	return send(w, 200, object{"revision": digest(in.Content)})
}
