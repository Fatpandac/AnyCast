package server

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Fatpandac/AnyCast/internal/config"
	"github.com/Fatpandac/AnyCast/internal/database"
)

const branding = "由 AnyCast 生成 · https://github.com/Fatpandac/AnyCast"

type picture struct {
	URL string `xml:"href,attr"`
}
type enclosure struct {
	URL    string `xml:"url,attr"`
	Length int64  `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}
type guid struct {
	ID    string `xml:",chardata"`
	Perma bool   `xml:"isPermaLink,attr"`
}
type item struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	GUID        guid      `xml:"guid"`
	Audio       enclosure `xml:"enclosure"`
	Date        string    `xml:"pubDate,omitempty"`
	Image       *picture  `xml:"itunes:image,omitempty"`
}
type image struct {
	URL   string `xml:"url"`
	Title string `xml:"title"`
	Link  string `xml:"link"`
}
type channel struct {
	XMLName     xml.Name `xml:"channel"`
	Title       string   `xml:"title"`
	Link        string   `xml:"link"`
	Description string   `xml:"description"`
	Cover       *picture `xml:"itunes:image,omitempty"`
	Image       *image   `xml:"image,omitempty"`
	Items       []item   `xml:"item"`
}

var webp = regexp.MustCompile(`^https://i\.ytimg\.com/vi_webp/[A-Za-z0-9_-]{11}/[A-Za-z0-9_-]{1,40}\.webp$`)

func cover(base, id, source string) *picture {
	if strings.HasSuffix(source, ".jpg") || strings.HasSuffix(source, ".png") {
		return &picture{source}
	}
	if webp.MatchString(source) {
		return &picture{base + url.PathEscape(id) + "/" + digest(source) + ".jpg"}
	}
	return nil
}
func text(row object, k string) string { v, _ := row[k].(string); return v }
func first(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
func rssTime(s string) string {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, e := time.Parse(layout, s); e == nil {
			return t.Format(time.RFC1123Z)
		}
	}
	return ""
}
func audioType(file string) string {
	if strings.EqualFold(filepath.Ext(file), ".m4a") {
		return "audio/mp4"
	}
	return first(mime.TypeByExtension(filepath.Ext(file)), "audio/mpeg")
}
func (a *app) feed(w http.ResponseWriter, r *http.Request, c config.Config) error {
	base := browserOrigin(c.Admin, r)
	name := r.PathValue("name")
	inbox := name == ""
	var list []object
	var err error
	var ch channel
	art := base + "/artwork/" + url.PathEscape(name) + "/"
	dir := "inbox-media"
	prefix := "/inbox/media/"
	if inbox {
		base = first(publicOrigin(c.Admin), base)
		ch = channel{Title: "AnyCast 视频收件箱", Link: base + "/", Description: "从 YouTube 和哔哩哔哩收藏的音频"}
		list, err = database.Rows(a.db, `SELECT * FROM inbox_item WHERE status='ready' ORDER BY published_at DESC,rowid DESC`)
	} else {
		i := c.Find(name)
		if i < 0 {
			return fail(404, "播客不存在")
		}
		dir = filepath.Join("downloads", name)
		prefix = "/media/" + url.PathEscape(name) + "/"
		meta, e := database.Rows(a.db, `SELECT channel_title,channel_description,channel_image FROM podcast WHERE name=?`, name)
		if e != nil {
			return e
		}
		var m object
		if len(meta) > 0 {
			m = meta[0]
		}
		ch = channel{Title: first(text(m, "channel_title"), name), Description: first(text(m, "channel_description"), branding), Link: base + "/podcasts/" + url.PathEscape(name), Cover: cover(art, "~", text(m, "channel_image"))}
		limit := -1
		if n := c.Podcasts[i].Keep; n != nil {
			limit = *n
		}
		list, err = database.Rows(a.db, `SELECT * FROM episode WHERE podcast_name=? ORDER BY COALESCE(published_at,created_at) DESC LIMIT ?`, name, limit)
		if len(list) > 0 && ch.Cover == nil {
			ch.Cover = cover(art, text(list[0], "episode_id"), text(list[0], "cover_image_url"))
		}
		if ch.Cover != nil {
			ch.Image = &image{ch.Cover.URL, ch.Title, ch.Link}
		}
	}
	if err != nil {
		return err
	}
	for _, row := range list {
		id, file := text(row, "episode_id"), text(row, "file_name")
		if inbox {
			id = text(row, "id")
			file = id + ".m4a"
		}
		if !config.SafeName(file) {
			continue
		}
		var size int64
		if stat, e := os.Stat(filepath.Join(dir, file)); e == nil && stat.Mode().IsRegular() {
			size = stat.Size()
		} else if inbox {
			continue
		}
		media := base + prefix + url.PathEscape(file)
		entry := item{Title: first(text(row, "title"), file), Link: media, GUID: guid{ID: id}, Audio: enclosure{media, size, audioType(file)}, Date: rssTime(first(text(row, "published_at"), text(row, "created_at"))), Description: text(row, "description"), Image: cover(art, id, text(row, "cover_image_url"))}
		if inbox {
			entry.Link = text(row, "source_url")
			entry.Description = first(entry.Description, entry.Link)
			entry.Title = first(text(row, "title"), id)
		} else {
			if entry.Description != "" {
				entry.Description += "\n\n"
			}
			entry.Description += branding
		}
		ch.Items = append(ch.Items, entry)
	}
	data, err := xml.Marshal(ch)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	_, err = fmt.Fprintf(w, `%s<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd">%s</rss>`, xml.Header, data)
	return err
}
func (a *app) media(w http.ResponseWriter, r *http.Request, c config.Config) error {
	name, file := r.PathValue("name"), r.PathValue("file")
	missing := fail(404, "音频不存在")
	if !config.SafeName(file) {
		return missing
	}
	dir := "inbox-media"
	var ok bool
	var err error
	if name == "" {
		key, valid := strings.CutSuffix(file, ".m4a")
		if !valid {
			return missing
		}
		err = a.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM inbox_item WHERE id=? AND status='ready')`, key).Scan(&ok)
	} else {
		if !config.SafeName(name) {
			return missing
		}
		dir = filepath.Join("downloads", name)
		err = a.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM episode WHERE podcast_name=? AND file_name=?)`, name, file).Scan(&ok)
	}
	if err != nil {
		return err
	}
	if !ok {
		return missing
	}
	f, err := os.OpenInRoot(dir, file)
	if err != nil {
		return missing
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil || !s.Mode().IsRegular() {
		return missing
	}
	w.Header().Set("Content-Type", audioType(file))
	http.ServeContent(w, r, file, s.ModTime(), f)
	return nil
}
func (a *app) artwork(w http.ResponseWriter, r *http.Request, c config.Config) error {
	name, id, file := r.PathValue("name"), r.PathValue("id"), r.PathValue("file")
	if c.Find(name) < 0 {
		return fail(404, "播客不存在")
	}
	var source string
	var err error
	if id == "~" {
		err = a.db.QueryRow(`SELECT channel_image FROM podcast WHERE name=?`, name).Scan(&source)
	} else {
		err = a.db.QueryRow(`SELECT cover_image_url FROM episode WHERE podcast_name=? AND episode_id=?`, name, id).Scan(&source)
	}
	if err != nil || !webp.MatchString(source) || digest(source)+".jpg" != file {
		return fail(404, "封面不存在")
	}
	path := filepath.Join("downloads/.artwork", file)
	if _, err = os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err = convertCover(r.Context(), source, path); err != nil {
			return fail(502, "封面不可用")
		}
	}
	http.ServeFile(w, r, path)
	return nil
}
func convertCover(ctx context.Context, source, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", source, nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 2<<20+1))
	if err != nil || res.StatusCode != 200 || len(b) > 2<<20 || len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return errors.New("无效 WebP")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-f", "webp_pipe", "-max_pixels", "4000000", "-threads", "1", "-i", "pipe:0", "-frames:v", "1", "-threads", "1", "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1")
	cmd.Stdin = bytes.NewReader(b)
	jpg, e := cmd.Output()
	if e != nil || !bytes.HasPrefix(jpg, []byte{0xff, 0xd8}) {
		return errors.New("无法转换封面")
	}
	if e = os.MkdirAll(filepath.Dir(path), 0755); e != nil {
		return e
	}
	return config.AtomicWrite(path, jpg)
}
