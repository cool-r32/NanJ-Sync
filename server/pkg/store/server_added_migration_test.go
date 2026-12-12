package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 本番データベースは server_added 列より前のやつや: そいつの
// threads テーブルは server_added 以外の全部の列を持っとるんや (deleted_threads の
// ゴミ箱列は既にあるんやで)。そういうデータベースを開いたら冪等な ALTER 経由で
// 列を追加せなあかんし、既存の行を無防備として読み戻せなあかんし、二回目の Open でも
// 生き残らなあかんのや (移行は起動のたびに走るんやで)。
func TestServerAddedMigrationOnProductionShapedDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prod-shaped.db")

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	oldDDL := `
		CREATE TABLE threads (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			dir_name TEXT NOT NULL,
			read_value INTEGER NOT NULL,
			now_value INTEGER NOT NULL,
			count_value INTEGER NOT NULL,
			modified_sync INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL,
			rt_value INTEGER,
			pt_value INTEGER,
			PRIMARY KEY (username, url)
		);
		CREATE TABLE deleted_threads (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			deleted_sync INTEGER NOT NULL,
			updated_at TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			dir_name TEXT NOT NULL DEFAULT '',
			read_value INTEGER NOT NULL DEFAULT 0,
			now_value INTEGER NOT NULL DEFAULT 0,
			count_value INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (username, url)
		);
		INSERT INTO threads (username, url, title, dir_name, read_value, now_value, count_value, modified_sync, updated_at)
		VALUES ('user', 'https://example.com/test/read.cgi/board/100/', 'existing', '★', 3, 3, 9, 7, '2026-12-03T00:00:00Z');
	`
	if _, err := raw.Exec(oldDDL); err != nil {
		t.Fatalf("create old-schema db: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	for open := 1; open <= 2; open++ {
		st, err := Open(path)
		if err != nil {
			t.Fatalf("Open #%d on production-shaped db: %v", open, err)
		}
		record, found, err := st.GetThread(context.Background(), "user", "https://example.com/test/read.cgi/board/100/")
		if err != nil || !found {
			t.Fatalf("Open #%d GetThread: found=%v err=%v", open, found, err)
		}
		if record.ServerAdded {
			t.Fatalf("Open #%d: pre-existing row must read back unprotected (server_added default 0)", open)
		}
		if record.Title != "existing" || record.Count != 9 || record.Sync != 7 {
			t.Fatalf("Open #%d: record = %+v, want the pre-existing row intact", open, record)
		}
		if err := st.Close(); err != nil {
			t.Fatalf("Close #%d: %v", open, err)
		}
	}
}
