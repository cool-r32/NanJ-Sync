// Package thumb は画像サムネイルの中継とキャッシュや
// (WishList 13)。
//
// スレ本文の画像 URL は、閲覧者ブラウザが画像ホストへ直接
// 接続するんやなく、サーバーが取得して原寸のまま中継するんや
// (縮小は CSS 側や)。閲覧者の IP・Referer が画像ホストに
// 漏れへんし、ホットリンク拒否で弾かれる画像も通る場合が
// あるで。代わりに「外部 URL をサーバーが取得する」機能は
// SSRF の入口になるから、防御は全部入りや:
//
//   - http/https のみ、ユーザー情報付き URL は拒否
//   - 接続先 IP を Dialer の Control フックで検証して、
//     ループバック・プライベート・リンクローカル等への接続を
//     拒否する (DNS リバインディングでも、実際に繋ぐ IP を
//     見るからすり抜けられへん。自宅 LAN 内サーバーやから
//     LAN 内機器への到達を防ぐのが特に重要や)
//   - リダイレクトは最大3回で、各ホップも同じ検証を通る
//     (接続のたびに Control が走るからな)
//   - サイズ上限 10MB、全体タイムアウト 10 秒、同時取得は
//     最大4件まで (画像の多いスレで外部取得が並びすぎへん
//     ようにや)
//   - レスポンスは Content-Type が画像系の許可リスト
//     (jpeg/png/gif/webp) で、実バイト列のマジックも一致する
//     ときだけ中継する。SVG はスクリプトを含みうるから除外や
//
// キャッシュは専用の SQLite ファイルにユーザー別行で持つんや:
// 同じ URL でもユーザーごとに別行で、二重に容量を食う代わりに
// 容量計算と追い出しがユーザー単位で単純に閉じるし、他人の
// キャッシュ有無 (何を見たか) がタイミングで漏れることも
// あらへんで。上限はユーザーあたり 100MB (決定済み) で、
// 超えたら最終使用が古いもんから追い出すんや。使い捨て
// データやからバックアップ対象やあらへん (DAT キャッシュと
// 同じ扱いや)。
package thumb

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/safehttp"
)

const (
	// MaxImageBytes は中継する画像1件のサイズ上限や。
	MaxImageBytes = 10 << 20
	// CacheLimitBytesPerUser はユーザーあたりのキャッシュ上限や
	// (WishList 13 決定事項: 100MB)。
	CacheLimitBytesPerUser = 100 << 20
	// fetchTimeout は外部取得全体 (リダイレクト込み) の上限や。
	// HTTP サーバーの WriteTimeout (15秒) より短くしとるで。
	fetchTimeout = 10 * time.Second
	// maxRedirects はリダイレクト追跡の上限や。
	maxRedirects = 3
	// maxConcurrentFetches は外部取得の同時実行上限や。
	maxConcurrentFetches = 4
	// thumbTimeFormat は SQLite の文字列ソート (ORDER BY last_used_at ASC)
	// が常に時系列順になる固定幅 UTC 形式や。RFC3339Nano は秒ちょうどで
	// 小数部が消えて '.' (0x2E) < 'Z' (0x5A) で逆転するから使わへんで。
	thumbTimeFormat = "2006-01-02T15:04:05.000000000Z"
)

// ErrNotImage は取得先が画像やなかった (Content-Type や
// マジック不一致、SVG 等) ときのエラーや。
var ErrNotImage = errors.New("thumb: not an image")

// ErrBlocked は SSRF 防御で接続を拒否したときのエラーや
// (プライベート IP 等への接続、http/https 以外のスキーム)。
var ErrBlocked = errors.New("thumb: blocked destination")

// errCacheSkipped はユーザー削除で世代が進んだためキャッシュ
// 保存を見送った印や。画像自体は返せるから、Fetch はエラーに
// せえへんで (呼び出し側のログも汚さへん)。
var errCacheSkipped = errors.New("thumb: cache skipped (user deleted)")

// Service はサムネイル中継の入口や: キャッシュ確認 → 外部取得
// → キャッシュ保存 (上限追い出し込み) の順でやるで。
type Service struct {
	db    *sql.DB
	limit int64
	sem   chan struct{}

	// mu は世代管理とキャッシュ書き込み・ユーザー削除の直列化や。
	// ユーザー削除前に始まった取得が削除後に完了して、消した
	// はずのキャッシュ行を復活させたら、同名再作成ユーザーが
	// 前任者のキャッシュ (何を見たか) を引き継いでまうからな
	// (poster の世代無効化と同型や)。Fetch は開始時の世代を
	// 覚えといて、cachePut は世代が進んどったら保存を見送る。
	// dead は削除済みでまだ再作成されとらんユーザーの印や:
	// 削除後に始まった取得も保存せえへん。再作成が成功したら
	// ReviveUserThumbs で外すんや (世代も進めるから、削除前に
	// 始まった取得は再作成後でも保存できへんで)。
	mu   sync.Mutex
	gen  map[string]uint64
	dead map[string]bool

	// client は外部取得用 HTTP クライアントや。テストは
	// allowPrivate を立ててループバックのモックへ繋ぐで
	// (本番では絶対に立てへん)。
	client       *http.Client
	allowPrivate bool
}

// Open はキャッシュ DB を開いて Service を作るんや。ファイルが
// 無かったら作るで (DAT キャッシュと同じ扱いや)。
func Open(path string) (*Service, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create thumb cache dir: %w", err)
	}
	dsn := path
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	if !strings.Contains(dsn, "busy_timeout") {
		dsn += sep + "_pragma=busy_timeout(10000)"
		sep = "&"
	}
	if !strings.Contains(dsn, "journal_mode") {
		dsn += sep + "_pragma=journal_mode(WAL)"
		sep = "&"
	}
	if !strings.Contains(dsn, "synchronous") {
		dsn += sep + "_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open thumb cache: %w", err)
	}
	// 同時書き込みの競合を避けるため接続は1本に絞るんや
	// (キャッシュの読み書きは軽いし、外部取得は DB の外や)。
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(context.Background(), `
		CREATE TABLE IF NOT EXISTS thumb_cache (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			body BLOB NOT NULL,
			content_type TEXT NOT NULL,
			size INTEGER NOT NULL,
			fetched_at TEXT NOT NULL,
			last_used_at TEXT NOT NULL,
			PRIMARY KEY (username, url)
		);
		CREATE INDEX IF NOT EXISTS thumb_cache_user_used
			ON thumb_cache (username, last_used_at);
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate thumb cache: %w", err)
	}
	s := &Service{
		db:    db,
		limit: CacheLimitBytesPerUser,
		sem:   make(chan struct{}, maxConcurrentFetches),
		gen:   make(map[string]uint64),
		dead:  make(map[string]bool),
	}
	s.client = s.newClient()
	return s, nil
}

func (s *Service) Close() error {
	return s.db.Close()
}

// Image は中継する画像1件分や。
type Image struct {
	Body        []byte
	ContentType string
}

// Fetch は username のサムネイルとして rawURL の画像を返すんや。
// キャッシュにあったらそれを返して最終使用時刻を更新する。
// 無かったら SSRF 防御付きで取得して、キャッシュへ入れてから
// 返すで (上限を超えたら古いもんから追い出す)。
func (s *Service) Fetch(ctx context.Context, username, rawURL string) (Image, error) {
	// フラグメント違いの重複キャッシュを防ぐため、先に #fragment を落とした
	// 正規化 URL をキャッシュキーにも使うで。
	cacheURL := stripURLFragment(rawURL)

	// 開始時の世代を覚えとくんや。取得中にユーザーが削除されたら
	// 世代が進んで、完了後の cachePut が保存を見送るで。
	s.mu.Lock()
	gen := s.gen[username]
	s.mu.Unlock()

	if img, ok, err := s.cacheGet(ctx, username, cacheURL); err != nil {
		return Image{}, err
	} else if ok {
		return img, nil
	}

	// 同時取得の上限や。待ち行列で ctx が切れたら諦めるで
	// (ブラウザがページを離れた場合とかや)。
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		return Image{}, ctx.Err()
	}

	// 待ちの間に別リクエストが同じ画像を入れとるかもしれへん
	// から、取得前にキャッシュをもう1回見るんや (同じ画像の
	// 同時表示で外部取得が重ならへんようにや)。
	if img, ok, err := s.cacheGet(ctx, username, cacheURL); err != nil {
		return Image{}, err
	} else if ok {
		return img, nil
	}

	img, err := s.fetchRemote(ctx, cacheURL)
	if err != nil {
		return Image{}, err
	}
	if err := s.cachePut(ctx, username, cacheURL, img, gen); err != nil {
		if errors.Is(err, errCacheSkipped) {
			// 取得中にユーザーが消えた形や。画像は返すけど
			// キャッシュには残さへんのや (復活防止やで)。
			return img, nil
		}
		// キャッシュ保存に失敗しても画像自体は返せるんや。
		// 呼び出し側がログできるようエラーは添えるけど、
		// 画像は捨てへんで。
		return img, fmt.Errorf("cache thumb: %w", err)
	}
	return img, nil
}

// DeleteUserThumbs はユーザーのキャッシュを全部消すんや
// (ユーザー削除時と同名再作成前の掃除で使うで。前任者が
// 何を見たかを引き継いだらあかんからな)。世代を進めて dead
// 印も付けるから、削除前に始まった取得が削除後に完了しても
// キャッシュ行は復活せえへんし、削除後に始まった取得も保存
// せえへんのや。DB 削除が失敗しても無効化は先に効かせるで
// (同名再作成前の掃除でもう1回消しにいくからな)。
func (s *Service) DeleteUserThumbs(ctx context.Context, username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen[username]++
	s.dead[username] = true
	_, err := s.db.ExecContext(ctx, `DELETE FROM thumb_cache WHERE username = ?`, username)
	if err != nil {
		return fmt.Errorf("delete user thumbs: %w", err)
	}
	return nil
}

// ReviveUserThumbs は同名再作成が成功したユーザーの dead 印を
// 外すんや。世代も進めるから、削除前に始まった取得 (古い世代)
// は再作成後でも保存できへんで。再作成した本人の新しい取得
// だけがキャッシュに入る形や。
func (s *Service) ReviveUserThumbs(username string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen[username]++
	delete(s.dead, username)
}

func (s *Service) cacheGet(ctx context.Context, username, rawURL string) (Image, bool, error) {
	var img Image
	err := s.db.QueryRowContext(ctx, `
		SELECT body, content_type FROM thumb_cache
		WHERE username = ? AND url = ?
	`, username, rawURL).Scan(&img.Body, &img.ContentType)
	if err == sql.ErrNoRows {
		return Image{}, false, nil
	}
	if err != nil {
		return Image{}, false, fmt.Errorf("get thumb cache: %w", err)
	}
	// 最終使用時刻の更新は追い出し順のためだけやから、
	// 失敗しても画像は返すで。
	_, _ = s.db.ExecContext(ctx, `
		UPDATE thumb_cache SET last_used_at = ?
		WHERE username = ? AND url = ?
	`, time.Now().UTC().Format(thumbTimeFormat), username, rawURL)
	return img, true, nil
}

// cachePut は画像をキャッシュへ入れて、ユーザーの合計が上限を
// 超えたら最終使用が古いもんから追い出すんや。入れた直後の
// 行自身は追い出し対象から外すで (1件で上限を超える画像は
// MaxImageBytes の方が小さいから起きへんけどな)。
//
// gen は Fetch 開始時の世代や。取得中にユーザーが削除・再作成
// されて世代が進んどったり、dead 印が付いとったりしたら保存を
// 見送るんや (errCacheSkipped)。mu をトランザクション中ずっと
// 持つから、DeleteUserThumbs の無効化＋行削除と競合して
// 「確認後に削除、削除後に挿入」にはならへんで。
func (s *Service) cachePut(ctx context.Context, username, rawURL string, img Image, gen uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dead[username] || s.gen[username] != gen {
		return errCacheSkipped
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin thumb cache tx: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(thumbTimeFormat)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO thumb_cache (username, url, body, content_type, size, fetched_at, last_used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(username, url) DO UPDATE SET
			body = excluded.body,
			content_type = excluded.content_type,
			size = excluded.size,
			fetched_at = excluded.fetched_at,
			last_used_at = excluded.last_used_at
	`, username, rawURL, img.Body, img.ContentType, len(img.Body), now, now); err != nil {
		return fmt.Errorf("put thumb cache: %w", err)
	}

	var total int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(size), 0) FROM thumb_cache WHERE username = ?
	`, username).Scan(&total); err != nil {
		return fmt.Errorf("sum thumb cache: %w", err)
	}
	for total > s.limit {
		var victimURL string
		var victimSize int64
		err := tx.QueryRowContext(ctx, `
			SELECT url, size FROM thumb_cache
			WHERE username = ? AND url != ?
			ORDER BY last_used_at ASC
			LIMIT 1
		`, username, rawURL).Scan(&victimURL, &victimSize)
		if err == sql.ErrNoRows {
			break
		}
		if err != nil {
			return fmt.Errorf("pick thumb eviction victim: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM thumb_cache WHERE username = ? AND url = ?
		`, username, victimURL); err != nil {
			return fmt.Errorf("evict thumb cache: %w", err)
		}
		total -= victimSize
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit thumb cache tx: %w", err)
	}
	return nil
}

// newClient は共通の safehttp を使って SSRF 防御付きの HTTP クライアントを作るんや。
func (s *Service) newClient() *http.Client {
	return safehttp.NewClient(safehttp.Options{
		DialTimeout:           5 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		MaxRedirects:          maxRedirects,
		AllowPrivateFunc:      func() bool { return s.allowPrivate },
		WrapBlocked:           ErrBlocked,
	})
}

func validateFetchURL(u *url.URL) error {
	if err := safehttp.ValidateURL(u); err != nil {
		return fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	return nil
}

func stripURLFragment(rawURL string) string {
	if !strings.Contains(rawURL, "#") {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// fetchRemote は外部画像を取得して検証するんや。返せるのは
// Content-Type が許可リストにあって実バイト列のマジックも
// 一致した画像だけやで。
func (s *Service) fetchRemote(ctx context.Context, rawURL string) (Image, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return Image{}, fmt.Errorf("%w: %v", ErrBlocked, err)
	}
	if err := validateFetchURL(u); err != nil {
		return Image{}, err
	}
	// フラグメントはサーバーへ送るもんやあらへんから落とすで。
	u.Fragment = ""
	u.RawFragment = ""

	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Image{}, fmt.Errorf("%w: %v", ErrBlocked, err)
	}
	req.Header.Set("User-Agent", dat.DefaultUserAgent)
	req.Header.Set("Accept", "image/jpeg,image/png,image/gif,image/webp")
	// Referer も Cookie も付けへんのや: 閲覧者の情報も
	// サーバーのセッションも画像ホストへ渡したらあかんで。

	resp, err := s.client.Do(req)
	if err != nil {
		return Image{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Image{}, fmt.Errorf("thumb: upstream status %d", resp.StatusCode)
	}
	contentType, ok := allowedImageContentType(resp.Header.Get("Content-Type"))
	if !ok {
		return Image{}, fmt.Errorf("%w: content-type %q", ErrNotImage, resp.Header.Get("Content-Type"))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxImageBytes+1))
	if err != nil {
		return Image{}, fmt.Errorf("read thumb body: %w", err)
	}
	if len(body) > MaxImageBytes {
		return Image{}, fmt.Errorf("thumb: image too large (over %d bytes)", MaxImageBytes)
	}
	if !imageMagicMatches(contentType, body) {
		return Image{}, fmt.Errorf("%w: magic mismatch for %s", ErrNotImage, contentType)
	}
	return Image{Body: body, ContentType: contentType}, nil
}

// allowedImageContentType は Content-Type ヘッダを検証して
// 正規化した値を返すんや。許可するのは jpeg/png/gif/webp
// だけで、SVG (image/svg+xml) はスクリプトを含みうるから
// 除外や。image/jpg のような非標準表記は jpeg に寄せるで。
func allowedImageContentType(header string) (string, bool) {
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(mediaType) {
	case "image/jpeg", "image/jpg", "image/pjpeg":
		return "image/jpeg", true
	case "image/png", "image/x-png":
		return "image/png", true
	case "image/gif":
		return "image/gif", true
	case "image/webp":
		return "image/webp", true
	}
	return "", false
}

// imageMagicMatches は実バイト列の先頭が Content-Type の画像
// 形式と一致するかを見るんや。Content-Type を偽った HTML 等を
// 中継せえへんための二重確認やで。
func imageMagicMatches(contentType string, body []byte) bool {
	switch contentType {
	case "image/jpeg":
		return len(body) >= 3 && body[0] == 0xFF && body[1] == 0xD8 && body[2] == 0xFF
	case "image/png":
		return bytes.HasPrefix(body, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'})
	case "image/gif":
		return bytes.HasPrefix(body, []byte("GIF87a")) || bytes.HasPrefix(body, []byte("GIF89a"))
	case "image/webp":
		return len(body) >= 12 && string(body[0:4]) == "RIFF" && string(body[8:12]) == "WEBP"
	}
	return false
}

func isPublicIP(ip net.IP) bool {
	return safehttp.IsPublicIP(ip)
}
