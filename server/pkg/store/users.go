package store

// WishList 06: 複数ユーザー対応のユーザー管理。
//
// ユーザーは users テーブルに格納される。管理者ユーザー (is_admin) は
// 通常ユーザーの権限に加えてユーザー管理ができ、通常ユーザーは
// ユーザー管理ができない。パスワードは Argon2id でハッシュ化して
// 保存する (平文は絶対に置かない)。最初の管理者は現在の
// ユーザー (環境変数 MONASYNC_USER) を移行時に取り込む
// (BootstrapLegacyAdmin)。環境変数の組自体はフォールバックとして
// 残るが、それは認証側 (pkg/app) の話 — ここは DB 側のみ。
//
// UPLIFT・どんぐりの資格情報はここには置かない。それらは環境変数
// 接尾辞方式で、設定 DB にも設定画面にも届いてはならない。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"log"
	"net/mail"
	"runtime"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dbopen"
	"golang.org/x/crypto/argon2"
)

type authPurpose uint8

const (
	authPurposeLogin authPurpose = iota + 1
	authPurposeSyncAPI
)

type authCacheKey struct {
	username string
	purpose  authPurpose
}

type authCacheEntry struct {
	passHash [32]byte
	user     User
	expires  time.Time
}

const (
	authCacheTTL            = 30 * time.Second
	apiPasswordTokenBytes   = 20
	apiPasswordTokenEncoded = 32
)

var apiPasswordBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// argonSem は Argon2id (19MiB/回) の同時実行数を抑えて OOM DoS を防ぐセマフォ。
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

// Argon2id のパラメータ (OWASP 推奨値): メモリ 19MiB、
// 反復 2 回、並列 1。ログインのたびに走るが、同期も閲覧も
// 高頻度ではないためこの重さで問題ない。
const (
	argonTime    = 2
	argonMemory  = 19 * 1024 // KiB 単位で 19MiB
	argonThreads = 1
	argonKeyLen  = 32
	argonSaltLen = 16
)

// ValidUsername はユーザー名として使える形かどうかを返す。
// 単一定義の config.ValidUsername へ委譲する。
func ValidUsername(username string) bool {
	return config.ValidUsername(username)
}

// MaxRegisteredUsers は DB に登録できる一般ユーザー数の上限。
// .env の管理者アカウントと退会済みユーザー名予約は数えない。
const MaxRegisteredUsers = 10

// UnlockedUserDailyPostLimit は書き込み解禁された一般 DB ユーザーの 1 日あたり書き込み上限。
const UnlockedUserDailyPostLimit = 10

var (
	// ErrUserExists は同名ユーザーが既に存在するときのエラー。
	ErrUserExists = errors.New("user already exists")
	// ErrUserNotFound は対象ユーザーが存在しないときのエラー。
	ErrUserNotFound = errors.New("user not found")
	// ErrInvalidUsername はユーザー名の形式が不正なときのエラー。
	ErrInvalidUsername = errors.New("invalid username")
	// ErrLastAdmin は最後の管理者を削除または降格しようと
	// したときのエラー。管理者がゼロになるとユーザー管理が
	// 二度とできなくなるため (環境変数フォールバックは
	// あるが、それに頼る形にはしない)。
	ErrLastAdmin = errors.New("cannot remove the last admin")
	// errDeleteUserNoRows は条件付き DELETE が 0 行だった印。
	// withWriteTx の外（writeMu 解放後）で GetUser して理由を分ける。
	errDeleteUserNoRows = errors.New("delete user affected 0 rows")
	// ErrUsernameCollision は、正規化 (大文字化 + "-"→"_") すると
	// 既存ユーザーと衝突するユーザー名のエラー。環境変数接尾辞
	// (UPLIFT_EMAIL_<USERNAME>) と cookie jar ファイル名
	// (大文字小文字を区別しない FS) の両方で衝突する組は作らせない —
	// 後から作った方が先住者の資格で投稿できてしまうため
	// (WishList 06 二周目レビュー指摘2)。
	ErrUsernameCollision = errors.New("username collides with an existing user after normalization")
	// ErrUsernameWithdrawn は退会済みユーザー名（または正規化衝突名）で再登録しようとしたときのエラー。
	ErrUsernameWithdrawn = errors.New("username was withdrawn and is reserved")
	// ErrUserLimitReached は登録ユーザー数の上限到達エラー。
	ErrUserLimitReached = errors.New("registered user limit reached")
	// ErrInvalidEmail はメールアドレスの形式が不正なときのエラー。
	ErrInvalidEmail = errors.New("invalid email address")
	// ErrEmailExists はそのメールアドレスが既に別ユーザーへ登録済みのエラー。
	ErrEmailExists = errors.New("email already exists")
	// ErrAPIPasswordAlreadyIssued は既に API パスワード発行済みのときに初回発行を拒否するエラー。
	ErrAPIPasswordAlreadyIssued = errors.New("api password already issued")
)

// NormalizeEmail はメールアドレスの前後空白を落として小文字化し、
// CR/LF の混入や net/mail の構文違反を弾く。表示名付き
// ("Name <a@example.com>") や山括弧付きは受け付けない。
func NormalizeEmail(raw string) (string, error) {
	if strings.ContainsAny(raw, "\r\n") {
		return "", ErrInvalidEmail
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 254 {
		return "", ErrInvalidEmail
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Name != "" || addr.Address != trimmed {
		return "", ErrInvalidEmail
	}
	if strings.ContainsAny(addr.Address, " \t\r\n") {
		return "", ErrInvalidEmail
	}
	at := strings.LastIndexByte(addr.Address, '@')
	if at <= 0 || at == len(addr.Address)-1 {
		return "", ErrInvalidEmail
	}
	return strings.ToLower(addr.Address), nil
}

// UsernameCollisionKey はユーザー名を衝突判定用に正規化する。
// 単一定義の config.EnvSuffix へ委譲する。
func UsernameCollisionKey(username string) string {
	return config.EnvSuffix(username)
}

// User は users テーブルの 1 行。パスワードハッシュとソルトは
// 外へ出さない — 認証は VerifyUserPassword の中だけで完結する。
type User struct {
	Username            string
	Email               string
	IsAdmin             bool
	PostEnabled         bool
	CreatedAt           string
	HasAPIPassword      bool
	APIPasswordIssuedAt string
}

func populateAPIPasswordMeta(u *User, apiHash, apiSalt []byte, issuedAt sql.NullString) {
	if len(apiHash) > 0 && len(apiSalt) > 0 {
		u.HasAPIPassword = true
		u.APIPasswordIssuedAt = issuedAt.String
		return
	}
	u.HasAPIPassword = false
	u.APIPasswordIssuedAt = ""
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
	delete(s.authCache, authCacheKey{username: username, purpose: authPurposeLogin})
	delete(s.authCache, authCacheKey{username: username, purpose: authPurposeSyncAPI})
	s.authCacheMu.Unlock()
}

func newSalt() ([]byte, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	return salt, nil
}

// dummySalt / dummyHash は存在しないユーザーへの認証試行でも
// Argon2id を 1 回走らせるための固定値。ユーザーの有無で
// 応答時間が変わると、存在するユーザー名を列挙できてしまう
// ためである。値は秘密ではない (ダミーのパスワードのハッシュ)。
var (
	dummySalt = []byte("nanjsync-dummy-s")
	dummyHash = hashPassword("nanjsync-dummy-password", dummySalt)
)

// IsUsernameWithdrawn は指定ユーザー名（または正規化衝突名）が退会済み予約にあるか返す。
func (s *Store) IsUsernameWithdrawn(ctx context.Context, username string) (bool, error) {
	key := UsernameCollisionKey(username)
	var dummy int
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT 1 FROM withdrawn_users WHERE collision_key = ? LIMIT 1
		`, key).Scan(&dummy)
	})
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check withdrawn username: %w", err)
	}
	return true, nil
}

// CountRegisteredUsers は users テーブルの一般 DB ユーザー数を返す。
// isEnvCollision が true を返す行（.env 管理者と重複する残置行）は除外する。
func (s *Store) CountRegisteredUsers(ctx context.Context, isEnvCollision func(string) bool) (int, error) {
	users, err := s.ListUsers(ctx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, u := range users {
		if isEnvCollision != nil && isEnvCollision(u.Username) {
			continue
		}
		count++
	}
	return count, nil
}

// CreateUser は新しいユーザーを作成する。パスワードは
// Argon2id でハッシュ化して、ユーザーごとのランダムソルトと
// 一緒に保存する。
func (s *Store) CreateUser(ctx context.Context, username string, password string, isAdmin bool) error {
	return s.createUser(ctx, username, password, isAdmin, sql.NullString{}, true, 0, nil)
}

// CreateUserWithLimit は登録ユーザー上限を同一トランザクション内で検査してユーザーを作成する。
// maxUsers <= 0 のときは上限検査を行わない。
func (s *Store) CreateUserWithLimit(ctx context.Context, username string, password string, isAdmin bool, maxUsers int, isEnvCollision func(string) bool) error {
	return s.createUser(ctx, username, password, isAdmin, sql.NullString{}, true, maxUsers, isEnvCollision)
}

// CreateUserWithEmail はメールアドレス付きの一般ユーザーを作成する（サインアップ用）。
func (s *Store) CreateUserWithEmail(ctx context.Context, username string, password string, email string) error {
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	return s.createUser(ctx, username, password, false, sql.NullString{String: normEmail, Valid: true}, true, 0, nil)
}

func (s *Store) createUser(ctx context.Context, username string, password string, isAdmin bool, email sql.NullString, purgeResidual bool, maxUsers int, isEnvCollision func(string) bool) error {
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
	admin := boolToInt64(isAdmin)
	hash, err := hashPasswordCtx(ctx, password, salt)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	// 衝突チェック・上限検査・INSERT は同じトランザクションで行う:
	// a-b と a_b を同時に作りに来ても、また 10 人目の枠を同時に奪い合っても、
	// 片方だけが通るようにする。
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if err := s.createUserRowTx(ctx, tx, username, hash, salt, admin, email, purgeResidual, maxUsers, isEnvCollision); err != nil {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		if errors.Is(err, ErrUserExists) || errors.Is(err, ErrUsernameCollision) ||
			errors.Is(err, ErrUsernameWithdrawn) || errors.Is(err, ErrUserLimitReached) ||
			errors.Is(err, ErrEmailExists) {
			return err
		}
		if isUniqueConstraintError(err) {
			return ErrUserExists
		}
		return fmt.Errorf("create user: %w", err)
	}
	s.invalidateAuthCache(username)
	return nil
}

func (s *Store) createUserRowTx(ctx context.Context, tx *sql.Tx, username string, hash, salt []byte, admin int64, email sql.NullString, purgeResidual bool, maxUsers int, isEnvCollision func(string) bool) error {
	key := UsernameCollisionKey(username)
	var withdrawn int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM withdrawn_users WHERE collision_key = ? LIMIT 1`, key).Scan(&withdrawn); err == nil {
		return ErrUsernameWithdrawn
	} else if err != sql.ErrNoRows {
		return fmt.Errorf("check withdrawn user: %w", err)
	}

	rows, err := tx.QueryContext(ctx, `SELECT username FROM users`)
	if err != nil {
		return err
	}
	count := 0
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
		if isEnvCollision == nil || !isEnvCollision(existing) {
			count++
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if maxUsers > 0 && count >= maxUsers {
		return ErrUserLimitReached
	}
	if email.Valid {
		var dummy int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE email = ? LIMIT 1`, email.String).Scan(&dummy)
		if err == nil {
			return ErrEmailExists
		}
		if err != sql.ErrNoRows {
			return err
		}
	}
	if purgeResidual {
		// 削除直前の進行中リクエスト等が残した残留行があっても同名再作成
		// ユーザーへ引き継がないよう、全ユーザーテーブルを事前掃除する。
		// 退会済みユーザー名は上の withdrawn_users 検査で弾かれているため、
		// 保持中の日次ログがここで消されることはない。
		for _, table := range perUserTables {
			if _, err := tx.ExecContext(ctx,
				fmt.Sprintf(`DELETE FROM %s WHERE username = ?`, table), username); err != nil {
				return fmt.Errorf("purge residual %s: %w", table, err)
			}
		}
		if err := s.readPool.purgeUser(ctx, username, perUserReadTables); err != nil {
			return fmt.Errorf("purge residual read history: %w", err)
		}
		if err := s.postPool.purgeUser(ctx, username, perUserPostTables); err != nil {
			return fmt.Errorf("purge residual post history: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users (username, password_hash, salt, is_admin, created_at, email)
		VALUES (?, ?, ?, ?, ?, ?)
	`, username, hash, salt, admin, nowFunc().UTC().Format(time.RFC3339Nano), email); err != nil {
		return err
	}
	return nil
}

// GetUser はユーザーを 1 人返す。存在しなければ found=false。
func (s *Store) GetUser(ctx context.Context, username string) (User, bool, error) {
	var user User
	var isAdmin int64
	var postEnabled int64
	var email sql.NullString
	var apiHash, apiSalt []byte
	var apiIssuedAt sql.NullString
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, is_admin, post_enabled, created_at, email,
			       api_password_hash, api_password_salt, api_password_issued_at
			FROM users WHERE username = ?
		`, username).Scan(&user.Username, &isAdmin, &postEnabled, &user.CreatedAt, &email, &apiHash, &apiSalt, &apiIssuedAt)
	})
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("get user: %w", err)
	}
	user.IsAdmin = isAdmin != 0
	user.PostEnabled = postEnabled != 0
	user.Email = email.String
	populateAPIPasswordMeta(&user, apiHash, apiSalt, apiIssuedAt)
	return user, true, nil
}

// GetUserByEmail はメールアドレスからユーザーを引く。存在しなければ found=false。
func (s *Store) GetUserByEmail(ctx context.Context, email string) (User, bool, error) {
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return User{}, false, nil
	}
	var user User
	var isAdmin int64
	var postEnabled int64
	var storedEmail sql.NullString
	var apiHash, apiSalt []byte
	var apiIssuedAt sql.NullString
	_, err = retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, is_admin, post_enabled, created_at, email,
			       api_password_hash, api_password_salt, api_password_issued_at
			FROM users WHERE email = ?
		`, normEmail).Scan(&user.Username, &isAdmin, &postEnabled, &user.CreatedAt, &storedEmail, &apiHash, &apiSalt, &apiIssuedAt)
	})
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("get user by email: %w", err)
	}
	user.IsAdmin = isAdmin != 0
	user.PostEnabled = postEnabled != 0
	user.Email = storedEmail.String
	populateAPIPasswordMeta(&user, apiHash, apiSalt, apiIssuedAt)
	return user, true, nil
}

// SetUserPostEnabled は一般 DB ユーザーの書き込み解禁フラグを更新する。
// 更新後は認証キャッシュを破棄して即時反映させる。
func (s *Store) SetUserPostEnabled(ctx context.Context, username string, enabled bool) error {
	if err := s.execUserUpdate(ctx, `
		UPDATE users SET post_enabled = ? WHERE username = ?
	`, boolToInt64(enabled), username); err != nil {
		return err
	}
	s.invalidateAuthCache(username)
	return nil
}

// SetUserEmail はユーザーのメールアドレスを書き換える。
// セッションには触れない（ログインし直し不要）。
func (s *Store) SetUserEmail(ctx context.Context, username string, email string) error {
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if err := s.setUserEmailTx(ctx, tx, username, normEmail); err != nil {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		return err
	}
	s.invalidateAuthCache(username)
	return nil
}

func (s *Store) setUserEmailTx(ctx context.Context, tx *sql.Tx, username, normEmail string) error {
	var existingUser string
	err := tx.QueryRowContext(ctx, `SELECT username FROM users WHERE email = ?`, normEmail).Scan(&existingUser)
	if err == nil && existingUser != username {
		return ErrEmailExists
	}
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("check email uniqueness: %w", err)
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE users SET email = ? WHERE username = ?
	`, normEmail, username)
	if err != nil {
		if isUniqueConstraintError(err) {
			return ErrEmailExists
		}
		return fmt.Errorf("update user email: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update user email rows: %w", err)
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	// メールアドレス変更前に旧アドレス宛てで発行された退会確認トークンは失効させる。
	invalidatedAt := nowFunc().UTC().Add(-time.Second).Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `
		UPDATE withdraw_tokens SET expires_at = ?
		WHERE username = ? AND used_at IS NULL
	`, invalidatedAt, username); err != nil {
		return fmt.Errorf("invalidate withdraw tokens on email change: %w", err)
	}
	return nil
}

// ListUsers は全ユーザーを名前順で返す (管理画面用)。
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT username, is_admin, post_enabled, created_at, email,
			       api_password_hash, api_password_salt, api_password_issued_at
			FROM users ORDER BY username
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
		var postEnabled int64
		var email sql.NullString
		var apiHash, apiSalt []byte
		var apiIssuedAt sql.NullString
		if err := rows.Scan(&user.Username, &isAdmin, &postEnabled, &user.CreatedAt, &email, &apiHash, &apiSalt, &apiIssuedAt); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		user.IsAdmin = isAdmin != 0
		user.PostEnabled = postEnabled != 0
		user.Email = email.String
		populateAPIPasswordMeta(&user, apiHash, apiSalt, apiIssuedAt)
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users: %w", err)
	}
	return users, nil
}

// VerifyUserPassword は DB ユーザーのログイン用パスワードを照合する。
// API パスワードが発行済みでもここでは受け付けない。
// 一致したらそのユーザー (管理者かどうかを含む) を返す。
// ユーザーが存在しない場合もダミーの Argon2id を走らせて、応答
// 時間からユーザーの有無が分からないようにする。
func (s *Store) VerifyUserPassword(ctx context.Context, username string, password string) (User, bool, error) {
	return s.verifyUserPasswordWithPurpose(ctx, username, password, authPurposeLogin)
}

// VerifyUserAPIPassword は DB ユーザーの同期 API 用パスワードを照合する。
// API パスワードが発行済みの場合は API パスワードのみを受け付け、ログイン用パスワードでの
// フォールバックは許可しない。未発行の場合は従来どおりログイン用パスワードと照合する。
// キャッシュは authPurposeSyncAPI で分離し、不在・発行済み・未発行のいずれも
// キャッシュ未命中時の Argon2id 実行回数を 1 回に揃える。
func (s *Store) VerifyUserAPIPassword(ctx context.Context, username string, password string) (User, bool, error) {
	return s.verifyUserPasswordWithPurpose(ctx, username, password, authPurposeSyncAPI)
}

func (s *Store) verifyUserPasswordWithPurpose(ctx context.Context, username string, password string, purpose authPurpose) (User, bool, error) {
	passSum := sha256.Sum256([]byte(password))
	cacheKey := authCacheKey{username: username, purpose: purpose}
	now := nowFunc()
	s.authCacheMu.Lock()
	if entry, ok := s.authCache[cacheKey]; ok && now.Before(entry.expires) {
		if subtle.ConstantTimeCompare(entry.passHash[:], passSum[:]) == 1 {
			s.authCacheMu.Unlock()
			return entry.user, true, nil
		}
	}
	gen := s.authCacheGen
	s.authCacheMu.Unlock()

	var user User
	var isAdmin int64
	var postEnabled int64
	var email sql.NullString
	var hash, salt []byte
	var apiHash, apiSalt []byte
	var apiIssuedAt sql.NullString
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, password_hash, salt, api_password_hash, api_password_salt, api_password_issued_at,
			       is_admin, post_enabled, created_at, email
			FROM users WHERE username = ?
		`, username).Scan(&user.Username, &hash, &salt, &apiHash, &apiSalt, &apiIssuedAt, &isAdmin, &postEnabled, &user.CreatedAt, &email)
	})
	if err == sql.ErrNoRows {
		// 時間を揃えるためのダミー照合。結果は捨てる。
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
	targetHash := hash
	targetSalt := salt
	if purpose == authPurposeSyncAPI && len(apiHash) > 0 && len(apiSalt) > 0 {
		targetHash = apiHash
		targetSalt = apiSalt
	}
	derived, derr := hashPasswordCtx(ctx, password, targetSalt)
	if derr != nil {
		return User{}, false, derr
	}
	if subtle.ConstantTimeCompare(derived, targetHash) != 1 {
		return User{}, false, nil
	}
	user.IsAdmin = isAdmin != 0
	user.PostEnabled = postEnabled != 0
	user.Email = email.String
	populateAPIPasswordMeta(&user, apiHash, apiSalt, apiIssuedAt)
	s.authCacheMu.Lock()
	if s.authCacheGen == gen {
		if s.authCache == nil {
			s.authCache = make(map[authCacheKey]authCacheEntry)
		}
		s.authCache[cacheKey] = authCacheEntry{
			passHash: passSum,
			user:     user,
			expires:  nowFunc().Add(authCacheTTL),
		}
	}
	s.authCacheMu.Unlock()
	return user, true, nil
}

func generateAPIPasswordToken() (string, error) {
	raw := make([]byte, apiPasswordTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate api password token: %w", err)
	}
	token := strings.ToLower(apiPasswordBase32.EncodeToString(raw))
	if len(token) != apiPasswordTokenEncoded {
		return "", fmt.Errorf("unexpected api password token length: %d", len(token))
	}
	return token, nil
}

// IssueUserAPIPassword は 160 bit 乱数の同期 API 専用パスワード（小文字 Base32・32 文字）を発行し、
// Argon2id ハッシュ・ソルト・発行日時のみを users テーブルに保存する。
// 再発行時は旧値を上書きし、認証キャッシュ破棄により旧 API パスワードを即時無効化する。
// WebUI セッションは維持する。
func (s *Store) IssueUserAPIPassword(ctx context.Context, username string) (string, string, error) {
	return s.issueUserAPIPassword(ctx, username, false)
}

// IssueUserAPIPasswordIfUnset は未発行のユーザーに対してのみ API パスワードを原子的に発行する。
// 既に発行済みの場合は既存値を変更せず ErrAPIPasswordAlreadyIssued を返す。
func (s *Store) IssueUserAPIPasswordIfUnset(ctx context.Context, username string) (string, string, error) {
	return s.issueUserAPIPassword(ctx, username, true)
}

func (s *Store) issueUserAPIPassword(ctx context.Context, username string, requireUnset bool) (string, string, error) {
	rawToken, err := generateAPIPasswordToken()
	if err != nil {
		return "", "", err
	}
	salt, err := newSalt()
	if err != nil {
		return "", "", err
	}
	hash, err := hashPasswordCtx(ctx, rawToken, salt)
	if err != nil {
		return "", "", fmt.Errorf("hash api password: %w", err)
	}
	issuedAt := nowFunc().UTC().Format(time.RFC3339Nano)
	query := `
		UPDATE users
		SET api_password_hash = ?, api_password_salt = ?, api_password_issued_at = ?
		WHERE username = ?
	`
	if requireUnset {
		query += ` AND api_password_hash IS NULL`
	}
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, query, hash, salt, issuedAt, username)
		if err != nil {
			return fmt.Errorf("update user api password: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("update user api password rows: %w", err)
		}
		if affected == 0 {
			if requireUnset {
				var exists int
				if qerr := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE username = ?`, username).Scan(&exists); qerr == nil {
					return ErrAPIPasswordAlreadyIssued
				} else if qerr != sql.ErrNoRows {
					return fmt.Errorf("check user exists for api password: %w", qerr)
				}
			}
			return ErrUserNotFound
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit api password update: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	s.invalidateAuthCache(username)
	return rawToken, issuedAt, nil
}

// RevokeUserAPIPassword は同期 API 専用パスワードを削除し、ログイン用パスワード共用へ戻す。
// 認証キャッシュを即時破棄し、WebUI セッションは維持する。
func (s *Store) RevokeUserAPIPassword(ctx context.Context, username string) error {
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			UPDATE users
			SET api_password_hash = NULL, api_password_salt = NULL, api_password_issued_at = NULL
			WHERE username = ?
		`, username)
		if err != nil {
			return fmt.Errorf("revoke user api password: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("revoke user api password rows: %w", err)
		}
		if affected == 0 {
			return ErrUserNotFound
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit api password revoke: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.invalidateAuthCache(username)
	return nil
}

// SetUserPassword はユーザーのパスワードを変更する。ソルトも
// 新しく振り直し、そのユーザーの全セッションを破棄する。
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
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			UPDATE users SET password_hash = ?, salt = ? WHERE username = ?
		`, hash, salt, username)
		if err != nil {
			return fmt.Errorf("update user: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("update user rows: %w", err)
		}
		if affected == 0 {
			return ErrUserNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE username = ?`, username); err != nil {
			return fmt.Errorf("revoke user sessions: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit password update: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.invalidateAuthCache(username)
	return nil
}

// SetUserAdmin は管理者フラグを付け外しする。最後の管理者を
// 降格させることはできない (ErrLastAdmin)。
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
	// 降格は条件付き UPDATE 1 文で行う。「最後の管理者か」の
	// 確認と更新を分けると、並行降格で管理者ゼロにできてしまう
	// ため (WishList 06 二周目レビュー指摘7)。
	// この分岐だけ execUserUpdate を通らない直接 Exec なので、
	// ここで writeMu を取得する（昇格パスは execUserUpdate 側が
	// 取得する。両方で取得すると二重ロックになる）。
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var affected int64
	err := retryOnLockedErr(ctx, func() error {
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

// DeleteUser はユーザーを削除する。そのユーザーのデータ
// (お気に入り・既読・ゴミ箱・設定・同期状態・ログ) も一緒に
// 消す — 同名で作り直したときに他人のお気に入りを引き継いでは
// ならないためである。特権判定は環境変数側へ移ったため、DB 側の最後の
// 管理者制限は置かない（決定）。
// cookie jar ファイルは投稿モジュール側のものなのでここでは
// 触らない (ファイルは残るが、ユーザーが存在しない以上使われない)。
func (s *Store) DeleteUser(ctx context.Context, username string) error {
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		return s.deleteUserTx(ctx, tx, username)
	})
	if errors.Is(err, errDeleteUserNoRows) {
		return ErrUserNotFound
	}
	if err == nil {
		s.invalidateAuthCache(username)
	}
	return err
}

func (s *Store) deleteUserTx(ctx context.Context, tx *sql.Tx, username string) error {
	for _, table := range perUserTables {
		if _, err := tx.ExecContext(ctx,
			fmt.Sprintf(`DELETE FROM %s WHERE username = ?`, table), username); err != nil {
			return fmt.Errorf("delete user data from %s: %w", table, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM email_codes WHERE username = ?`, username); err != nil {
		return fmt.Errorf("delete user email codes: %w", err)
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM users WHERE username = ?`, username)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete user rows: %w", err)
	}
	if affected == 0 {
		return errDeleteUserNoRows
	}
	// コミット前に日次 DB を掃除する。日次 DB 側の失敗時はユーザー DB の削除を
	// ロールバックし、DeleteUser の再試行が可能な状態を保つ。
	if err := s.readPool.purgeUser(ctx, username, perUserReadTables); err != nil {
		return fmt.Errorf("purge read db for user %s: %w", username, err)
	}
	if err := s.postPool.purgeUser(ctx, username, perUserPostTables); err != nil {
		return fmt.Errorf("purge post db for user %s: %w", username, err)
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
	err := retryOnLockedErr(ctx, func() error {
		result, err := s.db.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		affected, err = result.RowsAffected()
		return err
	})
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	return nil
}

// BootstrapLegacyAdmin は旧形式設定 (settings_legacy) の移行だけを行う。
// スーパー管理者は環境変数側の管理とし、起動時に users テーブルへ自動挿入しない（決定）。
// 既存 DB に主ペアと同名の行が残っていても、ここでは触らず残置する。
// 冪等: settings_legacy が無ければ設定の割り当ては行わない。割り当ては先勝ち。
func (s *Store) BootstrapLegacyAdmin(ctx context.Context, username string, _ string) error {
	if !ValidUsername(username) {
		return ErrInvalidUsername
	}

	// 修正前に作られた衝突ペア (a-b と a_b 等) が残っている場合は
	// 警告だけ出す。起動を止めると復旧手段まで塞いでしまう
	// ため。片方を消すか作り直すかは運用側の判断。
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
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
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
	})
}

func isUniqueConstraintError(err error) bool {
	return dbopen.IsUniqueConstraint(err)
}
