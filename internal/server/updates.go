package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Fatpandac/AnyCast/internal/config"
)

// Version and Commit identify the running build; cmd/anycast sets them from ldflags.
var Version, Commit = "dev", ""

// ErrRestart asks the caller to exec the replaced binary after a clean shutdown.
var ErrRestart = errors.New("restart requested")

var releaseAPI = "https://api.github.com/repos/Fatpandac/AnyCast"

type release struct {
	Tag    string `json:"tag_name"`
	Commit string `json:"target_commitish"`
	Assets []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

type updateState struct {
	mu                    sync.Mutex
	latest                *release
	notes, err            string
	checked               time.Time
	phase, target, result string
}

func getJSON(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AnyCast/"+Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("GitHub 返回 %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(v)
}

func newer(r *release) bool { return Version != "dev" && r != nil && r.Tag > Version }

func (a *app) checkUpdate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var r release
	err := getJSON(ctx, releaseAPI+"/releases/latest", &r)
	var notes []string
	if err == nil && newer(&r) && Commit != "" && r.Commit != "" {
		var cmp struct {
			Commits []struct {
				SHA    string
				Commit struct {
					Message string
					Author  struct{ Date string }
				}
			}
		}
		// Notes are optional: the release itself is enough to update.
		if getJSON(ctx, releaseAPI+"/compare/"+Commit+"..."+r.Commit, &cmp) == nil {
			for _, c := range slices.Backward(cmp.Commits) {
				notes = append(notes, fmt.Sprintf("%.7s · %s\n%s", c.SHA, c.Commit.Author.Date, c.Commit.Message))
			}
		}
	}
	u := &a.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	u.checked = time.Now()
	if err != nil {
		u.err = "检查更新失败：" + err.Error()
		return err
	}
	u.latest, u.notes, u.err = &r, strings.Join(notes, "\n\n"), ""
	return nil
}

func (a *app) updateLoop() {
	for {
		if err := a.checkUpdate(a.ctx); err != nil && a.ctx.Err() == nil {
			log.Println("检查应用更新失败:", err)
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// asset returns the download for this platform; the caller holds u.mu.
func (u *updateState) asset() (url, digest string) {
	name := fmt.Sprintf("anycast-%s-%s-%s.tar.gz", u.latest.Tag, runtime.GOOS, runtime.GOARCH)
	for _, as := range u.latest.Assets {
		if as.Name == name {
			return as.URL, as.Digest
		}
	}
	return "", ""
}

func (a *app) updateStatus() object {
	u := &a.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	s := object{"current_version": Version, "current_sha": Commit, "latest_version": nil, "latest_sha": nil, "latest_message": u.notes, "checked_at": nil,
		"update_available": newer(u.latest), "can_update": false, "reason": "", "error": u.err, "phase": "idle", "target": u.target, "message": u.result}
	if u.phase != "" {
		s["phase"] = u.phase
	}
	if !u.checked.IsZero() {
		s["checked_at"] = u.checked.UTC().Format(time.RFC3339)
	}
	url := ""
	if u.latest != nil {
		s["latest_version"], s["latest_sha"] = u.latest.Tag, u.latest.Commit
		url, _ = u.asset()
	}
	switch {
	case Version == "dev":
		s["reason"] = "本地开发构建不支持在线更新，请使用 GitHub Release 中的版本"
	case !newer(u.latest):
	case url == "":
		s["reason"] = fmt.Sprintf("新版本没有 %s/%s 安装包", runtime.GOOS, runtime.GOARCH)
	default:
		s["can_update"] = u.phase != "downloading" && u.phase != "restarting"
	}
	return s
}

func (a *app) updateAPI(w http.ResponseWriter, r *http.Request, c config.Config) error {
	switch r.Pattern {
	case "POST /api/admin/updates/check":
		if err := a.checkUpdate(r.Context()); err != nil {
			return fail(502, "检查更新失败："+err.Error())
		}
	case "POST /api/admin/updates/install":
		var in struct{ Target string }
		if err := decode(r, &in); err != nil {
			return err
		}
		if s := a.updateStatus(); s["can_update"] != true || s["latest_version"] != in.Target {
			return fail(409, "目标版本已变化或当前无法更新，请重新检查更新")
		}
		u := &a.updates
		u.mu.Lock()
		url, digest := u.asset()
		u.phase, u.target, u.result = "downloading", in.Target, ""
		u.mu.Unlock()
		a.workers.Go(func() { a.install(url, digest, in.Target) })
		return send(w, 202, a.updateStatus())
	}
	return send(w, 200, a.updateStatus())
}

func (a *app) install(url, digest, target string) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err == nil {
		err = replaceBinary(a.ctx, url, digest, target, exe)
	}
	u := &a.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		log.Printf("应用更新到 %s 失败: %v", target, err)
		u.phase, u.result = "failed", "更新失败，仍在运行原版本："+err.Error()
		return
	}
	log.Printf("已安装 %s，正在重启", target)
	u.phase = "restarting"
	a.restart.Store(true)
	a.stop()
}

// replaceBinary verifies the release tarball and atomically swaps it in, keeping exe.previous.
func replaceBinary(ctx context.Context, url, digest, version, exe string) error {
	want, ok := strings.CutPrefix(digest, "sha256:")
	if !ok {
		return errors.New("安装包缺少 SHA-256 校验值")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("下载安装包失败：%s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
		return errors.New("安装包 SHA-256 校验失败")
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, e := tr.Next()
		if e != nil {
			return errors.New("安装包中没有 anycast 可执行文件")
		}
		if h.Name == "anycast" && h.Typeflag == tar.TypeReg {
			break
		}
	}
	// Same directory keeps the final rename atomic.
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".anycast-update-*")
	if err != nil {
		return fmt.Errorf("无法写入程序目录：%w", err)
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, tr)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0755)
	}
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, tmp.Name(), "--version").Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != version {
		return fmt.Errorf("新版本自检失败（%q）", got)
	}
	os.Remove(exe + ".previous")
	if err = os.Link(exe, exe+".previous"); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), exe)
}
