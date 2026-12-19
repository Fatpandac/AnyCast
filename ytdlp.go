package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

type video struct {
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
	Entries []*video `json:"entries"`
}

func (v video) ready() bool {
	return v.ID != "" && v.Live != "is_live" && v.Live != "is_upcoming" && v.Live != "post_live"
}
func (v video) cover() string {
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
func (v video) published() string {
	if v.Timestamp > 0 {
		return iso(v.Timestamp)
	}
	if v.Release > 0 {
		return iso(v.Release)
	}
	t, e := time.Parse("20060102", v.Upload)
	if e != nil {
		return ""
	}
	return iso(t.Unix())
}
func (y youtube) binary() string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(y.Binary, "~/") {
		return filepath.Join(home, y.Binary[2:])
	}
	return first(y.Binary, "yt-dlp")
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

type toolState struct {
	mu      sync.Mutex
	active  int
	last    time.Time
	warning string
}

func (a *app) toolStatus(w http.ResponseWriter, r *http.Request, c config) error {
	a.tools.mu.Lock()
	defer a.tools.mu.Unlock()
	var warning any
	if a.tools.warning != "" {
		warning = a.tools.warning
	}
	return send(w, 200, object{"update_error": warning})
}
func (s *toolState) acquire(ctx context.Context, y youtube) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if y.Auto && s.active == 0 && time.Since(s.last) >= 24*time.Hour {
		s.last = time.Now()
		s.warning = ""
		timeout, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if err := exec.CommandContext(timeout, y.binary(), "--ignore-config", "--update").Run(); err != nil {
			s.warning = "yt-dlp 自动更新失败，请用原安装方式更新"
			log.Println(s.warning)
		}
	}
	if err := checkVersion(ctx, y.binary()); err != nil {
		return err
	}
	s.active++
	return nil
}
func (s *toolState) release() { s.mu.Lock(); s.active--; s.mu.Unlock() }

var scalarFlags = map[string]string{"format": "format", "proxy": "proxy", "socket_timeout": "socket-timeout", "retries": "retries", "fragment_retries": "fragment-retries", "extractor_retries": "extractor-retries", "concurrent_fragment_downloads": "concurrent-fragments", "ratelimit": "limit-rate", "source_address": "source-address", "ffmpeg_location": "ffmpeg-location", "sleep_interval": "sleep-interval", "max_sleep_interval": "max-sleep-interval", "sleep_interval_requests": "sleep-requests", "impersonate": "impersonate"}
var boolFlags = map[string][2]string{"quiet": {"quiet", "no-quiet"}, "no_warnings": {"no-warnings", ""}, "noplaylist": {"no-playlist", "yes-playlist"}, "ignoreerrors": {"ignore-errors", "abort-on-error"}, "extract_flat": {"flat-playlist", "no-flat-playlist"}, "skip_unavailable_fragments": {"skip-unavailable-fragments", "abort-on-unavailable-fragments"}, "nocheckcertificate": {"no-check-certificates", ""}, "continuedl": {"continue", "no-continue"}, "overwrites": {"force-overwrites", "no-overwrites"}, "skip_download": {}}

func optionArgs(options object) ([]string, error) {
	var args []string
	for key, val := range options {
		if val == nil {
			continue
		}
		bad := fmt.Errorf("不支持或无效的 yt_dlp_options.%s", key)
		if flag := scalarFlags[key]; flag != "" {
			switch val.(type) {
			case string, int, float64:
				args = append(args, "--"+flag+"="+fmt.Sprint(val))
			default:
				return nil, bad
			}
			continue
		}
		if flags, ok := boolFlags[key]; ok {
			b, ok := val.(bool)
			if !ok {
				return nil, bad
			}
			flag := flags[0]
			if !b {
				flag = flags[1]
			}
			if flag != "" {
				args = append(args, "--"+flag)
			}
			continue
		}
		switch key {
		case "cookiefile":
			if _, ok := val.(string); !ok {
				return nil, bad
			}
		case "cookiesfrombrowser":
			parts, ok := val.([]any)
			if !ok || len(parts) != 4 {
				return nil, bad
			}
			spec := fmt.Sprint(parts[0])
			for _, p := range []struct {
				i   int
				sep string
			}{{2, "+"}, {1, ":"}, {3, "::"}} {
				if parts[p.i] != nil && parts[p.i] != "" {
					spec += p.sep + fmt.Sprint(parts[p.i])
				}
			}
			args = append(args, "--cookies-from-browser="+spec)
		case "extractor_args", "js_runtimes", "http_headers":
			values, ok := val.(object)
			if !ok {
				return nil, bad
			}
			for name, item := range values {
				if key == "http_headers" {
					args = append(args, "--add-headers="+name+":"+fmt.Sprint(item))
					continue
				}
				settings, ok := item.(object)
				if !ok {
					return nil, bad
				}
				if key == "js_runtimes" {
					for k := range settings {
						if k != "path" {
							return nil, bad
						}
					}
					if path := text(settings, "path"); path != "" {
						name += ":" + path
					}
					args = append(args, "--js-runtimes="+name)
					continue
				}
				var params []string
				for k, v := range settings {
					if l, ok := v.([]any); ok {
						var list []string
						for _, x := range l {
							list = append(list, fmt.Sprint(x))
						}
						v = strings.Join(list, ",")
					}
					params = append(params, k+"="+fmt.Sprint(v))
				}
				args = append(args, "--extractor-args="+name+":"+strings.Join(params, ";"))
			}
		case "postprocessors":
			list, ok := val.([]any)
			if !ok || len(list) != 1 {
				return nil, bad
			}
			p, ok := list[0].(object)
			if !ok || p["key"] != "FFmpegExtractAudio" || first(text(p, "preferredcodec"), "m4a") != "m4a" {
				return nil, bad
			}
			for k := range p {
				if k != "key" && k != "preferredcodec" && k != "preferredquality" {
					return nil, bad
				}
			}
			if v := p["preferredquality"]; v != nil {
				args = append(args, "--audio-quality="+fmt.Sprint(v))
			}
		default:
			return nil, bad
		}
	}
	return args, nil
}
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
func (a *app) extract(y youtube, options object, source, dir string, flat, inbox bool) (video, error) {
	var v video
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Hour)
	defer cancel()
	if err := a.tools.acquire(ctx, y); err != nil {
		return v, err
	}
	defer a.tools.release()
	tmp, e := os.MkdirTemp("", "anycast-*")
	if e != nil {
		return v, e
	}
	defer os.RemoveAll(tmp)
	u, e := url.Parse(source)
	if e != nil {
		return v, e
	}
	yt := isYoutube(strings.ToLower(u.Hostname()))
	args := []string{"--ignore-config", "--no-update", "--no-progress"}
	if yt {
		args = append(args, "--js-runtimes", "node")
		if dir == "" {
			args = append(args, "--extractor-args", "youtubetab:skip=authcheck")
		}
		if path := first(text(options, "cookiefile"), y.Cookies); path != "" {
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
	extra, err := optionArgs(options)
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
	cmd := exec.CommandContext(ctx, y.binary(), append(args, "--", source)...)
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
func (a *app) download(y youtube, options object, source, dir, key string, inbox bool) (video, error) {
	var v video
	if !safeName(key) {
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
	v, err = a.extract(y, options, source, tmp, false, inbox)
	if err != nil {
		return v, err
	}
	if !v.ready() {
		return v, errors.New("视频尚未就绪")
	}
	u, _ := url.Parse(source)
	if isYoutube(u.Hostname()) {
		if v.ID != u.Query().Get("v") {
			return v, errors.New("YouTube ID 不匹配")
		}
	} else {
		part := first(u.Query().Get("p"), "1")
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
