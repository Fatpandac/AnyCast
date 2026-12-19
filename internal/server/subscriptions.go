package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Fatpandac/AnyCast/internal/config"
	"github.com/Fatpandac/AnyCast/internal/database"
	"github.com/Fatpandac/AnyCast/internal/downloader"
)

type episode struct{ ID, Title, Description, Source, Cover, Published string }

func (a *app) scheduler() {
	initial := true
	for a.ctx.Err() == nil {
		now := time.Now()
		c, err := config.Load()
		if err != nil {
			log.Println(err)
		} else {
			for _, p := range c.Podcasts {
				s, e := config.Schedule(p.Cron)
				if e == nil && (initial || s.Next(now.Truncate(time.Minute).Add(-time.Second)).Equal(now.Truncate(time.Minute))) {
					a.startPodcast(p, c.YouTube)
				}
			}
		}
		initial = false
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(time.Until(time.Now().Truncate(time.Minute).Add(time.Minute))):
		}
	}
}
func (a *app) startPodcast(p config.Podcast, y config.YouTube) bool {
	if _, busy := a.active.LoadOrStore(p.Name, true); busy {
		return false
	}
	a.workers.Go(func() {
		defer a.active.Delete(p.Name)
		if e := a.scan(p, y); e != nil {
			log.Printf("%s 更新失败: %v", p.Name, e)
		}
	})
	return true
}
func (a *app) scan(p config.Podcast, y config.YouTube) error {
	u, _ := url.Parse(p.URL)
	var meta episode
	var eps []episode
	var err error
	if downloader.IsYouTube(strings.ToLower(u.Hostname())) {
		meta, eps, err = a.youtubeList(p, y)
	} else {
		meta, eps, err = biliList(a.ctx, "https://api.bilibili.com", p.URL)
	}
	if err != nil {
		return err
	}
	if meta.Title != "" || meta.Description != "" || meta.Cover != "" {
		if _, err = a.db.Exec(`UPDATE podcast SET channel_title=?,channel_description=?,channel_image=? WHERE name=?`, meta.Title, meta.Description, meta.Cover, p.Name); err != nil {
			return err
		}
	}
	var latest string
	if err = a.db.QueryRow(`SELECT coalesce(max(published_at),'') FROM episode WHERE podcast_name=?`, p.Name).Scan(&latest); err != nil {
		return err
	}
	sort.SliceStable(eps, func(i, j int) bool {
		l, r := eps[i].Published, eps[j].Published
		if p.Keep != nil && p.Sort == "title" {
			l, r = eps[i].Title, eps[j].Title
		}
		if p.Keep != nil && p.Order == "asc" {
			return l < r
		}
		return l > r
	})
	dir := filepath.Join("downloads", p.Name)
	downloaded := 0
	for i, ep := range eps {
		if a.ctx.Err() != nil {
			return a.ctx.Err()
		}
		if p.Keep != nil && i >= *p.Keep || p.Keep == nil && i >= 10 && (latest == "" || ep.Published <= latest) {
			break
		}
		var exists bool
		if err = a.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM episode WHERE podcast_name=? AND episode_id=?)`, p.Name, ep.ID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err = a.tools.Download(a.ctx, y, p.Options, ep.Source, dir, ep.ID, false); err != nil {
			log.Printf("%s/%s 下载失败: %v", p.Name, ep.ID, err)
			continue
		}
		_, err = a.db.Exec(`INSERT INTO episode(podcast_name,episode_id,title,description,source_url,file_name,published_at,cover_image_url) VALUES(?,?,?,?,?,?,NULLIF(?,''),?)`, p.Name, ep.ID, ep.Title, ep.Description, ep.Source, ep.ID+".m4a", ep.Published, ep.Cover)
		if err != nil {
			return err
		}
		downloaded++
	}
	log.Printf("%s 本轮新增 %d 集", p.Name, downloaded)
	if p.Keep == nil || downloaded == 0 {
		return nil
	}
	// Do not apply an obsolete retention policy after the administrator edited the subscription.
	a.writes.Lock()
	defer a.writes.Unlock()
	current, err := config.Load()
	if err != nil {
		return err
	}
	i := current.Find(p.Name)
	if i < 0 {
		return nil
	}
	now := current.Podcasts[i]
	if now.Keep == nil || *now.Keep != *p.Keep || now.URL != p.URL {
		return nil
	}
	old, err := database.Rows(a.db, `DELETE FROM episode WHERE id IN (SELECT id FROM episode WHERE podcast_name=? ORDER BY COALESCE(published_at,created_at) DESC,id DESC LIMIT -1 OFFSET ?) RETURNING file_name`, p.Name, *p.Keep)
	if err != nil {
		return err
	}
	for _, row := range old {
		file := text(row, "file_name")
		if !config.SafeName(file) {
			continue
		}
		var used bool
		if err = a.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM episode WHERE podcast_name=? AND file_name=?)`, p.Name, file).Scan(&used); err != nil {
			return err
		}
		if !used {
			if err = os.Remove(filepath.Join(dir, file)); err != nil && !os.IsNotExist(err) {
				log.Printf("清理音频失败: %v", err)
			}
		}
	}
	return nil
}
func (a *app) youtubeList(p config.Podcast, y config.YouTube) (episode, []episode, error) {
	info, err := a.tools.Extract(a.ctx, y, p.Options, p.URL, "", true, false)
	if err != nil {
		return episode{}, nil, err
	}
	meta := episode{Title: info.Title, Description: info.Description, Cover: info.Cover()}
	entries := info.Entries
	if entries == nil {
		entries = []*downloader.Video{&info}
	}
	size := max(p.Page, 10)
	if p.Keep != nil {
		size = max(p.Page, *p.Keep)
	}
	if len(entries) > size {
		if p.Order == "asc" {
			entries = entries[len(entries)-size:]
		} else {
			entries = entries[:size]
		}
	}
	var eps []episode
	for _, entry := range entries {
		if entry == nil || !ytID.MatchString(entry.ID) {
			continue
		}
		if a.ctx.Err() != nil {
			return meta, nil, a.ctx.Err()
		}
		id := entry.ID
		ep := episode{ID: id, Source: "https://www.youtube.com/watch?v=" + id}
		err = a.db.QueryRow(`SELECT coalesce(title,''),coalesce(description,''),coalesce(cover_image_url,''),coalesce(published_at,'') FROM episode_meta WHERE episode_id=? UNION ALL SELECT coalesce(title,''),coalesce(description,''),coalesce(cover_image_url,''),coalesce(published_at,'') FROM episode WHERE episode_id=? LIMIT 1`, id, id).Scan(&ep.Title, &ep.Description, &ep.Cover, &ep.Published)
		if errors.Is(err, sql.ErrNoRows) {
			v, e := a.tools.Extract(a.ctx, y, p.Options, ep.Source, "", false, false)
			if e != nil || !v.Ready() || v.ID != id {
				log.Printf("%s 暂无可用详情: %v", id, e)
				continue
			}
			ep.Title = first(v.Title, entry.Title, id)
			ep.Description = v.Description
			ep.Cover = first(v.Cover(), entry.Cover())
			ep.Published = v.Published()
			_, err = a.db.Exec(`INSERT OR IGNORE INTO episode_meta(episode_id,title,description,source_url,cover_image_url,published_at) VALUES(?,?,?,?,?,NULLIF(?,''))`, id, ep.Title, ep.Description, ep.Source, ep.Cover, ep.Published)
		}
		if err != nil {
			return meta, nil, err
		}
		eps = append(eps, ep)
	}
	return meta, eps, nil
}

type biliMedia struct {
	BVID, Title, Desc, Pic, Cover string
	Pubtime, Pubdate              int64
}
type biliMeta struct {
	Title, Name, Intro, Description, Cover string
	CoverURL                               string `json:"cover_url"`
	Mid, Total                             int64
}
type biliData struct {
	Info, Meta       biliMeta
	Medias, Archives []biliMedia
	Desc, Pic        string
}

func biliGet(ctx context.Context, endpoint string) (*biliData, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Referer", "https://www.bilibili.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	var payload struct {
		Code int
		Data *biliData
	}
	if e = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&payload); e != nil {
		return nil, e
	}
	if res.StatusCode != 200 || payload.Code != 0 || payload.Data == nil {
		return nil, fmt.Errorf("哔哩哔哩 HTTP %d code=%d", res.StatusCode, payload.Code)
	}
	return payload.Data, nil
}

var listPath = regexp.MustCompile(`(?:^|/)lists/([0-9]+)(?:/|$)`)
var digits = regexp.MustCompile(`^[0-9]+$`)

func biliList(ctx context.Context, base, source string) (episode, []episode, error) {
	u, e := url.Parse(source)
	if e != nil || !(u.Hostname() == "bilibili.com" || strings.HasSuffix(u.Hostname(), ".bilibili.com")) {
		return episode{}, nil, errors.New("无效哔哩哔哩地址")
	}
	sid := u.Query().Get("sid")
	if m := listPath.FindStringSubmatch(u.Path); m != nil {
		sid = m[1]
	}
	if !digits.MatchString(sid) {
		return episode{}, nil, errors.New("缺少合集 ID")
	}
	data, e := biliGet(ctx, base+"/x/space/fav/season/list?season_id="+sid)
	var meta biliMeta
	var items []biliMedia
	if e == nil && data.Medias != nil {
		meta = data.Info
		items = data.Medias
	} else {
		data, e = biliGet(ctx, base+"/x/series/series?series_id="+sid)
		if e != nil {
			return episode{}, nil, e
		}
		meta = data.Meta
		data, e = biliGet(ctx, fmt.Sprintf("%s/x/series/archives?mid=%d&series_id=%s&ps=%d", base, meta.Mid, sid, meta.Total))
		if e != nil {
			return episode{}, nil, e
		}
		items = data.Archives
	}
	var eps []episode
	for _, m := range items {
		if ctx.Err() != nil {
			return episode{}, nil, ctx.Err()
		}
		if !biliID.MatchString("/video/" + m.BVID) {
			continue
		}
		if detail, e := biliGet(ctx, base+"/x/web-interface/view?bvid="+m.BVID); e == nil {
			m.Desc = first(detail.Desc, m.Desc)
			m.Pic = first(detail.Pic, m.Pic)
		}
		eps = append(eps, episode{ID: m.BVID, Source: "https://www.bilibili.com/video/" + m.BVID, Title: m.Title, Description: m.Desc, Cover: first(m.Pic, m.Cover), Published: downloader.Timestamp(max(m.Pubdate, m.Pubtime))})
	}
	return episode{Title: first(meta.Title, meta.Name), Cover: first(meta.Cover, meta.CoverURL), Description: first(meta.Intro, meta.Description)}, eps, nil
}
