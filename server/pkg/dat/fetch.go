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
// 慣習に従っとるで。
const DefaultUserAgent = "Monazilla/1.00 (NanJSync/1.0)"

// DefaultBudget は Fetch 1回が全試行（現行 DAT、oyster
// フォールバック、フル再取得）を通して使える合計時間や。HTTP
// サーバの WriteTimeout は 15s やから、取得はその内側で
// 余裕を持って終わらなあかんのや。
const DefaultBudget = 12 * time.Second

// maxDatSize は DAT ダウンロード1件の上限や。1000レス全部入りの
// DAT はだいたい 1–2 MB や；これは異常な応答を拒否しつつ、
// 余裕はたっぷり残しとるで。
const maxDatSize = 32 << 20

var (
	// ErrForbidden は 5ch（かその CDN）が HTTP 403 でリクエストを
	// 拒否したって意味や。同じネットワークからやり直しても
	// まず助からへん；UI はフォールバックとしてスマホを出すんや。
	ErrForbidden = errors.New("dat fetch forbidden (403)")
	// ErrNotFound は現行 DAT にも oyster アーカイブにもこのスレが
	// 無いって意味や。
	ErrNotFound = errors.New("dat not found")
)

// Result は Fetch の結果や。
type Result struct {
	Thread    *Thread // パース済みコンテンツや
	Raw       []byte  // パース元になった生の DAT バイト列や
	Source    string  // SourceDat か SourceOyster や
	FromCache bool    // コンテンツはキャッシュから来たで（304 の後かもしれん）
	Stale     bool    // 取得が失敗して、代わりにキャッシュのコンテンツが出たやつや
}

// Fetcher は HTTP 越しに DAT ファイルを取ってきて、キャッシュを
// 維持するやつや。取得はオンデマンドのときだけ（ユーザーがスレを
// 開いたとき）で、バックグラウンドのクロールとしては絶対にやらへん。
type Fetcher struct {
	Cache     *Cache
	Client    *http.Client // nil → http.DefaultClient や
	UserAgent string       // "" → DefaultUserAgent や
	Budget    time.Duration

	// MenuURL は板移転の解決に使う BBS メニューの場所を上書きするやつや
	// ("" → DefaultMenuURL)；MenuTTL は取得したメニューと覚えた
	// 板移転をどれだけ信頼するかの上限や（<= 0 → DefaultMenuTTL）。
	// 両方とも主に、テストが短い記憶でモックサーバに解決を
	// 向けられるようにするためにあるんや。
	MenuURL string
	MenuTTL time.Duration

	// WishList 06 以降、bbsmenu_urls 設定はユーザー別やから、
	// フェッチャは設定を自分では読まへん: メニューブラウザは
	// リクエストユーザーの設定値を FetchMenus へ渡すんや。
	// 板移転の解決は内部処理やから、静的な MenuURL か
	// デフォルトメニュー固定で解決するで (誰の設定でもない)。
	// 板移転の解決状態や（bbsmenu.go）。フェッチャはサーバ全体で
	// 共有されてて、取得は並行して走る（新着チェックや）から、
	// この状態は moveMu で守っとるで。
	moveMu   sync.Mutex
	menus    map[string]*menuCacheEntry // メニュー URL ごと：その最後の取得や（WishList 10）
	resolved map[string]resolvedMove
	// lastRelocationBoards は移転解決用メニュー (デフォルト固定)
	// の直近の成功取得や。解決用メニューが死んだときの古い
	// コピーとしてだけ使うんや — ユーザーが閲覧したメニューの
	// 結果はここに入れへん (他人の閲覧が解決先を左右したら
	// あかん、WishList 06 二周目レビュー指摘4)。
	lastRelocationBoards map[string][]Location
	menuInflight         map[string]*menuInflightCall
}

// Service はアプリ層のためにキャッシュとフェッチャを束ねたやつや。
type Service struct {
	Cache   *Cache
	Fetcher *Fetcher
}

func NewService(cache *Cache) *Service {
	return &Service{Cache: cache, Fetcher: &Fetcher{Cache: cache}}
}

// Fetch はキャッシュを使って更新しながら、スレの現在の内容を
// 返すやつや。操作全体はフェッチャのバジェットで制限されとるで。
func (s *Service) Fetch(ctx context.Context, threadURL string) (*Result, error) {
	return s.Fetcher.Fetch(ctx, threadURL)
}

// FetchCached はキャッシュにある DAT だけを返すやつや:
// ネットワークには一切触らへん。キャッシュが無かったら
// (nil, false, nil) を返すから、呼び出し側が普通の Fetch に
// 落とすで。キャッシュの読み取りが失敗したときも同じや —
// キャッシュはベストエフォートやからな。
func (s *Service) FetchCached(ctx context.Context, threadURL string) (*Result, bool, error) {
	return s.Fetcher.FetchCached(ctx, threadURL)
}

// FetchMenus は configuredRaw (リクエストユーザーの
// bbsmenu_urls 設定値、1行に1 URL) の BBS メニューを閲覧形式で
// 返すやつや。使えるエントリが何も無かったら静的な MenuURL、
// 次にデフォルトへフォールバックするで。
// 設定順にメニューごとに1セクションやで（WishList 05；メニュー
// ごとのセクションは WishList 10）。メニューはフェッチャ自身の
// メニューキャッシュから来るんや、板移転の解決が維持しとる
// あのキャッシュやから、閲覧に追加でかかるリクエストはメニュー
// 自身の TTL を超える分だけや。取れんくてキャッシュコピーも無い
// メニューは、呼び出し全体を失敗にせんと失敗セクションとして
// 報告されるんや；全部失敗の結果が何を意味するかは呼び出し側が
// 決めることや。
func (s *Service) FetchMenus(ctx context.Context, configuredRaw string) []MenuSource {
	return s.Fetcher.fetchMenus(ctx, configuredRaw)
}

// MenuBoardSet は設定済み BBS メニューに含まれる板の正規化キー集合を返すで。
// Fetcher の既存メニューキャッシュに乗るため、TTL 内はネットワーク通信せえへん。
func (s *Service) MenuBoardSet(ctx context.Context, configuredRaw string) map[string]bool {
	return s.Fetcher.menuBoardSet(ctx, configuredRaw)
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

// Fetch はスレの DAT を取得するやつや。リクエスト戦略は計画の
// Phase 1 を見てや：改行チェック付きの Range 差分取得、
// If-Modified-Since、アーカイブ済みスレへの oyster フォールバック、
// 差分がおかしそうなときはいつでもフル再取得や。現行 DAT と
// アーカイブの両方が 404 を返したら、板が別のサーバへ移転した
// 可能性が高いんや；ほしたら Fetch は板の現在のホームを1回だけ
// 解決して（bbsmenu.go を見てや）、そこでやり直すで。迂回は
// 透過的や：保存済みのスレ URL — ほんでそれに伴うキャッシュキー — は
// 絶対に変わらへん。
func (f *Fetcher) Fetch(ctx context.Context, threadURL string) (*Result, error) {
	// したらば スレは違う URL 文法と違うエンドポイント（rawmode.cgi）の
	// 下におるんや；5ch の導出より前に専用パスで処理するで。あの導出は
	// ずれた read.cgi 形式を誤読してまうからや（板 = カテゴリ、
	// キー = 板 id になってまう）。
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
		// キャッシュはベストエフォートや：キャッシュ読み取りの失敗が
		// 閲覧をブロックしたらあかんから、素のネットワーク取得に
		// フォールバックするで。
		entry, found, err := f.Cache.Get(ctx, threadURL)
		if err == nil && found && len(entry.Body) > 0 {
			cached, hasCache = entry, true
		}
	}

	// このプロセスで前に移転が解決された板は、現在のホームから
	// 直接取得するで。記憶が効かんようになったら（板がまた移転
	// したんや）記憶は捨てるから、下で解決がもう1回走るんや。
	origLoc := loc
	usedMemory := false
	if moved, ok := f.rememberedLocation(origLoc); ok {
		loc = moved
		usedMemory = true
	}

	body, lastModified, source, notModified, err := f.fetchAt(ctx, loc, &cached, hasCache)
	if err != nil && errors.Is(err, ErrNotFound) {
		// ちょうど失敗した覚えとる移転は忘れて、再解決からも
		// 除外するで（resolveBoardFrom を見てや）。
		excludeHost := ""
		if usedMemory {
			f.forgetLocation(origLoc)
			excludeHost = loc.Host
		}
		if newLoc, moved := f.resolveBoardFrom(ctx, origLoc, excludeHost); moved &&
			(newLoc.Host != loc.Host || newLoc.Scheme != loc.Scheme) {
			// 新しいホームでの最初の取得は無条件や：
			// キャッシュエントリは旧ホームのファイルを表しとるから、
			// そのバリデータをそこで再生したらあかんのや（旧サーバが
			// 発行した If-Modified-Since が新しい方から偽の 304 を
			// 引き出すことがある）し、アーカイブ済みの近道も適用したら
			// あかん（旧ホームでアーカイブされとったスレが新しい方では
			// 現行かもしれん）。キャッシュエントリは下で新しいホームの
			// 本文とバリデータで書き換えるから、後の取得は正しい
			// ファイルに対して差分を取るんや。
			b, lm, src, nm, rerr := f.fetchAt(ctx, newLoc, nil, false)
			if rerr == nil {
				f.rememberLocation(origLoc, newLoc)
				body, lastModified, source, notModified, err = b, lm, src, nm, nil
			} else if errors.Is(rerr, ErrForbidden) {
				err = rerr
			}
		}
	}
	if err != nil {
		if hasCache {
			// 何も出さんよりは、持っとるもんを出すで。
			return &Result{Thread: Parse(cached.Body), Raw: cached.Body, Source: cached.Source, FromCache: true, Stale: true}, nil
		}
		return nil, err
	}

	if notModified && hasCache {
		return &Result{Thread: Parse(cached.Body), Raw: cached.Body, Source: cached.Source, FromCache: true}, nil
	}

	if f.Cache != nil {
		// キャッシュ書き込みの失敗で、うまく取れた本文を捨てたら
		// あかん；キャッシュはベストエフォートや。本文は、板の
		// 新しいホームで取ってきたときでもスレの保存済み URL の下に
		// 保存するで：URL がキャッシュキーのままで、保存された
		// バリデータは今や新しいホームのファイルを表しとる — 後の
		// 取得はどうせそこに解決されるから、差分チェーンの
		// 整合性は保たれるんや。
		_ = f.Cache.Put(ctx, threadURL, body, lastModified, source)
	}
	return &Result{Thread: Parse(body), Raw: body, Source: source}, nil
}

// FetchCached はキャッシュにある DAT だけを返すやつや。Fetch と
// 同じ形の Result を返すけど、ネットワークには一切触らへん:
// 304 のとき Fetch が返すのと同じ中身 (FromCache: true) やで。
// キャッシュが無かったら (nil, false, nil) を返すから、呼び出し側は
// 普通の Fetch に落とすんや。したらばは ParseShitaraba で読むで。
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

// fetchShitaraba は rawmode.cgi 経由で したらば スレを取得するやつや。
// rawmode はスレ全体を1レスポンスで出すんや — 差分形式も無いし、
// 繋ぐ先のアーカイブフォールバックもあらへん — から、取得は
// 無条件 GET 1発や。キャッシュはそれでも保持するで、DAT パスと
// 同じエラー時 stale 挙動のためや：失敗した取得は、何も出さんより
// 最後の正常な本文を出すんや。板移転の解決は 5ch の仕組みやから、
// ここには絶対に適用されへん。
func (f *Fetcher) fetchShitaraba(ctx context.Context, threadURL string, loc ShitarabaLocation) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, f.budget())
	defer cancel()

	var cached Entry
	hasCache := false
	if f.Cache != nil {
		// キャッシュはベストエフォートや。DAT パスとまったく同じやで。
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
				// メンテナンス HTML や空の 200 応答で有効なキャッシュを潰さへん。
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
// 走らせるやつや：まず現行 DAT、DAT が無くなったら oyster
// アーカイブや。ソースがアーカイブのキャッシュエントリは、
// アーカイブから直接始めるで。移転の解決は呼び出し側の仕事や；
// fetchAt は与えられた location から絶対に離れへん。
func (f *Fetcher) fetchAt(ctx context.Context, loc Location, cached *Entry, hasCache bool) (body []byte, lastModified string, source string, notModified bool, err error) {
	target := loc.DatURL()
	source = SourceDat
	if hasCache && cached.Source == SourceOyster {
		target = loc.OysterURL()
		source = SourceOyster
	}
	body, lastModified, notModified, err = f.fetchTarget(ctx, target, cached, hasCache)
	if err != nil && errors.Is(err, ErrNotFound) && source == SourceDat {
		// DAT落ちや：バリデータ無しでアーカイブにフォールバックするで
		// （キャッシュ済みの現行 DAT とは違うファイルやからな）。
		target = loc.OysterURL()
		source = SourceOyster
		body, lastModified, notModified, err = f.fetchTarget(ctx, target, nil, false)
	}
	return body, lastModified, source, notModified, err
}

// fetchTarget は DAT URL に対して条件付き GET を1回やるやつや。
// キャッシュエントリが渡されたら Range + If-Modified-Since を送って、
// 206 差分をマージするで。notModified は 304 を報告するんや。
// 検証に落ちた差分は捨てて、同じ URL のフル取得に置き換えるで
// （それでも呼び出し側のバジェットの内側や）。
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
		// 透明あぼーん等で DAT が縮んで Range が EOF を超えたんや:
		// 古いキャッシュを捨てて全体を取り直すで。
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
			// DAT が再生成されたか板が移転したんや：キャッシュの
			// バイト列は現在のファイルの接頭辞やあらへん。
			// 捨てて全部取ってくるで。
			return f.fetchFull(ctx, target)
		}
		return merged, resp.Header.Get("Last-Modified"), false, nil
	case http.StatusOK:
		full, err := readBody(resp)
		if err != nil {
			return nil, "", false, err
		}
		// 条件付きリクエストへの 200 はフル本文や。キャッシュより
		// 短くても採用するで（再生成された DAT や）：定義上それが
		// 完全な現在のファイルやからな。
		return full, resp.Header.Get("Last-Modified"), false, nil
	case http.StatusForbidden:
		return nil, "", false, ErrForbidden
	case http.StatusNotFound:
		return nil, "", false, ErrNotFound
	default:
		return nil, "", false, fmt.Errorf("fetch dat: unexpected status %s", resp.Status)
	}
}

// fetchFull はバリデータ無しで DAT ファイル全体を GET するやつや。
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
		// 差分取得や：最後のキャッシュバイトの後全部や。応答は
		// 最後のキャッシュ行を終端した改行から始まるで、それを
		// mergeDelta が検証するんや。
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(cached.Body)-1))
		if cached.LastModified != "" {
			req.Header.Set("If-Modified-Since", cached.LastModified)
		}
	}
	return req, nil
}

// mergeDelta は Range 差分をキャッシュ済み DAT に追加するやつや。
// 差分は最後のキャッシュバイトから始まるんや、それは最後の
// キャッシュ行を終える改行でなあかん；マージ結果はその重複した
// 最初のバイトを落とすで。ok=false は差分がキャッシュと
// 合わへんって意味や。呼び出し側はファイル全体を取り直さなあかん。
func mergeDelta(cached, delta []byte) ([]byte, bool) {
	if len(cached) == 0 {
		return delta, len(delta) > 0
	}
	if len(delta) == 0 || delta[0] != '\n' {
		return nil, false
	}
	if cached[len(cached)-1] != '\n' {
		// キャッシュが行の途中で終わっとる（部分書き込みが元の
		// 取得と競合したんや）。差分の境界は信用できん。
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

func readBody(resp *http.Response) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDatSize+1))
	if err != nil {
		return nil, fmt.Errorf("read dat body: %w", err)
	}
	if len(body) > maxDatSize {
		return nil, fmt.Errorf("dat body exceeds %d bytes", maxDatSize)
	}
	return body, nil
}
