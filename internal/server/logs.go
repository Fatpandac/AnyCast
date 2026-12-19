package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/Fatpandac/AnyCast/internal/config"
)

const logPath = "logs/anycast-runtime.log"

func logName(i int) string {
	if i == 0 {
		return logPath
	}
	return fmt.Sprintf("%s.%d", logPath, i)
}

type runtimeLog struct{}

func (runtimeLog) Write(b []byte) (int, error) {
	if s, e := os.Stat(logPath); e == nil && s.Size()+int64(len(b)) > 10<<20 {
		for i := 5; i >= 0; i-- {
			if e = os.Rename(logName(i), logName(i+1)); e != nil && !os.IsNotExist(e) {
				return 0, e
			}
		}
	}
	f, e := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return 0, e
	}
	defer f.Close()
	return f.Write(b)
}

type logFile struct {
	path  string
	inode uint64
	size  int64
}

func (f logFile) cursor(pos int64) string { return fmt.Sprintf("%d:%d", f.inode, pos) }
func logs(w http.ResponseWriter, r *http.Request, c config.Config) error {
	before, after := r.URL.Query().Get("before"), r.URL.Query().Get("after")
	if before != "" && after != "" {
		return fail(422, "只能指定 before 或 after")
	}
	var files []logFile
	for i := 0; i <= 6; i++ {
		if stat, err := os.Stat(logName(i)); err == nil && stat.Size() > 0 {
			files = append(files, logFile{logName(i), stat.Sys().(*syscall.Stat_t).Ino, stat.Size()})
		}
	}
	page := object{"before": nil, "after": nil, "lines": []string{}}
	idx := 0
	var pos int64
	if cursor := first(before, after); cursor != "" {
		ino, offset, _ := strings.Cut(cursor, ":")
		id, e := strconv.ParseUint(ino, 10, 64)
		n, err := strconv.ParseInt(offset, 10, 64)
		if e != nil || err != nil || n < 0 {
			return fail(422, "日志游标无效")
		}
		for idx < len(files) && files[idx].inode != id {
			idx++
		}
		if idx >= len(files) || n > files[idx].size {
			return fail(409, "日志已轮转")
		}
		pos = n
	} else if len(files) == 0 {
		return send(w, 200, page)
	} else {
		pos = files[0].size
	}
	page["after"] = files[0].cursor(files[0].size)
	lines := []string{}
	if after != "" {
		page["after"] = after
	}
	for idx >= 0 && idx < len(files) && len(lines) < 100 {
		item := files[idx]
		f, e := os.Open(item.path)
		if e != nil {
			return fail(409, "日志已轮转")
		}
		start, end := int64(0), pos
		if after != "" {
			start, end = pos, item.size
		}
		data, e := io.ReadAll(io.NewSectionReader(f, start, end-start))
		f.Close()
		if e != nil {
			return e
		}
		if after != "" {
			for line := range bytes.Lines(data) {
				if len(lines) == 100 || line[len(line)-1] != '\n' {
					break
				}
				lines = append(lines, strings.TrimRight(string(line), "\r\n"))
				pos += int64(len(line))
				page["after"] = item.cursor(pos)
			}
			idx--
			pos = 0
			continue
		}
		var older []string
		for len(data) > 0 && len(older)+len(lines) < 100 {
			split := bytes.LastIndexByte(data[:len(data)-1], '\n') + 1
			older = append(older, strings.TrimRight(string(data[split:]), "\r\n"))
			data = data[:split]
		}
		for l, h := 0, len(older)-1; l < h; l, h = l+1, h-1 {
			older[l], older[h] = older[h], older[l]
		}
		lines = append(older, lines...)
		idx++
		if idx < len(files) {
			pos = files[idx].size
		}
		if len(data) > 0 {
			page["before"] = item.cursor(int64(len(data)))
		} else if idx < len(files) && len(lines) == 100 {
			page["before"] = files[idx].cursor(pos)
		}
	}
	page["lines"] = lines
	return send(w, 200, page)
}
