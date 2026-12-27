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
	"net/mail"
	"runtime"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/config"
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

// ValidUsername はユーザー名として使える形かどうかを返すんや。
// 単一定義の config.ValidUsername へ委譲するで。
func ValidUsername(username string) bool {
	return config.ValidUsername(username)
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
	// errDeleteUserNoRows は条件付き DELETE が 0 行やった印や。
	// withWriteTx の外（writeMu 解放後）で GetUser して理由を分けるで。
	errDeleteUserNoRows = errors.New("delete user affected 0 rows")
	// ErrUsernameCollision は、正規化 (大文字化 + "-"→"_") したら
	// 既存ユーザーとぶつかるユーザー名のエラーや。環境変数接尾辞
	// (UPLIFT_EMAIL_<USERNAME>) と cookie jar ファイル名
	// (大文字小文字を区別せん FS) の両方で衝突する組は作らせへん
	// のや — 後から作った方が先住者の資格で投稿できてまうからな
	// (WishList 06 二周目レビュー指摘2)。
	ErrUsernameCollision = errors.New("username collides with an existing user after normalization")
	// ErrInvalidEmail はメールアドレスの形があかんときのエラーや。
	ErrInvalidEmail = errors.New("invalid email address")
	// ErrEmailExists はそのメールアドレスが既に別ユーザーへ登録済みのエラーや。
	ErrEmailExists = errors.New("email already exists")
)

// NormalizeEmail はメールアドレスの前後空白を落として小文字化し、
// CR/LF の混入や net/mail の構文違反を弾くで。表示名付き
// ("Name <a@example.com>") や山括弧付きは受け付けへん。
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

// UsernameCollisionKey はユーザー名を衝突判定用に正規化するんや。
// 単一定義の config.EnvSuffix へ委譲するで。
func UsernameCollisionKey(username string) string {
	return config.EnvSuffix(username)
}

// User は users テーブルの1行や。パスワードハッシュとソルトは
// 外へ出さへん — 認証は VerifyUserPassword の中だけで完結するで。
type User struct {
	Username  string
	Email     string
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
	return s.createUser(ctx, username, password, isAdmin, sql.NullString{}, true)
}

// CreateUserWithEmail はメールアドレス付きの一般ユーザーを作るんや（サインアップ用や）。
func (s *Store) CreateUserWithEmail(ctx context.Context, username string, password string, email string) error {
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	return s.createUser(ctx, username, password, false, sql.NullString{String: normEmail, Valid: true}, true)
}

func (s *Store) createUser(ctx context.Context, username string, password string, isAdmin bool, email sql.NullString, purgeResidual bool) error {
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
	// 衝突チェックと INSERT は同じトランザクションでやるんや:
	// a-b と a_b を同時に作りに来ても、片方だけが通るようにやで。
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if err := s.createUserRowTx(ctx, tx, username, hash, salt, admin, email, purgeResidual); err != nil {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		if errors.Is(err, ErrUserExists) || errors.Is(err, ErrUsernameCollision) || errors.Is(err, ErrEmailExists) {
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

func (s *Store) createUserRowTx(ctx context.Context, tx *sql.Tx, username string, hash, salt []byte, admin int64, email sql.NullString, purgeResidual bool) error {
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
		INSERT INTO users (username, password_hash, salt, is_admin, created_at, email)
		VALUES (?, ?, ?, ?, ?, ?)
	`, username, hash, salt, admin, nowFunc().UTC().Format(time.RFC3339Nano), email); err != nil {
		return err
	}
	return nil
}

// GetUser はユーザーを1人返すんや、おらんかったら found=false や。
func (s *Store) GetUser(ctx context.Context, username string) (User, bool, error) {
	var user User
	var isAdmin int64
	var email sql.NullString
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, is_admin, created_at, email FROM users WHERE username = ?
		`, username).Scan(&user.Username, &isAdmin, &user.CreatedAt, &email)
	})
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("get user: %w", err)
	}
	user.IsAdmin = isAdmin != 0
	user.Email = email.String
	return user, true, nil
}

// GetUserByEmail はメールアドレスからユーザーを引くんや、おらんかったら found=false や。
func (s *Store) GetUserByEmail(ctx context.Context, email string) (User, bool, error) {
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return User{}, false, nil
	}
	var user User
	var isAdmin int64
	var storedEmail sql.NullString
	_, err = retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, is_admin, created_at, email FROM users WHERE email = ?
		`, normEmail).Scan(&user.Username, &isAdmin, &user.CreatedAt, &storedEmail)
	})
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("get user by email: %w", err)
	}
	user.IsAdmin = isAdmin != 0
	user.Email = storedEmail.String
	return user, true, nil
}

// SetUserEmail はユーザーのメールアドレスを書き換えるんや。
// セッションには触らへん（ログインし直し不要や）。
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
	return nil
}

// ListUsers は全ユーザーを名前順で返すんや (管理画面用や)。
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT username, is_admin, created_at, email FROM users ORDER BY username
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
		var email sql.NullString
		if err := rows.Scan(&user.Username, &isAdmin, &user.CreatedAt, &email); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		user.IsAdmin = isAdmin != 0
		user.Email = email.String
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
	var email sql.NullString
	var hash, salt []byte
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, password_hash, salt, is_admin, created_at, email FROM users WHERE username = ?
		`, username).Scan(&user.Username, &hash, &salt, &isAdmin, &user.CreatedAt, &email)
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
	user.Email = email.String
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
// 新しく振り直して、そのユーザーの全セッションを破棄するで。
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

// DeleteUser はユーザーを消すんや。そのユーザーのデータ
// (お気に入り・既読・ゴミ箱・設定・同期状態・ログ) も一緒に
// 消すで — 同名で作り直したときに他人のお気に入りを引き継いだら
// あかんからな。特権判定は環境変数側へ移ったため、DB 側の最後の
// 管理者制限は置かへん（決定）。
// cookie jar ファイルは投稿モジュール側のもんやからここでは
// 触らへん (ファイルは残るけど、ユーザーがおらん以上使われへん)。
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

// BootstrapLegacyAdmin は旧形式設定 (settings_legacy) の移行だけを行うで。
// スーパー管理者は環境変数側の管理とし、起動時に users テーブルへ自動挿入はせえへん（決定）。
// 既存 DB に主ペアと同名の行が残っとっても、ここでは触らず残置するで。
// 冪等や: settings_legacy が無かったら設定の割り当てはせえへん。割り当ては先勝ちや。
func (s *Store) BootstrapLegacyAdmin(ctx context.Context, username string, _ string) error {
	if !ValidUsername(username) {
		return ErrInvalidUsername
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
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "constraint")
}
