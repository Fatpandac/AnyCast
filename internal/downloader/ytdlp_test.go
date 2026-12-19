package downloader

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Fatpandac/AnyCast/internal/config"
)

func TestDownloadIdentityAndRecovery(t *testing.T) {
	t.Chdir(t.TempDir())
	var client Client
	tool, err := filepath.Abs("yt-dlp")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(tool, []byte(`#!/bin/sh
case " $* " in *" --version "*) echo 2026.12.1; exit;; esac
while [ "$1" != '--paths' ]; do shift || exit 1; done
printf 'new' > "$2/audio.m4a"
echo '{"id":"BV1234567890_p1","title":"part 1"}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	y := config.YouTube{Binary: tool}
	if err = checkVersion(t.Context(), tool); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Download(t.Context(), y, nil, "https://www.bilibili.com/video/BV1234567890/?p=2", "inbox-media", "bili-BV1234567890-p2", true); err == nil {
		t.Fatal("published wrong part")
	}
	if _, err = client.Download(t.Context(), y, nil, "https://www.bilibili.com/video/BV1234567890/?p=1", "inbox-media", "bili-BV1234567890-p1", true); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Download(t.Context(), y, nil, "https://www.bilibili.com/video/BV1234567891", "downloads/demo", "BV1234567891", false); err == nil {
		t.Fatal("published different BV")
	}
}
