-- Legacy AnyCast schema, before the optional channel, cover and inbox retry fields.
CREATE TABLE podcast (
    name TEXT PRIMARY KEY, url TEXT, update_period_cron TEXT, keep_latest INT,
    sort_by TEXT, sort_order TEXT
);
CREATE TABLE episode (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    podcast_name TEXT NOT NULL, episode_id TEXT NOT NULL, title TEXT,
    description TEXT, source_url TEXT, file_name TEXT NOT NULL, published_at TEXT,
    created_at TEXT DEFAULT (datetime('now', 'localtime')),
    FOREIGN KEY (podcast_name) REFERENCES podcast(name), UNIQUE(podcast_name, episode_id)
);
CREATE TABLE inbox_item (
    id TEXT PRIMARY KEY, source_url TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'queued',
    title TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, published_at TEXT
);
CREATE TABLE inbox_token (
    id TEXT PRIMARY KEY, digest TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
INSERT INTO podcast(name, url, update_period_cron) VALUES ('demo', 'https://www.youtube.com/playlist?list=example', '0 6 * * 0');
INSERT INTO episode(podcast_name, episode_id, title, file_name) VALUES ('demo', 'abcdefghijk', '旧节目', 'A #1.m4a');
INSERT INTO inbox_item(id, source_url, status) VALUES ('yt-01234567890', 'https://www.youtube.com/watch?v=01234567890', 'ready');
INSERT INTO inbox_token(id, digest) VALUES ('aaaaaaaaaaaaaaaaaaaaaaaa', '76193298df701109077d524ea157b9d8575ef43d489db176dc106a629c27df6f');
