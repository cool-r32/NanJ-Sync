package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// perUserTables はユーザー削除・同名再作成時の残存データ掃除対象となる
// ユーザー DB の全ユーザーデータテーブル一覧。DDL に username カラムを持つテーブルを
// 追加した場合はここにも必ず追加する (schema_guard_test.go で自動検査する)。
var perUserTables = []string{
	"threads", "deleted_threads", "clients", "settings",
	"account_extra_groups", "ng_rules", "sessions", "withdraw_tokens",
	"thread_replies", "sync_snapshots", "thread_next_links",
}

// perUserReadTables は日次読み込み DB 内で username カラムを持つテーブル一覧。
var perUserReadTables = []string{
	"read_history", "sync_logs",
}

// perUserPostTables は日次書き込み DB 内で username カラムを持つテーブル一覧。
var perUserPostTables = []string{
	"post_history",
}

type columnMigration struct {
	table      string
	column     string
	definition string
}

var columnMigrations = []columnMigration{
	{table: "clients", column: "sync_day", definition: "TEXT NOT NULL DEFAULT ''"},
	{table: "clients", column: "sync_count", definition: "INTEGER NOT NULL DEFAULT 0"},
	{table: "threads", column: "modified_sync", definition: "INTEGER NOT NULL DEFAULT 0"},
	// rt_value/pt_value はクライアントの rt/pt 属性をそのまま保持する。
	// 意図的に Nullable にしている: NULL は "never sent" を意味する。
	// ensureColumn はまず PRAGMA table_info を確認するため、既存の
	// データベースは ALTER TABLE 経由で列を追加し、新しい DB は
	// 重複の影響を受けない。
	{table: "threads", column: "rt_value", definition: "INTEGER"},
	{table: "threads", column: "pt_value", definition: "INTEGER"},
	// server_added はサーバー自身が登録したスレ向けの保護フラグ
	// (板ページからの追加とゴミ箱からの復元): 立っている間は、削除同期が
	// クライアントのリクエストにそのスレが無いことを削除と解釈しては
	// いけない。既存の行はデフォルト 0 (保護なし) で、フラグが存在する前に
	// 全部のスレが振る舞っていたのと同じ。
	{table: "threads", column: "server_added", definition: "INTEGER NOT NULL DEFAULT 0"},
	// folder は WebUI だけの仕分けフォルダ。
	{table: "threads", column: "folder", definition: "TEXT NOT NULL DEFAULT ''"},
	// archived は DAT落ちの印 (スレ一覧の表示フィルタ用)。
	{table: "threads", column: "archived", definition: "INTEGER NOT NULL DEFAULT 0"},
	// ゴミ箱 (deleted_threads) はスレのデータのコピーを保持する。
	// これにより管理 UI が何が消されたか表示でき、復元で元に
	// 戻せる。これらの列が存在する前に書かれた墓石はデフォルト
	// (空のタイトル、ゼロのカウンタ) で読み戻され、復元はできない —
	// 復元の元になるものが何もないためである。
	{table: "deleted_threads", column: "title", definition: "TEXT NOT NULL DEFAULT ''"},
	{table: "deleted_threads", column: "dir_name", definition: "TEXT NOT NULL DEFAULT ''"},
	{table: "deleted_threads", column: "read_value", definition: "INTEGER NOT NULL DEFAULT 0"},
	{table: "deleted_threads", column: "now_value", definition: "INTEGER NOT NULL DEFAULT 0"},
	{table: "deleted_threads", column: "count_value", definition: "INTEGER NOT NULL DEFAULT 0"},
	{table: "deleted_threads", column: "folder", definition: "TEXT NOT NULL DEFAULT ''"},
	{table: "deleted_threads", column: "archived", definition: "INTEGER NOT NULL DEFAULT 0"},
	// email は確認コードの送信先・本人確認専用（NULL 可）。
	// 既存ユーザーは NULL（メールアドレス未登録）で移行する。
	{table: "users", column: "email", definition: "TEXT"},
	// post_enabled は一般 DB ユーザーの書き込み解禁フラグ（既定 0＝不可）。
	{table: "users", column: "post_enabled", definition: "INTEGER NOT NULL DEFAULT 0"},
	// api_password_* は同期 API（Basic 認証）専用パスワードの Argon2id ハッシュ・ソルト・発行日時（未発行時は NULL）。
	{table: "users", column: "api_password_hash", definition: "BLOB"},
	{table: "users", column: "api_password_salt", definition: "BLOB"},
	{table: "users", column: "api_password_issued_at", definition: "TEXT"},
}

func (s *Store) migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS clients (
			username TEXT PRIMARY KEY,
			client_id INTEGER NOT NULL,
			sync_number INTEGER NOT NULL,
			sync_day TEXT NOT NULL DEFAULT '',
			sync_count INTEGER NOT NULL DEFAULT 0,
			last_sync_at TEXT NOT NULL
		);

		CREATE TABLE IF NOT EXISTS threads (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			dir_name TEXT NOT NULL,
			read_value INTEGER NOT NULL,
			now_value INTEGER NOT NULL,
			count_value INTEGER NOT NULL,
			modified_sync INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (username, url)
		);

		CREATE TABLE IF NOT EXISTS deleted_threads (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			deleted_sync INTEGER NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (username, url)
		);

		CREATE TABLE IF NOT EXISTS account_extra_groups (
			username TEXT PRIMARY KEY,
			xml TEXT NOT NULL
		);

		CREATE TABLE IF NOT EXISTS settings (
			username TEXT NOT NULL,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			PRIMARY KEY (username, key)
		);

		CREATE TABLE IF NOT EXISTS users (
			username TEXT PRIMARY KEY,
			password_hash BLOB NOT NULL,
			salt BLOB NOT NULL,
			is_admin INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			api_password_hash BLOB,
			api_password_salt BLOB,
			api_password_issued_at TEXT
		);

		-- NGルール (ユーザー別の NG ワード / ID / ネーム / ワッチョイ)。
		-- kind は 'word' | 'id' | 'name' | 'watchoi'、value は判定する値や。
		-- 同じ (username, kind, value) は1行だけ (重複登録は無視するで)。
		CREATE TABLE IF NOT EXISTS ng_rules (
			username TEXT NOT NULL,
			kind TEXT NOT NULL,
			value TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (username, kind, value)
		);

		-- WebUI セッション (トークン本体は置かず SHA-256 ハッシュのみ保存)
		CREATE TABLE IF NOT EXISTS sessions (
			token_hash TEXT PRIMARY KEY,
			username TEXT NOT NULL,
			created_at TEXT NOT NULL,
			expires_at TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS sessions_username
			ON sessions (username);

		-- メール確認コード (招待・パスワード再設定・メールアドレス変更の 3 用途共用)
		-- コード本体は置かず SHA-256 ハッシュのみ保存するで。
		CREATE TABLE IF NOT EXISTS email_codes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			email TEXT NOT NULL,
			username TEXT,
			code_hash TEXT NOT NULL,
			purpose TEXT NOT NULL,
			ip TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			verified_at TEXT,
			used_at TEXT
		);
		CREATE INDEX IF NOT EXISTS email_codes_email_purpose_created
			ON email_codes (email, purpose, created_at DESC);
		CREATE INDEX IF NOT EXISTS email_codes_ip_purpose_created
			ON email_codes (ip, purpose, created_at DESC);

		-- セルフ退会確認トークン (トークン本体は置かず SHA-256 ハッシュのみ保存)
		CREATE TABLE IF NOT EXISTS withdraw_tokens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			email TEXT NOT NULL,
			token_hash TEXT NOT NULL UNIQUE,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			used_at TEXT
		);
		CREATE INDEX IF NOT EXISTS withdraw_tokens_username
			ON withdraw_tokens (username, created_at DESC);

		-- 退会済みユーザー名の再取得防止予約 (個人情報は持たず人数上限にも数えない)
		CREATE TABLE IF NOT EXISTS withdrawn_users (
			username TEXT PRIMARY KEY,
			collision_key TEXT NOT NULL UNIQUE,
			withdrawn_at TEXT NOT NULL
		);

		-- 自分のレスへの返信検出結果（レス番号の昇順カンマ区切り文字列のみ保持）
		CREATE TABLE IF NOT EXISTS thread_replies (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			reply_res TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (username, url)
		);

		-- 同期・復元直前のお気に入り状態スナップショット（gzip 圧縮 JSON BLOB）
		CREATE TABLE IF NOT EXISTS sync_snapshots (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			reason TEXT NOT NULL,
			client_name TEXT NOT NULL DEFAULT '',
			client_version TEXT NOT NULL DEFAULT '',
			os TEXT NOT NULL DEFAULT '',
			sync_number INTEGER NOT NULL DEFAULT 0,
			thread_count INTEGER NOT NULL DEFAULT 0,
			deleted_count INTEGER NOT NULL DEFAULT 0,
			payload_sha256 TEXT NOT NULL,
			payload_gzip BLOB NOT NULL,
			payload_bytes INTEGER NOT NULL,
			created_at TEXT NOT NULL,
			created_ns INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS sync_snapshots_user_created
			ON sync_snapshots (username, created_ns DESC, id DESC);

		-- 次スレ検索・自動お気に入り登録の追跡状態
		CREATE TABLE IF NOT EXISTS thread_next_links (
			username TEXT NOT NULL,
			source_url TEXT NOT NULL,
			next_url TEXT NOT NULL DEFAULT '',
			resolved INTEGER NOT NULL DEFAULT 0,
			auto_added INTEGER NOT NULL DEFAULT 0,
			first_checked_at TEXT NOT NULL,
			last_checked_at TEXT NOT NULL,
			PRIMARY KEY (username, source_url)
		);
		CREATE INDEX IF NOT EXISTS thread_next_links_user_next
			ON thread_next_links (username, next_url) WHERE next_url <> '';
	`)
	if err != nil {
		return fmt.Errorf("migrate sqlite: %w", err)
	}

	for _, m := range columnMigrations {
		if err := ensureColumn(ctx, s.db, m.table, m.column, m.definition); err != nil {
			return err
		}
	}

	// users.email の部分一意インデックス（NULL を除き 1 メール 1 アカウント）。
	// 既存 DB では上の columnMigrations で email 列を足した後に作る。
	if _, err := s.db.ExecContext(ctx, `
		CREATE UNIQUE INDEX IF NOT EXISTS users_email_unique
			ON users(email) WHERE email IS NOT NULL
	`); err != nil {
		return fmt.Errorf("create users email unique index: %w", err)
	}

	// WishList 06: 設定はユーザー別。複数ユーザー対応前の
	// settings は (key, value) で全体に1つしかなかったため、
	// 旧形式を検出したら settings_legacy へ退避して新しい
	// (username, key, value) を作る。退避した行の割り当て先は
	// ここでは決められない (現在のユーザーは環境変数側にあるため):
	// BootstrapLegacyAdmin が最初の管理者へ割り当てて後片付けする。
	// 冪等: 新形式なら何もしない。
	if err := s.migrateSettingsToPerUser(ctx); err != nil {
		return err
	}
	if err := s.migrateLegacySplitTables(ctx); err != nil {
		return err
	}
	return nil
}

// migrateSettingsToPerUser は旧形式 settings (key 主キー) を
// settings_legacy へ退避して新形式を作る。既に新形式
// なら何もしない。settings_legacy が既にある場合
// (退避後に割り当て前に落ちた等) はそれを残して新形式の
// 存在だけ保証する。
func (s *Store) migrateSettingsToPerUser(ctx context.Context) error {
	hasUsername, err := tableHasColumn(ctx, s.db, "settings", "username")
	if err != nil {
		return err
	}
	if hasUsername {
		return nil
	}
	legacyExists, err := tableExists(ctx, s.db, "settings_legacy")
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin settings migration: %w", err)
	}
	defer tx.Rollback()
	if legacyExists {
		// 退避済みレガシーと旧形式が両方ある異常系: 旧形式の
		// 行をレガシーへ寄せて (先勝ち) から旧形式を落とす。
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO settings_legacy (key, value) SELECT key, value FROM settings`); err != nil {
			return fmt.Errorf("merge legacy settings: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE settings`); err != nil {
			return fmt.Errorf("drop old settings: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE settings RENAME TO settings_legacy`); err != nil {
			return fmt.Errorf("rename old settings: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE settings (
			username TEXT NOT NULL,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			PRIMARY KEY (username, key)
		)`); err != nil {
		return fmt.Errorf("create per-user settings: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit settings migration: %w", err)
	}
	return nil
}

func tableExists(ctx context.Context, db *sql.DB, table string) (bool, error) {
	var name string
	err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check table %s: %w", table, err)
	}
	return true, nil
}

func tableHasColumn(ctx context.Context, db *sql.DB, table string, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return false, fmt.Errorf("query table info for %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name string
		var columnType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return false, fmt.Errorf("scan table info for %s: %w", table, err)
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate table info for %s: %w", table, err)
	}
	return false, nil
}

func ensureColumn(ctx context.Context, db *sql.DB, table string, column string, definition string) error {
	exists, err := tableHasColumn(ctx, db, table, column)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, definition)); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}
