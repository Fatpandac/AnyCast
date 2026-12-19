package downloader

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Fatpandac/AnyCast/internal/config"
)

type Video struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Timestamp   int64  `json:"timestamp"`
	Release     int64  `json:"release_timestamp"`
	Upload      string `json:"upload_date"`
	Thumbnail   string `json:"thumbnail"`
	Thumbnails  []struct {
		URL           string
		Width, Height int
	} `json:"thumbnails"`
	Live    string   `json:"live_status"`
	Entries []*Video `json:"entries"`
}

func (v Video) Ready() bool {
	return v.ID != "" && v.Live != "is_live" && v.Live != "is_upcoming" && v.Live != "post_live"
}
func (v Video) Cover() string {
	best := ""
	area := -1
	for _, thumb := range v.Thumbnails {
		if thumb.URL != "" && !strings.Contains(thumb.URL, "?") && thumb.Width*thumb.Height > area {
			best = thumb.URL
			area = thumb.Width * thumb.Height
		}
	}
	if best == "" {
		best = v.Thumbnail
		if best == "" && len(v.Thumbnails) > 0 {
			best = v.Thumbnails[len(v.Thumbnails)-1].URL
		}
	}
	return strings.SplitN(best, "?", 2)[0]
}
func (v Video) Published() string {
	if v.Timestamp > 0 {
		return Timestamp(v.Timestamp)
	}
	if v.Release > 0 {
		return Timestamp(v.Release)
	}
	t, e := time.Parse("20060102", v.Upload)
	if e != nil {
		return ""
	}
	return Timestamp(t.Unix())
}

func Timestamp(ts int64) string {
	if ts <= 0 {
		return ""
	}
	return time.Unix(ts, 0).UTC().Format("2006-01-02T15:04:05-07:00")
}

func IsYouTube(host string) bool {
	switch host {
	case "www.youtube.com", "youtube.com", "m.youtube.com", "music.youtube.com", "youtu.be":
		return true
	}
	return false
}

var versionPattern = regexp.MustCompile(`^(\d{4}\.\d{1,2}\.\d{1,2})[.\w+-]*$`)

func checkVersion(ctx context.Context, binary string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, binary, "--ignore-config", "--version").Output()
	if err != nil {
		return fmt.Errorf("检查 yt-dlp 失败: %w", err)
	}
	m := versionPattern.FindStringSubmatch(strings.TrimSpace(string(data)))
	if m == nil {
		return errors.New("无法识别 yt-dlp 版本")
	}
	date, err := time.Parse("2006.1.2", m[1])
	if err != nil || date.Before(time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)) {
		return fmt.Errorf("当前 yt-dlp %s，需要 >= 2026.10.26，请先升级外部工具", m[1])
	}
	return nil
}

type Client struct {
	mu      sync.Mutex
	active  int
	last    time.Time
	warning string
}

func (s *Client) Warning() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.warning
}
func (s *Client) acquire(ctx context.Context, y config.YouTube) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if y.Auto && s.active == 0 && time.Since(s.last) >= 24*time.Hour {
		s.last = time.Now()
		s.warning = ""
		timeout, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if err := exec.CommandContext(timeout, y.Executable(), "--ignore-config", "--update").Run(); err != nil {
			s.warning = "yt-dlp 自动更新失败，请用原安装方式更新"
			log.Println(s.warning)
		}
	}
	if err := checkVersion(ctx, y.Executable()); err != nil {
		return err
	}
	s.active++
	return nil
}
func (s *Client) release() { s.mu.Lock(); s.active--; s.mu.Unlock() }

func copyCookies(path, dir string) (string, error) {
	in, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer in.Close()
	file, e := os.CreateTemp(dir, "cookies-*")
	if e != nil {
		return "", e
	}
	_, e = io.Copy(file, in)
	if closeErr := file.Close(); e == nil {
		e = closeErr
	}
	return file.Name(), e
}
func (s *Client) Extract(ctx context.Context, y config.YouTube, options map[string]any, source, dir string, flat, inbox bool) (Video, error) {
	var v Video
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	if err := s.acquire(ctx, y); err != nil {
		return v, err
	}
	defer s.release()
	tmp, e := os.MkdirTemp("", "anycast-*")
	if e != nil {
		return v, e
	}
	defer os.RemoveAll(tmp)
	u, e := url.Parse(source)
	if e != nil {
		return v, e
	}
	yt := IsYouTube(strings.ToLower(u.Hostname()))
	args := []string{"--ignore-config", "--no-update", "--no-progress"}
	if yt {
		args = append(args, "--js-runtimes", "node")
		if dir == "" {
			args = append(args, "--extractor-args", "youtubetab:skip=authcheck")
		}
		cookies, _ := options["cookiefile"].(string)
		if path := cmp.Or(cookies, y.Cookies); path != "" {
			copy, e := copyCookies(path, tmp)
			if e != nil {
				return v, e
			}
			args = append(args, "--cookies", copy)
		} else if y.Browser != "" {
			args = append(args, "--cookies-from-browser", y.Browser)
		}
	} else if !strings.EqualFold(u.Host, "www.bilibili.com") {
		return v, errors.New("不支持的下载来源")
	}
	if dir != "" {
		format := "worstaudio/worst[acodec!=none]"
		if inbox || !yt {
			format = "bestaudio/best[acodec!=none]"
		}
		args = append(args, "--format", format, "--abort-on-unavailable-fragments")
	}
	extra, err := config.OptionArgs(options)
	if err != nil {
		return v, err
	}
	args = append(args, extra...)
	if dir != "" {
		args = append(args, "--no-simulate", "--no-playlist", "--abort-on-error", "--paths", dir, "--output", "audio.%(ext)s", "--extract-audio", "--audio-format", "m4a", "--print", "after_move:%(.{id,title,description,live_status})j")
	} else {
		args = append(args, "--skip-download", "--dump-single-json")
		if flat {
			args = append(args, "--flat-playlist", "--ignore-errors")
		} else {
			args = append(args, "--no-playlist")
		}
	}
	cmd := exec.CommandContext(ctx, y.Executable(), append(args, "--", source)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, e := cmd.Output()
	if e != nil && !(flat && len(out) > 0) {
		msg := ""
		if strings.Contains(stderr.String(), "403") {
			msg = " HTTP 403"
		}
		if strings.Contains(strings.ToLower(stderr.String()), "cookies are no longer valid") {
			msg += " cookies are no longer valid"
		}
		return v, fmt.Errorf("yt-dlp%s: %w", msg, e)
	}
	if err = json.Unmarshal(out, &v); err != nil {
		return v, fmt.Errorf("yt-dlp JSON: %w", err)
	}
	return v, nil
}
func (s *Client) Download(ctx context.Context, y config.YouTube, options map[string]any, source, dir, key string, inbox bool) (Video, error) {
	var v Video
	if !config.SafeName(key) {
		return v, errors.New("文件名无效")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return v, err
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return v, err
	}
	tmp, err := os.MkdirTemp(dir, ".download-*")
	if err != nil {
		return v, err
	}
	defer os.RemoveAll(tmp)
	log.Printf("开始下载 %s/%s", filepath.Base(dir), key)
	v, err = s.Extract(ctx, y, options, source, tmp, false, inbox)
	if err != nil {
		return v, err
	}
	if !v.Ready() {
		return v, errors.New("视频尚未就绪")
	}
	u, _ := url.Parse(source)
	if IsYouTube(u.Hostname()) {
		if v.ID != u.Query().Get("v") {
			return v, errors.New("YouTube ID 不匹配")
		}
	} else {
		part := cmp.Or(u.Query().Get("p"), "1")
		id := filepath.Base(u.Path)
		actual, suffix, hasPart := strings.Cut(v.ID, "_p")
		if strings.HasPrefix(id, "BV") && actual != id || hasPart && suffix != part || !hasPart && part != "1" {
			return v, errors.New("无法确认哔哩哔哩视频或分 P，拒绝发布")
		}
	}
	file := filepath.Join(tmp, "audio.m4a")
	stat, e := os.Lstat(file)
	if e != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return v, errors.New("未生成完整的 M4A 文件")
	}
	// Never overwrite a file retained by an older deployment.
	dest := filepath.Join(dir, key+".m4a")
	if inbox {
		return v, os.Rename(file, dest)
	}
	return v, os.Link(file, dest)
}
