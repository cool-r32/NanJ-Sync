package store

// WishList 06: 複数ユーザー対応のユーザー管理や。
//
// ユーザーは users テーブルに住む: 管理者ユーザー (is_admin) は
// 通常ユーザーの権限に加えてユーザー管理ができて、通常ユーザーは
// ユーザー管理ができへん。パスワードは Argon2id でハッシュ化して
// 保存するんや (平文は絶対置かへん)。最初の管理者は現在の
// ユーザー (環境変数 MONASYNC_USER) を移行時に取り込むんやで
// (BootstrapLegacyAdmin)。環境変数の組自体はフォールバックとして
// 残るけど、それは認証側 (pkg/app) の話や — ここは DB 側だけや。
//
// UPLIFT・どんぐりの資格情報はここには置かへん: あれは環境変数
// 接尾辞方式で、設定 DB にも設定画面にも届いたらあかんのやで。

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// Argon2id のパラメータや (OWASP 推奨値やで): メモリ 19MiB、
// 反復 2 回、並列 1。ログインのたびに走るけど、同期も閲覧も
// 高頻度やあらへんからこの重さでええんや。
const (
	argonTime    = 2
	argonMemory  = 19 * 1024 // KiB 単位で 19MiB や
	argonThreads = 1
	argonKeyLen  = 32
	argonSaltLen = 16
)

// usernamePattern はユーザー名の文字種制限や。ユーザー名は
// cookie jar のファイル名 (post_cookies_<username>.json) と
// 環境変数接尾辞 (UPLIFT_EMAIL_<USERNAME>) に使うから、
// パストラバーサルや環境変数名として使えん文字は最初から
// 弾くんやで。先頭は英数字、以降は英数字と _ - 、最大 32 文字や。
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// ValidUsername はユーザー名として使える形かどうかを返すんや。
// ユーザー作成時 (管理画面) と環境変数パース時の両方で使うで。
func ValidUsername(username string) bool {
	return usernamePattern.MatchString(username)
}

var (
	// ErrUserExists は同名ユーザーが既におるときのエラーや。
	ErrUserExists = errors.New("user already exists")
	// ErrUserNotFound は対象ユーザーがおらんときのエラーや。
	ErrUserNotFound = errors.New("user not found")
	// ErrInvalidUsername はユーザー名の形があかんときのエラーや。
	ErrInvalidUsername = errors.New("invalid username")
	// ErrLastAdmin は最後の管理者を消したり降格したりしようと
	// したときのエラーや。管理者がゼロになったらユーザー管理が
	// 二度とできへんようになるからな (環境変数フォールバックは
	// あるけど、それに頼る形にはせえへんのや)。
	ErrLastAdmin = errors.New("cannot remove the last admin")
	// ErrUsernameCollision は、正規化 (大文字化 + "-"→"_") したら
	// 既存ユーザーとぶつかるユーザー名のエラーや。環境変数接尾辞
	// (UPLIFT_EMAIL_<USERNAME>) と cookie jar ファイル名
	// (大文字小文字を区別せん FS) の両方で衝突する組は作らせへん
	// のや — 後から作った方が先住者の資格で投稿できてまうからな
	// (WishList 06 二周目レビュー指摘2)。
	ErrUsernameCollision = errors.New("username collides with an existing user after normalization")
)

// UsernameCollisionKey はユーザー名を衝突判定用に正規化するんや:
// 大文字化して "-" を "_" に替える。config.EnvSuffix と同じ
// 落とし方やで (接尾辞が同じになる組 = 衝突や)。
func UsernameCollisionKey(username string) string {
	return strings.ReplaceAll(strings.ToUpper(username), "-", "_")
}

// User は users テーブルの1行や。パスワードハッシュとソルトは
// 外へ出さへん — 認証は VerifyUserPassword の中だけで完結するで。
type User struct {
	Username  string
	IsAdmin   bool
	CreatedAt string
}

func hashPassword(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
}

func newSalt() ([]byte, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	return salt, nil
}

// dummySalt / dummyHash は存在せんユーザーへの認証試行でも
// Argon2id を1回走らせるための固定値や。ユーザーの有無で
// 応答時間が変わったら、存在するユーザー名を列挙できてまう
// からな。値は秘密やあらへん (ダミーのパスワードのハッシュや)。
var (
	dummySalt = []byte("nanjsync-dummy-s")
	dummyHash = hashPassword("nanjsync-dummy-password", dummySalt)
)

// CreateUser は新しいユーザーを作るんや。パスワードは
// Argon2id でハッシュ化して、ユーザーごとのランダムソルトと
// 一緒に保存するで。
func (s *Store) CreateUser(ctx context.Context, username string, password string, isAdmin bool) error {
	if !ValidUsername(username) {
		return ErrInvalidUsername
	}
	if password == "" {
		return fmt.Errorf("password is required")
	}
	salt, err := newSalt()
	if err != nil {
		return err
	}
	admin := int64(0)
	if isAdmin {
		admin = 1
	}
	// 衝突チェックと INSERT は同じトランザクションでやるんや:
	// a-b と a_b を同時に作りに来ても、片方だけが通るようにやで。
	_, err = retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.createUserTx(ctx, username, hashPassword(password, salt), salt, admin)
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return ErrUserExists
		}
		if errors.Is(err, ErrUserExists) || errors.Is(err, ErrUsernameCollision) {
			return err
		}
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

func (s *Store) createUserTx(ctx context.Context, username string, hash, salt []byte, admin int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT username FROM users`)
	if err != nil {
		return err
	}
	key := UsernameCollisionKey(username)
	for rows.Next() {
		var existing string
		if err := rows.Scan(&existing); err != nil {
			rows.Close()
			return err
		}
		if existing == username {
			rows.Close()
			return ErrUserExists
		}
		if UsernameCollisionKey(existing) == key {
			rows.Close()
			return ErrUsernameCollision
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users (username, password_hash, salt, is_admin, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, username, hash, salt, admin, nowFunc().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

// GetUser はユーザーを1人返すんや、おらんかったら found=false や。
func (s *Store) GetUser(ctx context.Context, username string) (User, bool, error) {
	var user User
	var isAdmin int64
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, is_admin, created_at FROM users WHERE username = ?
		`, username).Scan(&user.Username, &isAdmin, &user.CreatedAt)
	})
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("get user: %w", err)
	}
	user.IsAdmin = isAdmin != 0
	return user, true, nil
}

// ListUsers は全ユーザーを名前順で返すんや (管理画面用や)。
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT username, is_admin, created_at FROM users ORDER BY username
		`)
	})
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	users := make([]User, 0)
	for rows.Next() {
		var user User
		var isAdmin int64
		if err := rows.Scan(&user.Username, &isAdmin, &user.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		user.IsAdmin = isAdmin != 0
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users: %w", err)
	}
	return users, nil
}

// VerifyUserPassword は DB ユーザーのパスワードを照合するんや。
// 合っとったらそのユーザー (管理者かどうか含む) を返すで。
// ユーザーがおらん場合もダミーの Argon2id を走らせて、応答
// 時間からユーザーの有無が分からんようにするんや。
func (s *Store) VerifyUserPassword(ctx context.Context, username string, password string) (User, bool, error) {
	var user User
	var isAdmin int64
	var hash, salt []byte
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, password_hash, salt, is_admin, created_at FROM users WHERE username = ?
		`, username).Scan(&user.Username, &hash, &salt, &isAdmin, &user.CreatedAt)
	})
	if err == sql.ErrNoRows {
		// 時間を揃えるためのダミー照合や。結果は捨てるで。
		_ = subtle.ConstantTimeCompare(hashPassword(password, dummySalt), dummyHash)
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("verify user: %w", err)
	}
	if subtle.ConstantTimeCompare(hashPassword(password, salt), hash) != 1 {
		return User{}, false, nil
	}
	user.IsAdmin = isAdmin != 0
	return user, true, nil
}

// SetUserPassword はユーザーのパスワードを変えるんや。ソルトも
// 新しく振り直すで。
func (s *Store) SetUserPassword(ctx context.Context, username string, password string) error {
	if password == "" {
		return fmt.Errorf("password is required")
	}
	salt, err := newSalt()
	if err != nil {
		return err
	}
	return s.execUserUpdate(ctx, `
		UPDATE users SET password_hash = ?, salt = ? WHERE username = ?
	`, hashPassword(password, salt), salt, username)
}

// SetUserAdmin は管理者フラグを付け外しするんや。最後の管理者を
// 降格させることはできへん (ErrLastAdmin や)。
func (s *Store) SetUserAdmin(ctx context.Context, username string, isAdmin bool) error {
	if isAdmin {
		return s.execUserUpdate(ctx, `
			UPDATE users SET is_admin = 1 WHERE username = ?
		`, username)
	}
	// 降格は条件付き UPDATE 1文でやるんや: 「最後の管理者か」の
	// 確認と更新を分けたら、並行降格で管理者ゼロにできてまう
	// からな (WishList 06 二周目レビュー指摘7)。
	var affected int64
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, func() error {
			result, err := s.db.ExecContext(ctx, `
				UPDATE users SET is_admin = 0
				WHERE username = ?
				  AND (is_admin = 0 OR (SELECT COUNT(*) FROM users WHERE is_admin != 0) > 1)
			`, username)
			if err != nil {
				return err
			}
			affected, err = result.RowsAffected()
			return err
		}()
	})
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if affected == 0 {
		if _, found, ferr := s.GetUser(ctx, username); ferr != nil {
			return ferr
		} else if !found {
			return ErrUserNotFound
		}
		return ErrLastAdmin
	}
	return nil
}

// DeleteUser はユーザーを消すんや。そのユーザーのデータ
// (お気に入り・既読・ゴミ箱・設定・同期状態・ログ) も一緒に
// 消すで — 同名で作り直したときに他人のお気に入りを引き継いだら
// あかんからな。最後の管理者は消せへん (ErrLastAdmin や)。
// cookie jar ファイルは投稿モジュール側のもんやからここでは
// 触らへん (ファイルは残るけど、ユーザーがおらん以上使われへん)。
func (s *Store) DeleteUser(ctx context.Context, username string) error {
	tx, err := retryOnLocked(ctx, func() (*sql.Tx, error) {
		return s.db.BeginTx(ctx, nil)
	})
	if err != nil {
		return fmt.Errorf("begin delete user tx: %w", err)
	}
	defer tx.Rollback()

	for _, table := range []string{
		"threads", "deleted_threads", "clients", "settings",
		"account_extra_groups", "sync_logs",
	} {
		if _, err := tx.ExecContext(ctx,
			fmt.Sprintf(`DELETE FROM %s WHERE username = ?`, table), username); err != nil {
			return fmt.Errorf("delete user data from %s: %w", table, err)
		}
	}
	// 最後の管理者は消せへん。条件を DELETE 文自体に入れて
	// 原子的にするんや (並行削除・降格との競合対策やで)。
	// 条件で弾かれたらトランザクションごと巻き戻るから、
	// 先に消したデータも戻るで。
	result, err := tx.ExecContext(ctx, `
		DELETE FROM users
		WHERE username = ?
		  AND (is_admin = 0 OR (SELECT COUNT(*) FROM users WHERE is_admin != 0) > 1)
	`, username)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete user rows: %w", err)
	}
	if affected == 0 {
		// 巻き戻してから理由を分けるんや: おらんのか、最後の
		// 管理者なんかやで。
		_ = tx.Rollback()
		if _, found, ferr := s.GetUser(ctx, username); ferr != nil {
			return ferr
		} else if !found {
			return ErrUserNotFound
		}
		return ErrLastAdmin
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete user: %w", err)
	}
	return nil
}

func (s *Store) execUserUpdate(ctx context.Context, query string, args ...any) error {
	var affected int64
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, func() error {
			result, err := s.db.ExecContext(ctx, query, args...)
			if err != nil {
				return err
			}
			affected, err = result.RowsAffected()
			return err
		}()
	})
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	return nil
}

// BootstrapLegacyAdmin は移行の仕上げや: 現在のユーザー
// (環境変数 MONASYNC_USER / MONASYNC_PASSWORD) を最初の
// 管理者として users テーブルへ取り込んで、退避されとった
// 旧形式設定 (settings_legacy) をそのユーザーへ割り当てるんや。
//
// 冪等やで: ユーザーが既におったらパスワードも管理者フラグも
// 触らへん (管理画面で変えたパスワードを起動のたびに環境変数で
// 上書きしたらあかんからな)。ただし管理者が一人もおらん状態で
// 既存ユーザーがおる場合は、そのユーザーを管理者へ昇格させる —
// 移行直後の「管理者ゼロ」を防ぐためや。settings_legacy が
// 無かったら設定の割り当てはせえへん。割り当ては先勝ちや:
// 新形式に既に同じキーがあったらそっちを残すで。
func (s *Store) BootstrapLegacyAdmin(ctx context.Context, username string, password string) error {
	if !ValidUsername(username) {
		return ErrInvalidUsername
	}
	user, found, err := s.GetUser(ctx, username)
	if err != nil {
		return err
	}
	if !found {
		if err := s.CreateUser(ctx, username, password, true); err != nil {
			return fmt.Errorf("bootstrap legacy admin: %w", err)
		}
	} else if !user.IsAdmin {
		var admins int64
		_, err := retryOnLocked(ctx, func() (struct{}, error) {
			return struct{}{}, s.db.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM users WHERE is_admin != 0`).Scan(&admins)
		})
		if err != nil {
			return fmt.Errorf("count admins: %w", err)
		}
		if admins == 0 {
			if err := s.SetUserAdmin(ctx, username, true); err != nil {
				return fmt.Errorf("promote legacy admin: %w", err)
			}
		}
	}

	// 修正前に作られた衝突ペア (a-b と a_b 等) が残っとったら
	// 警告だけ出すんや: 起動を止めたら復旧手段まで塞いでまう
	// からな。片方を消すか作り直すかは運用側の判断やで。
	if users, lerr := s.ListUsers(ctx); lerr == nil {
		seen := make(map[string]string, len(users))
		for _, u := range users {
			key := UsernameCollisionKey(u.Username)
			if other, dup := seen[key]; dup {
				log.Printf("警告や: ユーザー %q と %q は環境変数接尾辞と cookie jar 名が衝突しとるで。片方を削除して作り直してや", other, u.Username)
			}
			seen[key] = u.Username
		}
	}

	legacyExists, err := tableExists(ctx, s.db, "settings_legacy")
	if err != nil {
		return err
	}
	if !legacyExists {
		return nil
	}
	tx, err := retryOnLocked(ctx, func() (*sql.Tx, error) {
		return s.db.BeginTx(ctx, nil)
	})
	if err != nil {
		return fmt.Errorf("begin legacy settings tx: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO settings (username, key, value)
		SELECT ?, key, value FROM settings_legacy
	`, username); err != nil {
		return fmt.Errorf("assign legacy settings: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE settings_legacy`); err != nil {
		return fmt.Errorf("drop legacy settings: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit legacy settings: %w", err)
	}
	return nil
}

func isUniqueConstraintError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "constraint")
}
