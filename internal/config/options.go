package config

import (
	"cmp"
	"fmt"
	"strings"
)

var scalarFlags = map[string]string{"format": "format", "proxy": "proxy", "socket_timeout": "socket-timeout", "retries": "retries", "fragment_retries": "fragment-retries", "extractor_retries": "extractor-retries", "concurrent_fragment_downloads": "concurrent-fragments", "ratelimit": "limit-rate", "source_address": "source-address", "ffmpeg_location": "ffmpeg-location", "sleep_interval": "sleep-interval", "max_sleep_interval": "max-sleep-interval", "sleep_interval_requests": "sleep-requests", "impersonate": "impersonate"}
var boolFlags = map[string][2]string{"quiet": {"quiet", "no-quiet"}, "no_warnings": {"no-warnings", ""}, "noplaylist": {"no-playlist", "yes-playlist"}, "ignoreerrors": {"ignore-errors", "abort-on-error"}, "extract_flat": {"flat-playlist", "no-flat-playlist"}, "skip_unavailable_fragments": {"skip-unavailable-fragments", "abort-on-unavailable-fragments"}, "nocheckcertificate": {"no-check-certificates", ""}, "continuedl": {"continue", "no-continue"}, "overwrites": {"force-overwrites", "no-overwrites"}, "skip_download": {}}

func OptionArgs(options object) ([]string, error) {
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
					if path, _ := settings["path"].(string); path != "" {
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
			codec, _ := p["preferredcodec"].(string)
			if !ok || p["key"] != "FFmpegExtractAudio" || cmp.Or(codec, "m4a") != "m4a" {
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
