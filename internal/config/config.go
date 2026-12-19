package config

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"go.yaml.in/yaml/v3"
)

type object = map[string]any

type Podcast struct {
	Name    string `yaml:"name" json:"name"`
	URL     string `yaml:"url" json:"url"`
	Cron    string `yaml:"update_period_cron" json:"update_period_cron"`
	Keep    *int   `yaml:"keep_latest,omitempty" json:"keep_latest"`
	Sort    string `yaml:"sort_by" json:"sort_by"`
	Order   string `yaml:"sort_order" json:"sort_order"`
	Page    int    `yaml:"page_size" json:"page_size"`
	Options object `yaml:"yt_dlp_options,omitempty" json:"yt_dlp_options"`
	Extra   object `yaml:",inline" json:"-"`
	Count   *int   `yaml:"-" json:"episode_count,omitempty"`
}
type Server struct {
	Host  string `yaml:"host" json:"host"`
	Port  int    `yaml:"port" json:"port"`
	Extra object `yaml:",inline" json:"-"`
}
type YouTube struct {
	Binary  string `yaml:"executable,omitempty" json:"-"`
	Auto    bool   `yaml:"auto_update,omitempty" json:"-"`
	Cookies string `yaml:"cookies_file,omitempty" json:"cookies_file"`
	Browser string `yaml:"cookies_from_browser,omitempty" json:"cookies_from_browser"`
	Extra   object `yaml:",inline" json:"-"`
}
type Credential struct {
	ID        string `yaml:"id"`
	PublicKey string `yaml:"public_key"`
	Count     uint32 `yaml:"sign_count"`
	Extra     object `yaml:",inline"`
}
type Admin struct {
	Hash     string                  `yaml:"password_hash,omitempty"`
	Public   *string                 `yaml:"public_origin,omitempty"`
	Legacy   string                  `yaml:"passkey_origin,omitempty"`
	Keys     []Credential            `yaml:"passkeys,omitempty"`
	Archived map[string][]Credential `yaml:"passkeys_by_rp,omitempty"`
	Secret   string                  `yaml:"passkey_secret,omitempty"`
	Extra    object                  `yaml:",inline"`
}
type Config struct {
	Podcasts []Podcast `yaml:"podcasts"`
	Server   Server    `yaml:"server"`
	YouTube  YouTube   `yaml:"youtube,omitempty"`
	Admin    Admin     `yaml:"admin,omitempty"`
	Extra    object    `yaml:",inline"`
}

func (c Config) Find(name string) int {
	for i, p := range c.Podcasts {
		if p.Name == name {
			return i
		}
	}
	return -1
}
func (p *Podcast) Defaults() {
	if p.Sort == "" {
		p.Sort = "date"
	}
	if p.Order == "" {
		p.Order = "desc"
	}
	if p.Page == 0 {
		p.Page = 20
	}
	if p.Options == nil {
		p.Options = object{}
	}
}
func SafeName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00")
}

func (y YouTube) Executable() string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(y.Binary, "~/") {
		return filepath.Join(home, y.Binary[2:])
	}
	return cmp.Or(y.Binary, "yt-dlp")
}

func (p Podcast) Validate() error {
	if !SafeName(p.Name) || p.Name == ".artwork" || p.Page < 1 || p.Keep != nil && *p.Keep < 1 || (p.Sort != "date" && p.Sort != "title") || (p.Order != "asc" && p.Order != "desc") {
		return errors.New("播客名称、分页、保留数量或排序无效")
	}
	u, err := url.Parse(p.URL)
	if err != nil || u.User != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("播放列表地址无效")
	}
	if _, err = Schedule(p.Cron); err != nil {
		return fmt.Errorf("Cron 无效: %w", err)
	}
	_, err = OptionArgs(p.Options)
	return err
}
func Load() (Config, error) {
	c := Config{Server: Server{Host: "0.0.0.0", Port: 8000}}
	b, err := os.ReadFile("config.yaml")
	if err != nil {
		return c, err
	}
	if err = yaml.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("config.yaml: %w", err)
	}
	if c.Podcasts == nil || c.Server.Port < 1 || c.Server.Port > 65535 || c.Server.Host == "" {
		return c, errors.New("请检查 config.yaml 的 server 和 podcasts")
	}
	seen := map[string]bool{}
	for i := range c.Podcasts {
		p := &c.Podcasts[i]
		p.Defaults()
		if seen[p.Name] {
			return c, fmt.Errorf("重复订阅 %q", p.Name)
		}
		seen[p.Name] = true
		if err = p.Validate(); err != nil {
			return c, fmt.Errorf("%s: %w", p.Name, err)
		}
	}
	return c, nil
}
func AtomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".anycast-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func (c Config) Save() error {
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return AtomicWrite("config.yaml", b)
}

// Existing schedules number Monday as 0 and require both calendar day and weekday.
type legacySchedule struct {
	days     *cron.SpecSchedule
	weekdays uint64
}

func Schedule(spec string) (legacySchedule, error) {
	f := strings.Fields(strings.ToLower(spec))
	if len(f) != 5 {
		return legacySchedule{}, errors.New("需要五个字段")
	}
	dow := f[4]
	for i, name := range []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"} {
		dow = strings.ReplaceAll(dow, name, fmt.Sprint(i))
	}
	f[4] = "*"
	base, err := cron.ParseStandard(strings.Join(f, " "))
	if err != nil {
		return legacySchedule{}, err
	}
	week, err := cron.ParseStandard("0 0 * * " + dow)
	if err != nil {
		return legacySchedule{}, err
	}
	return legacySchedule{base.(*cron.SpecSchedule), week.(*cron.SpecSchedule).Dow}, nil
}
func (s legacySchedule) matches(t time.Time) bool {
	return s.weekdays&(1<<((int(t.Weekday())+6)%7)) != 0
}
func (s legacySchedule) Next(t time.Time) time.Time {
	limit := t.AddDate(28, 0, 0)
	for {
		n := s.days.Next(t)
		if n.IsZero() || n.After(limit) {
			return time.Time{}
		}
		if s.matches(n) {
			return n
		}
		t = time.Date(n.Year(), n.Month(), n.Day(), 23, 59, 59, 0, n.Location())
	}
}
