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
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

type authCacheEntry struct {
	passHash [32]byte
	user     User
	expires  time.Time
}

const authCacheTTL = 30 * time.Second

// argonSem は Argon2id (19MiB/回) の同時実行数を抑えて OOM DoS を防ぐセマフォや。
var argonSem = func() chan struct{} {
	n := runtime.NumCPU()
	if n < 1 {
		n = 1
	}
	if n > 4 {
		n = 4
	}
	return make(chan struct{}, n)
}()

var perUserTables = []string{
	"threads", "deleted_threads", "clients", "settings",
	"account_extra_groups", "sync_logs",
	"read_history", "post_history", "ng_rules",
}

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

func hashPasswordCtx(ctx context.Context, password string, salt []byte) ([]byte, error) {
	select {
	case argonSem <- struct{}{}:
		defer func() { <-argonSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return hashPassword(password, salt), nil
}

func (s *Store) invalidateAuthCache(username string) {
	s.authCacheMu.Lock()
	s.authCacheGen++
	delete(s.authCache, username)
	s.authCacheMu.Unlock()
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
	return s.createUser(ctx, username, password, isAdmin, true)
}

func (s *Store) createUser(ctx context.Context, username string, password string, isAdmin bool, purgeResidual bool) error {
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
	hash, err := hashPasswordCtx(ctx, password, salt)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	// 衝突チェックと INSERT は同じトランザクションでやるんや:
	// a-b と a_b を同時に作りに来ても、片方だけが通るようにやで。
	_, err = retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.createUserTx(ctx, username, hash, salt, admin, purgeResidual)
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
	s.invalidateAuthCache(username)
	return nil
}

func (s *Store) createUserTx(ctx context.Context, username string, hash, salt []byte, admin int64, purgeResidual bool) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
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
	if purgeResidual {
		// 削除直前の進行中リクエスト等が残した残留行があっても同名再作成
		// ユーザーへ引き継がへんよう、全ユーザーテーブルを事前掃除するで。
		// （BootstrapLegacyAdmin 時は既存の単一ユーザーデータを残すため false）
		for _, table := range perUserTables {
			if _, err := tx.ExecContext(ctx,
				fmt.Sprintf(`DELETE FROM %s WHERE username = ?`, table), username); err != nil {
				return fmt.Errorf("purge residual %s: %w", table, err)
			}
		}
	}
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
	passSum := sha256.Sum256([]byte(password))
	now := nowFunc()
	s.authCacheMu.Lock()
	if entry, ok := s.authCache[username]; ok && now.Before(entry.expires) {
		if subtle.ConstantTimeCompare(entry.passHash[:], passSum[:]) == 1 {
			s.authCacheMu.Unlock()
			return entry.user, true, nil
		}
	}
	gen := s.authCacheGen
	s.authCacheMu.Unlock()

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
		derived, derr := hashPasswordCtx(ctx, password, dummySalt)
		if derr != nil {
			return User{}, false, derr
		}
		_ = subtle.ConstantTimeCompare(derived, dummyHash)
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("verify user: %w", err)
	}
	derived, derr := hashPasswordCtx(ctx, password, salt)
	if derr != nil {
		return User{}, false, derr
	}
	if subtle.ConstantTimeCompare(derived, hash) != 1 {
		return User{}, false, nil
	}
	user.IsAdmin = isAdmin != 0
	s.authCacheMu.Lock()
	if s.authCacheGen == gen {
		if s.authCache == nil {
			s.authCache = make(map[string]authCacheEntry)
		}
		s.authCache[username] = authCacheEntry{
			passHash: passSum,
			user:     user,
			expires:  nowFunc().Add(authCacheTTL),
		}
	}
	s.authCacheMu.Unlock()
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
	hash, err := hashPasswordCtx(ctx, password, salt)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := s.execUserUpdate(ctx, `
		UPDATE users SET password_hash = ?, salt = ? WHERE username = ?
	`, hash, salt, username); err != nil {
		return err
	}
	s.invalidateAuthCache(username)
	return nil
}

// SetUserAdmin は管理者フラグを付け外しするんや。最後の管理者を
// 降格させることはできへん (ErrLastAdmin や)。
func (s *Store) SetUserAdmin(ctx context.Context, username string, isAdmin bool) error {
	if isAdmin {
		if err := s.execUserUpdate(ctx, `
			UPDATE users SET is_admin = 1 WHERE username = ?
		`, username); err != nil {
			return err
		}
		s.invalidateAuthCache(username)
		return nil
	}
	// 降格は条件付き UPDATE 1文でやるんや: 「最後の管理者か」の
	// 確認と更新を分けたら、並行降格で管理者ゼロにできてまう
	// からな (WishList 06 二周目レビュー指摘7)。
	// この分岐だけ execUserUpdate を通らへん直接 Exec やから、
	// ここで writeMu を取るんや（昇格パスは execUserUpdate 側が
	// 取る。両方で取ったら二重ロックになるからな）。
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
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
	s.invalidateAuthCache(username)
	return nil
}

// DeleteUser はユーザーを消すんや。そのユーザーのデータ
// (お気に入り・既読・ゴミ箱・設定・同期状態・ログ) も一緒に
// 消すで — 同名で作り直したときに他人のお気に入りを引き継いだら
// あかんからな。最後の管理者は消せへん (ErrLastAdmin や)。
// cookie jar ファイルは投稿モジュール側のもんやからここでは
// 触らへん (ファイルは残るけど、ユーザーがおらん以上使われへん)。
func (s *Store) DeleteUser(ctx context.Context, username string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.deleteUserTx(ctx, username)
	})
	if err == nil {
		s.invalidateAuthCache(username)
	}
	return err
}

func (s *Store) deleteUserTx(ctx context.Context, username string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete user tx: %w", err)
	}
	defer tx.Rollback()

	for _, table := range perUserTables {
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
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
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
		if err := s.createUser(ctx, username, password, true, false); err != nil {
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
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = retryOnLocked(ctx, func() (struct{}, error) {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return struct{}{}, fmt.Errorf("begin legacy settings tx: %w", err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO settings (username, key, value)
			SELECT ?, key, value FROM settings_legacy
		`, username); err != nil {
			return struct{}{}, fmt.Errorf("assign legacy settings: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE settings_legacy`); err != nil {
			return struct{}{}, fmt.Errorf("drop legacy settings: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return struct{}{}, fmt.Errorf("commit legacy settings: %w", err)
		}
		return struct{}{}, nil
	})
	return err
}

func isUniqueConstraintError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "constraint")
}
