package database

import (
	"database/sql"
	"testing"
)

func TestOldSchemaRollback(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := sql.Open("sqlite", "database.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE podcast(name TEXT PRIMARY KEY); CREATE TABLE episode(id INTEGER PRIMARY KEY, file_name TEXT); INSERT INTO episode VALUES(1,'original')`); err != nil {
		t.Fatal(err)
	}
	if err = upgrade(db); err == nil {
		t.Fatal("incompatible schema accepted")
	}
	var count int
	if err = db.QueryRow(`select count(*) from pragma_table_info('episode')`).Scan(&count); err != nil || count != 2 {
		t.Fatal("partial migration", err, count)
	}
}
func TestOpenNewAndExistingDatabase(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO inbox_item(id,source_url,status) VALUES ('yt-01234567890','https://youtu.be/01234567890','ready')`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var state string
	var attempt int
	var code string
	if err = db.QueryRow(`SELECT status,attempt,failure_code FROM inbox_item`).Scan(&state, &attempt, &code); err != nil || state != "ready" || attempt != 0 || code != "" {
		t.Fatal(state, attempt, code, err)
	}
}
