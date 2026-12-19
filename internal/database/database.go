package database

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Fatpandac/AnyCast/internal/config"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS podcast(name TEXT PRIMARY KEY,url TEXT,update_period_cron TEXT,keep_latest INT,sort_by TEXT,sort_order TEXT,channel_title TEXT,channel_description TEXT,channel_image TEXT);
CREATE TABLE IF NOT EXISTS episode(id INTEGER PRIMARY KEY AUTOINCREMENT,podcast_name TEXT NOT NULL,episode_id TEXT NOT NULL,title TEXT,description TEXT,source_url TEXT,file_name TEXT NOT NULL,published_at TEXT,created_at TEXT DEFAULT (datetime('now','localtime')),cover_image_url TEXT,FOREIGN KEY(podcast_name) REFERENCES podcast(name),UNIQUE(podcast_name,episode_id));
CREATE TABLE IF NOT EXISTS episode_meta(episode_id TEXT PRIMARY KEY,title TEXT,description TEXT,source_url TEXT,cover_image_url TEXT,published_at TEXT,cached_at TEXT DEFAULT (datetime('now','localtime')));
CREATE TABLE IF NOT EXISTS inbox_item(id TEXT PRIMARY KEY,source_url TEXT NOT NULL,status TEXT NOT NULL DEFAULT 'queued',title TEXT NOT NULL DEFAULT '',description TEXT NOT NULL DEFAULT '',created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,published_at TEXT,attempt INTEGER NOT NULL DEFAULT 0,failure_code TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS inbox_token(id TEXT PRIMARY KEY,digest TEXT NOT NULL,created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')));`

func verifySchema(db *sql.Tx) error {
	for table, columns := range map[string]string{
		"podcast":      "name,url,update_period_cron,keep_latest,sort_by,sort_order,channel_title,channel_description,channel_image",
		"episode":      "id,podcast_name,episode_id,title,description,source_url,file_name,published_at,created_at,cover_image_url",
		"episode_meta": "episode_id,title,description,source_url,cover_image_url,published_at",
		"inbox_item":   "id,source_url,status,title,description,created_at,published_at,attempt,failure_code",
		"inbox_token":  "id,digest,created_at",
	} {
		if _, err := db.Exec("SELECT " + columns + " FROM " + table + " LIMIT 0"); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
	}
	return nil
}
func upgrade(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var tables, known int
	if err = tx.QueryRow(`SELECT count(*), count(*) FILTER (WHERE name IN ('episode','podcast')) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&tables, &known); err != nil {
		return err
	}
	if tables > 0 && known != 2 {
		return errors.New("database.db 不是可识别的 AnyCast 数据库")
	}
	if _, err = tx.Exec(schema); err != nil {
		return err
	}
	for table, columns := range map[string][]string{"podcast": {"channel_title TEXT", "channel_description TEXT", "channel_image TEXT"}, "episode": {"cover_image_url TEXT"}, "inbox_item": {"attempt INTEGER NOT NULL DEFAULT 0", "failure_code TEXT NOT NULL DEFAULT ''"}} {
		for _, def := range columns {
			var found bool
			if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)`, table, strings.Fields(def)[0]).Scan(&found); err != nil {
				return err
			}
			if !found {
				if _, err = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + def); err != nil {
					return err
				}
			}
		}
	}
	if err = verifySchema(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func Open() (*sql.DB, error) {
	f, err := os.OpenFile("database.db", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:database.db?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = upgrade(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func SyncPodcast(db *sql.DB, p config.Podcast) error {
	_, err := db.Exec(`INSERT INTO podcast(name,url,update_period_cron,keep_latest,sort_by,sort_order) VALUES(?,?,?,?,?,?) ON CONFLICT(name) DO UPDATE SET url=excluded.url,update_period_cron=excluded.update_period_cron,keep_latest=excluded.keep_latest,sort_by=excluded.sort_by,sort_order=excluded.sort_order`, p.Name, p.URL, p.Cron, p.Keep, p.Sort, p.Order)
	return err
}
func Rows(db *sql.DB, q string, args ...any) ([]map[string]any, error) {
	r, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	cols, err := r.Columns()
	if err != nil {
		return nil, err
	}
	list := []map[string]any{}
	for r.Next() {
		v := make([]any, len(cols))
		ptr := make([]any, len(cols))
		for i := range v {
			ptr[i] = &v[i]
		}
		if err = r.Scan(ptr...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, k := range cols {
			row[k] = v[i]
		}
		list = append(list, row)
	}
	return list, r.Err()
}
