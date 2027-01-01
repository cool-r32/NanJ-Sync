package dat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/safehttp"
)

var defaultSafeClient = safehttp.NewClient(safehttp.Options{
	ResponseHeaderTimeout: 10 * time.Second,
	MaxRedirects:          5,
})

// DefaultUserAgent は専用 5ch ブラウザが使う Monazilla の
// 慣習に従っている。
const DefaultUserAgent = "Monazilla/1.00 (NanJSync/1.0)"

// DefaultBudget は Fetch 1回が全試行（現行 DAT、oyster
// フォールバック、フル再取得）を通して使える合計時間。HTTP
// サーバの WriteTimeout は 15s のため、取得はその内側で
// 余裕を持って終わらなければならない。
const DefaultBudget = 12 * time.Second

// maxDatSize は DAT ダウンロード1件の上限。1000レス全部入りの
// DAT はだいたい 1–2 MB である；これは異常な応答を拒否しつつ、
// 余裕はたっぷり残している。
const maxDatSize = 32 << 20

var (
	// ErrForbidden は 5ch（またはその CDN）が HTTP 403 でリクエストを
	// 拒否したことを意味する。同じネットワークからやり直しても
	// まず助からない；UI はフォールバックとしてスマホを出す。
	ErrForbidden = errors.New("dat fetch forbidden (403)")
	// ErrNotFound は現行 DAT にも oyster アーカイブにもこのスレが
	// 無いことを意味する。
	ErrNotFound = errors.New("dat not found")
)

// Result は Fetch の結果。
type Result struct {
	Thread    *Thread // パース済みコンテンツ
	Raw       []byte  // パース元になった生の DAT バイト列
	Source    string  // SourceDat か SourceOyster
	FromCache bool    // コンテンツはキャッシュから取得した（304 の後の可能性もある）
	Stale     bool    // 取得が失敗し、代わりにキャッシュのコンテンツを出したもの
}

// Fetcher は HTTP 越しに DAT ファイルを取ってきて、キャッシュを
// 維持する。取得はオンデマンドのときだけ（ユーザーがスレを
// 開いたとき）で、バックグラウンドのクロールとしては絶対に行わない。
type Fetcher struct {
	Cache     *Cache
	Client    *http.Client // nil → defaultSafeClient (safehttp.NewClient)
	UserAgent string       // "" → DefaultUserAgent
	Budget    time.Duration

	// MenuURL は板移転の解決に使う BBS メニューの場所を上書きする
	// ("" → DefaultMenuURL)；MenuTTL は取得したメニューと覚えた
	// 板移転をどれだけ信頼するかの上限（<= 0 → DefaultMenuTTL）。
	// 両方とも主に、テストが短い記憶でモックサーバに解決を
	// 向けられるようにするためにある。
	MenuURL string
	MenuTTL time.Duration

	// WishList 06 以降、bbsmenu_urls 設定はユーザー別であるため、
	// フェッチャは設定を自分では読まない: メニューブラウザは
	// リクエストユーザーの設定値を FetchMenus へ渡す。
	// 板移転の解決は内部処理であるため、静的な MenuURL か
	// デフォルトメニュー固定で解決する (誰の設定でもない)。
	// 板移転の解決状態（bbsmenu.go）。フェッチャはサーバ全体で
	// 共有されており、取得は並行して走る（新着チェック）ため、
	// この状態は moveMu で守っている。
	moveMu   sync.Mutex
	menus    map[string]*menuCacheEntry // メニュー URL ごと：その最後の取得（WishList 10）
	resolved map[string]resolvedMove
	// lastRelocationBoards は移転解決用メニュー (デフォルト固定)
	// の直近の成功取得。解決用メニューが死んだときの古い
	// コピーとしてだけ使う — ユーザーが閲覧したメニューの
	// 結果はここに入れない (他人の閲覧が解決先を左右しては
	// ならない、WishList 06 二周目レビュー指摘4)。
	lastRelocationBoards map[string][]Location
	menuInflight         map[string]*menuInflightCall
}

// Service はアプリ層のためにキャッシュとフェッチャを束ねたもの。
type Service struct {
	Cache   *Cache
	Fetcher *Fetcher
}

func NewService(cache *Cache) *Service {
	return &Service{Cache: cache, Fetcher: &Fetcher{Cache: cache}}
}

// Fetch はキャッシュを使って更新しながら、スレの現在の内容を
// 返す。操作全体はフェッチャのバジェットで制限されている。
func (s *Service) Fetch(ctx context.Context, threadURL string) (*Result, error) {
	return s.Fetcher.Fetch(ctx, threadURL)
}

// FetchCached はキャッシュにある DAT だけを返す:
// ネットワークには一切触れない。キャッシュが無ければ
// (nil, false, nil) を返すため、呼び出し側が普通の Fetch に
// 落とす。キャッシュの読み取りが失敗したときも同じである —
// キャッシュはベストエフォートだからである。
func (s *Service) FetchCached(ctx context.Context, threadURL string) (*Result, bool, error) {
	return s.Fetcher.FetchCached(ctx, threadURL)
}

// FetchMenus は configuredRaw (リクエストユーザーの
// bbsmenu_urls 設定値、1行に1 URL) の BBS メニューを閲覧形式で
// 返す。使えるエントリが何も無ければ静的な MenuURL、
// 次にデフォルトへフォールバックする。
// 設定順にメニューごとに1セクション（WishList 05；メニュー
// ごとのセクションは WishList 10）。メニューはフェッチャ自身の
// メニューキャッシュ（板移転の解決が維持しているのと同じキャッシュ）
// から来るため、閲覧に追加でかかるリクエストはメニュー
// 自身の TTL を超える分だけである。取れずキャッシュコピーも無い
// メニューは、呼び出し全体を失敗にせず失敗セクションとして
// 報告される；全部失敗の結果が何を意味するかは呼び出し側が
// 決める。
func (s *Service) FetchMenus(ctx context.Context, configuredRaw string) []MenuSource {
	return s.Fetcher.fetchMenus(ctx, configuredRaw)
}

// MenuBoardSet は設定済み BBS メニューに含まれる板の正規化キー集合を返す。
// Fetcher の既存メニューキャッシュに乗るため、TTL 内はネットワーク通信しない。
func (s *Service) MenuBoardSet(ctx context.Context, configuredRaw string) map[string]bool {
	return s.Fetcher.menuBoardSet(ctx, configuredRaw)
}

// CachedMenuBoardSet は既にメモリ上にキャッシュされている BBS メニューのみから
// 板の正規化キー集合を返す。ネットワーク通信および LRU 時刻更新は一切行わない。
func (s *Service) CachedMenuBoardSet(configuredRaw string) map[string]bool {
	if s == nil || s.Fetcher == nil {
		return nil
	}
	return s.Fetcher.cachedMenuBoardSet(configuredRaw)
}

// ScanCachedRawByURLs は dat_cache から指定 URL 群のエントリーを
// last_used_at を更新せずに読み出す。外部通信は一切行わない。
func (s *Service) ScanCachedRawByURLs(ctx context.Context, urls []string, fn func(Entry) error) error {
	if s == nil || s.Cache == nil {
		return nil
	}
	return s.Cache.ScanRawByURLs(ctx, urls, fn)
}

// ParseCachedEntry はキャッシュ済み DAT エントリーの種別に応じて
// Shift_JIS（5ch 互換）または EUC-JP（したらば）としてパースする。
func ParseCachedEntry(entry Entry) (*Thread, error) {
	if len(entry.Body) == 0 {
		return nil, nil
	}
	if IsShitarabaURL(entry.URL) || entry.Source == SourceRawmode {
		return ParseShitaraba(entry.Body), nil
	}
	return Parse(entry.Body), nil
}

func (f *Fetcher) httpClient() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	return defaultSafeClient
}

func (f *Fetcher) budget() time.Duration {
	if f.Budget > 0 {
		return f.Budget
	}
	return DefaultBudget
}

func (f *Fetcher) userAgent() string {
	if f.UserAgent != "" {
		return f.UserAgent
	}
	return DefaultUserAgent
}

// Fetch はスレの DAT を取得する。リクエスト戦略は計画の
// Phase 1 を参照：改行チェック付きの Range 差分取得、
// If-Modified-Since、アーカイブ済みスレへの oyster フォールバック、
// 差分がおかしそうなときはいつでもフル再取得。現行 DAT と
// アーカイブの両方が 404 を返したら、板が別のサーバへ移転した
// 可能性が高い；その場合 Fetch は板の現在のホームを1回だけ
// 解決し（bbsmenu.go を参照）、そこでやり直す。迂回は
// 透過的である：保存済みのスレ URL — およびそれに伴うキャッシュキー — は
// 絶対に変わらない。
func (f *Fetcher) Fetch(ctx context.Context, threadURL string) (*Result, error) {
	// したらば スレは違う URL 文法と違うエンドポイント（rawmode.cgi）の
	// 下にある；5ch の導出より前に専用パスで処理する。その導出は
	// ずれた read.cgi 形式を誤読してしまうためである（板 = カテゴリ、
	// キー = 板 id になってしまう）。
	if sloc, ok := ParseShitarabaURL(threadURL); ok {
		return f.fetchShitaraba(ctx, threadURL, sloc)
	}
	loc, ok := ParseThreadURL(threadURL)
	if !ok {
		return nil, fmt.Errorf("cannot derive dat url from %q", threadURL)
	}

	ctx, cancel := context.WithTimeout(ctx, f.budget())
	defer cancel()

	var cached Entry
	hasCache := false
	if f.Cache != nil {
		// キャッシュはベストエフォート：キャッシュ読み取りの失敗が
		// 閲覧をブロックしてはならないため、素のネットワーク取得に
		// フォールバックする。
		entry, found, err := f.Cache.Get(ctx, threadURL)
		if err == nil && found && len(entry.Body) > 0 {
			cached, hasCache = entry, true
		}
	}

	// このプロセスで前に移転が解決された板は、現在のホームから
	// 直接取得する。記憶が効かなくなったら（板がまた移転
	// した）記憶は捨て、下で解決がもう1回走る。
	var body []byte
	var lastModified string
	var source string
	var notModified bool
	// 記憶済み移転先で失敗したら記憶を忘れて再解決からも除外し、
	// 新しいホームでの最初の取得は無条件とする：
	// キャッシュエントリは旧ホームのファイルを表しているため、
	// そのバリデータをそこで再生してはならない（旧サーバが
	// 発行した If-Modified-Since が新しい方から偽の 304 を
	// 引き出すことがある）。またアーカイブ済みの近道も適用しては
	// ならない（旧ホームでアーカイブされていたスレが新しい方では
	// 現行かもしれない）。キャッシュエントリは下で新しいホームの
	// 本文とバリデータで書き換えるため、後の取得は正しい
	// ファイルに対して差分を取る。
	err := f.withBoardRelocation(ctx, loc, 0, func(target Location, isRetry bool) error {
		var c *Entry
		useCache := false
		// ちょうど失敗した記憶済みの移転は忘れ、再解決からも
		// 除外する（resolveBoardFrom を参照）。
		if !isRetry {
			c, useCache = &cached, hasCache
		}
		b, lm, src, nm, ferr := f.fetchAt(ctx, target, c, useCache)
		if ferr == nil {
			body, lastModified, source, notModified = b, lm, src, nm
		}
		return ferr
	})
	if err != nil {
		if hasCache {
			// 何も出さないよりは、持っているものを出す。
			return &Result{Thread: Parse(cached.Body), Raw: cached.Body, Source: cached.Source, FromCache: true, Stale: true}, nil
		}
		return nil, err
	}

	if notModified && hasCache {
		return &Result{Thread: Parse(cached.Body), Raw: cached.Body, Source: cached.Source, FromCache: true}, nil
	}

	if f.Cache != nil {
		// キャッシュ書き込みの失敗で、うまく取れた本文を捨てては
		// ならない；キャッシュはベストエフォート。本文は、板の
		// 新しいホームで取ってきたときでもスレの保存済み URL の下に
		// 保存する：URL がキャッシュキーのままで、保存された
		// バリデータは今や新しいホームのファイルを表している — 後の
		// 取得はどうせそこに解決されるため、差分チェーンの
		// 整合性は保たれる。
		_ = f.Cache.Put(ctx, threadURL, body, lastModified, source)
	}
	return &Result{Thread: Parse(body), Raw: body, Source: source}, nil
}

// FetchCached はキャッシュにある DAT だけを返す。Fetch と
// 同じ形の Result を返すが、ネットワークには一切触れない:
// 304 のとき Fetch が返すのと同じ中身 (FromCache: true) である。
// キャッシュが無ければ (nil, false, nil) を返すため、呼び出し側は
// 普通の Fetch に落とす。したらばは ParseShitaraba で読む。
func (f *Fetcher) FetchCached(ctx context.Context, threadURL string) (*Result, bool, error) {
	if f.Cache == nil {
		return nil, false, nil
	}
	entry, found, err := f.Cache.Get(ctx, threadURL)
	if err != nil || !found || len(entry.Body) == 0 {
		return nil, false, nil
	}
	if _, ok := ParseShitarabaURL(threadURL); ok {
		return &Result{Thread: ParseShitaraba(entry.Body), Raw: entry.Body, Source: entry.Source, FromCache: true}, true, nil
	}
	return &Result{Thread: Parse(entry.Body), Raw: entry.Body, Source: entry.Source, FromCache: true}, true, nil
}

// fetchShitaraba は rawmode.cgi 経由で したらば スレを取得する。
// rawmode はスレ全体を1レスポンスで出す — 差分形式も無く、
// 繋ぐ先のアーカイブフォールバックもない — ため、取得は
// 無条件 GET 1発である。キャッシュはそれでも保持する（DAT パスと
// 同じエラー時 stale 挙動のため）：失敗した取得は、何も出さないより
// 最後の正常な本文を出す。板移転の解決は 5ch の仕組みであるため、
// ここには絶対に適用されない。
func (f *Fetcher) fetchShitaraba(ctx context.Context, threadURL string, loc ShitarabaLocation) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, f.budget())
	defer cancel()

	var cached Entry
	hasCache := false
	if f.Cache != nil {
		// キャッシュはベストエフォート。DAT パスとまったく同じ。
		entry, found, err := f.Cache.Get(ctx, threadURL)
		if err == nil && found && len(entry.Body) > 0 {
			cached, hasCache = entry, true
		}
	}

	body, lastModified, _, err := f.fetchFull(ctx, loc.RawmodeURL())
	var parsedThread *Thread
	if err == nil {
		if isShitarabaErrorBody(body) {
			err = ErrNotFound
		} else {
			parsedThread = ParseShitaraba(body)
			if len(parsedThread.Posts) == 0 {
				// メンテナンス HTML や空の 200 応答で有効なキャッシュを潰さない。
				err = fmt.Errorf("fetch shitaraba: empty or unparseable response")
			}
		}
	}
	if err != nil {
		if hasCache {
			return &Result{Thread: ParseShitaraba(cached.Body), Raw: cached.Body, Source: cached.Source, FromCache: true, Stale: true}, nil
		}
		return nil, err
	}

	if f.Cache != nil {
		_ = f.Cache.Put(ctx, threadURL, body, lastModified, SourceRawmode)
	}
	return &Result{Thread: parsedThread, Raw: body, Source: SourceRawmode}, nil
}

// fetchAt は1つの location に対して標準の取得シーケンスを
// 走らせる：まず現行 DAT、DAT が無くなったら oyster
// アーカイブ。ソースがアーカイブのキャッシュエントリは、
// アーカイブから直接始める。移転の解決は呼び出し側の仕事であり；
// fetchAt は与えられた location から絶対に離れない。
func (f *Fetcher) fetchAt(ctx context.Context, loc Location, cached *Entry, hasCache bool) (body []byte, lastModified string, source string, notModified bool, err error) {
	target := loc.DatURL()
	source = SourceDat
	if hasCache && cached.Source == SourceOyster {
		target = loc.OysterURL()
		source = SourceOyster
	}
	body, lastModified, notModified, err = f.fetchTarget(ctx, target, cached, hasCache)
	if err != nil && errors.Is(err, ErrNotFound) && source == SourceDat {
		// DAT落ち：バリデータ無しでアーカイブにフォールバックする
		// （キャッシュ済みの現行 DAT とは違うファイルであるため）。
		target = loc.OysterURL()
		source = SourceOyster
		body, lastModified, notModified, err = f.fetchTarget(ctx, target, nil, false)
	}
	return body, lastModified, source, notModified, err
}

// fetchTarget は DAT URL に対して条件付き GET を1回行う。
// キャッシュエントリが渡されたら Range + If-Modified-Since を送り、
// 206 差分をマージする。notModified は 304 を報告する。
// 検証に落ちた差分は捨て、同じ URL のフル取得に置き換える
// （それでも呼び出し側のバジェットの内側）。
func (f *Fetcher) fetchTarget(ctx context.Context, target string, cached *Entry, hasCache bool) (body []byte, lastModified string, notModified bool, err error) {
	req, err := f.newRequest(ctx, target, cached, hasCache)
	if err != nil {
		return nil, "", false, err
	}
	resp, err := f.httpClient().Do(req)
	if err != nil {
		return nil, "", false, fmt.Errorf("fetch dat: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNotModified:
		return nil, "", true, nil
	case http.StatusRequestedRangeNotSatisfiable:
		if !hasCache {
			return nil, "", false, fmt.Errorf("unexpected 416 without cache for %s", target)
		}
		// 透明あぼーん等で DAT が縮んで Range が EOF を超えた:
		// 古いキャッシュを捨てて全体を取り直す。
		return f.fetchFull(ctx, target)
	case http.StatusPartialContent:
		if !hasCache {
			return nil, "", false, fmt.Errorf("unexpected 206 without cache for %s", target)
		}
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			if !contentRangeMatchesStart(cr, int64(len(cached.Body)-1)) {
				return f.fetchFull(ctx, target)
			}
		}
		delta, err := readBody(resp)
		if err != nil {
			return nil, "", false, err
		}
		if len(cached.Body)+len(delta)-1 > maxDatSize {
			return nil, "", false, fmt.Errorf("dat body exceeds %d bytes after merge", maxDatSize)
		}
		merged, ok := mergeDelta(cached.Body, delta)
		if !ok {
			// DAT が再生成されたか板が移転した：キャッシュの
			// バイト列は現在のファイルの接頭辞ではない。
			// 捨てて全部取ってくる。
			return f.fetchFull(ctx, target)
		}
		return merged, resp.Header.Get("Last-Modified"), false, nil
	case http.StatusOK:
		full, err := readBody(resp)
		if err != nil {
			return nil, "", false, err
		}
		// 条件付きリクエストへの 200 はフル本文。キャッシュより
		// 短くても採用する（再生成された DAT）：定義上それが
		// 完全な現在のファイルだからである。
		return full, resp.Header.Get("Last-Modified"), false, nil
	case http.StatusForbidden:
		return nil, "", false, ErrForbidden
	case http.StatusNotFound:
		return nil, "", false, ErrNotFound
	default:
		return nil, "", false, fmt.Errorf("fetch dat: unexpected status %s", resp.Status)
	}
}

// fetchFull はバリデータ無しで DAT ファイル全体を GET する。
func (f *Fetcher) fetchFull(ctx context.Context, target string) ([]byte, string, bool, error) {
	req, err := f.newRequest(ctx, target, nil, false)
	if err != nil {
		return nil, "", false, err
	}
	resp, err := f.httpClient().Do(req)
	if err != nil {
		return nil, "", false, fmt.Errorf("fetch dat: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		full, err := readBody(resp)
		if err != nil {
			return nil, "", false, err
		}
		return full, resp.Header.Get("Last-Modified"), false, nil
	case http.StatusForbidden:
		return nil, "", false, ErrForbidden
	case http.StatusNotFound:
		return nil, "", false, ErrNotFound
	default:
		return nil, "", false, fmt.Errorf("fetch dat: unexpected status %s", resp.Status)
	}
}

func (f *Fetcher) newRequest(ctx context.Context, target string, cached *Entry, hasCache bool) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build dat request: %w", err)
	}
	req.Header.Set("User-Agent", f.userAgent())
	if hasCache && cached != nil {
		// 差分取得：最後のキャッシュバイトの後全部。応答は
		// 最後のキャッシュ行を終端した改行から始まり、それを
		// mergeDelta が検証する。
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(cached.Body)-1))
		if cached.LastModified != "" {
			req.Header.Set("If-Modified-Since", cached.LastModified)
		}
	}
	return req, nil
}

// mergeDelta は Range 差分をキャッシュ済み DAT に追加する。
// 差分は最後のキャッシュバイトから始まり、それは最後の
// キャッシュ行を終える改行でなければならない；マージ結果はその重複した
// 最初のバイトを落とす。ok=false は差分がキャッシュと
// 合わないことを意味する。呼び出し側はファイル全体を取り直す必要がある。
func mergeDelta(cached, delta []byte) ([]byte, bool) {
	if len(cached) == 0 {
		return delta, len(delta) > 0
	}
	if len(delta) == 0 || delta[0] != '\n' {
		return nil, false
	}
	if cached[len(cached)-1] != '\n' {
		// キャッシュが行の途中で終わっている（部分書き込みが元の
		// 取得と競合した）。差分の境界は信用できない。
		return nil, false
	}
	merged := make([]byte, 0, len(cached)+len(delta)-1)
	merged = append(merged, cached...)
	merged = append(merged, delta[1:]...)
	return merged, true
}

func contentRangeMatchesStart(header string, wantStart int64) bool {
	h := strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(h), "bytes ") {
		return false
	}
	rest := strings.TrimSpace(h[6:])
	dash := strings.IndexByte(rest, '-')
	if dash <= 0 {
		return false
	}
	start, err := strconv.ParseInt(rest[:dash], 10, 64)
	return err == nil && start == wantStart
}

func readLimited(r io.Reader, limit int64, label string) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", label, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", label, limit)
	}
	return body, nil
}

func readBody(resp *http.Response) ([]byte, error) {
	return readLimited(resp.Body, maxDatSize, "dat body")
}
