package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"html"
	"html/template"
	"log"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
)

func (s *Server) threadLinkSecret() []byte {
	s.linkSecretOnce.Do(func() {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			log.Printf("viewer: リンク署名鍵の生成失敗: %v", err)
			return
		}
		s.linkSecret = key
	})
	return s.linkSecret
}

// signThreadLink はレス内リンク経由の未登録スレ表示を許可するための
// ユーザー＋スレ URL 紐付け HMAC-SHA256 署名（先頭 16 バイトの hex）を返すで。
func (s *Server) signThreadLink(username, threadURL string) string {
	secret := s.threadLinkSecret()
	if len(secret) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(username))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(threadURL))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func (s *Server) verifyThreadLinkSig(username, threadURL, sig string) bool {
	sig = strings.TrimSpace(sig)
	if sig == "" {
		return false
	}
	expected := s.signThreadLink(username, threadURL)
	if expected == "" {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(expected))
}

// menuBoardSetProvider は Fetcher の既存 BBS MENU キャッシュから板集合を
// 取得するためのオプショナルインターフェースや（テストスタブ互換のため分離）。
type menuBoardSetProvider interface {
	MenuBoardSet(ctx context.Context, configuredRaw string) map[string]bool
}

type viewerPost struct {
	Number   int
	NameHTML template.HTML
	// NameLink はこのレスの名前（トリップを除く）の投稿者抽出
	// URL や (WishList 03 / 11)。名前に使えるテキストが無い
	// ときは "" や。あるときは名前の span がそれで包まれるで
	NameLink string
	// TripHTML はトリップ部分（◆…）を描いたやつや
	// (WishList 11)。トリップが無いレスでは空や。名前とは
	// 別項目で、TripLink はトリップ単体の抽出 URL や
	TripHTML template.HTML
	TripLink string
	Mail     string
	// DateHTML はレスの日付/ID 欄をヘッダ行用に描いたやつで、
	// ID / ワッちょい のトークンが抽出リンクになっとる
	// (WishList 03)。renderDateHeader が作るもんで、生のレス
	// データから直接は絶対作らへんで
	DateHTML template.HTML
	// NGName / NGID / NGWatchoi は返信ポップアップからの NG 設定
	// (WishList 25) 用の値や：判定と同じ正規化 (NameKey、
	// SplitHeader の ID / ワッチョイ) で、無いときは "" や
	NGName    string
	NGID      string
	NGWatchoi string
	BodyHTML  template.HTML
	IsNew     bool // この表示の前の既読位置より後に投稿されたレスや
	Depth     int  // ツリー表示のインデント深さや; ツリー表示以外では 0 や
	// Context はツリー表示で新しいレスの隣に出る、グレー表示の
	// アンカー先コピーを示すやつや (ChMate の配置や)。コピーは
	// ページ上の本物のレスやない: id="resN" を持たへん (本物が
	// ページで唯一のそれを保持するから、ジャンプは相変わらず
	// そこに着く) し、ツリー表示の表示済みレス追跡はその id で
	// article を選ぶから、コピーを表示済みに数えることは
	// 絶対あらへんで
	Context bool
	// Aboon は NG で内容を隠したレスや (WishList 22)。番号と
	// 「あぼーんやで」だけを見せて、内容は hidden の div に入れて
	// タップで表示できるで。id="resN" は保つから、ジャンプと
	// 表示済み追跡はそのまま動くで
	Aboon bool
}

type viewerNavLink struct {
	URL   string
	Title string
}

type viewerPageData struct {
	Title  string
	URL    string
	Posts  []viewerPost
	Total  int
	JumpTo int // 読み込み時にジャンプするレス番号や; 0 = ジャンプなしや
	// JumpFragment は "#res<JumpTo>" や (JumpTo が 0 のときは空)。
	// 表示モード切替リンクがそれを持っとるから、切り替えても
	// 位置が生き残る: 通常表示を開くと既読位置が末尾まで書き
	// 戻されるから、その後に要求されたツリー表示は store から
	// 未読の先頭を導けんくなる — 代わりにブラウザ自身の
	// フラグメントジャンプがそのレスに着くんや。全既読スレでは
	// JumpTo は最後のレスで、フラグメントはその着地も切り替え
	// 越しに保つ。template.URL 型なのは "#" がクエリ文字列へ
	// エスケープされんようにするためや; 値はジャンプ先の
	// レス番号だけから作られるで
	JumpFragment template.URL
	Stale        bool
	Archived     bool
	// Full は 1000件いったスレや: もう書き込めへんから DAT落ち
	// 扱いやけど、現行 DAT から取れたもんやから過去ログ倉庫の
	// お知らせとは別に出すで
	Full bool
	// PrevUnread / NextUnread は管理リスト順で未読レスのある
	// 一番近いお気に入りへのリンクや; その側に無いときは nil や
	PrevUnread *viewerNavLink
	NextUnread *viewerNavLink
	// Tree はツリー表示 (レスが返信構造順で、Depth でインデント)
	// のとき true や。既定の時系列表示とはちゃうで
	Tree bool
	// CanPost は書き込みやリンクを出すかどうかや (このサーバーで
	// 書き込みモジュールが有効なとき)
	CanPost bool
	// BoardURL / CanNextThread は次スレ (WishList 17) 用や: 板の
	// トップ URL と、次スレ立てリンクを出すかどうか (5ch の板
	// だけ。したらばはスレ立てに対応しとらん)。
	BoardURL      string
	CanNextThread bool
	// Filter は有効な投稿者抽出や (WishList 03)。ページがスレ
	// 全体を出しとるときは nil や
	Filter *viewerFilterInfo
	// NG はあぼーんした件数や (WishList 22)。あぼーんが無いときは nil や
	NG *viewerNGInfo
	// Message はスレ画面の上の注意バナーや。返信ポップアップからの
	// NG 追加が失敗したとき (WishList 25)、リダイレクト先の URL に
	// message として付けて戻ってきて、ここで見せるで。無いときは空や
	Message string
	// CSRFToken は返信ポップアップからの NG 追加フォーム
	// (WishList 25) 用のトークンや
	CSRFToken string
	// IsFavorite はお気に入り登録済みスレのとき true や。
	// レス内リンク経由で開いた未登録スレでは false になり、既読追跡・
	// 書き込み・AI 要約等の登録済み専用導線を出さへんで。
	IsFavorite bool
	// LinkSig は未登録スレの表示モード切替リンクへ引き継ぐ署名トークン本体や。
	// お気に入り登録済みスレでは空やで。
	LinkSig string
	// CanSummarizeUnread / CanSummarizeAll / SummarizeStart は AI 要約の導線制御や。
	// 未読分のボタンは未読あり・抽出なし・LLM 設定済み・お気に入りのときだけ出す。
	// 全体のボタンは全既読や抽出表示でも（LLM 設定済み・お気に入り・レスありなら）出すで。
	CanSummarizeUnread bool
	CanSummarizeAll    bool
	SummarizeStart     int
	// FontStyle は全体のフォントサイズの断片や (WishList 02)
	FontStyle template.HTML
	Theme     string
}

// viewerFilterInfo はバナー用に有効な投稿者抽出を説明するやつや:
// 何を抽出しとるか、何件マッチしたか、スレ全体への戻り方やで
type viewerFilterInfo struct {
	Label    string // "ID: xxx" / "ﾜｯﾁｮｲ xxx" / "名前: xxx" (板データ由来のラベルや)
	Count    int
	ClearURL string
}

// viewerNGInfo はバナー用に NG であぼーんした件数や (WishList 22)。
// あぼーんが1件も無いときは nil や。
type viewerNGInfo struct {
	Count int
}

var viewerPageTmpl = template.Must(template.New("thread-view").Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}}</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; }
    * { box-sizing: border-box; }
    body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; color: var(--ink); background: #fbf6ee; padding-bottom: 84px; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    /* h1・.notice・.warn のページ規則は削除した（§2.6.2）：
       ベース（theme.go）が同じ項目を決めており、ページ側は
       負けていたためや。.notice の font-size（0.92rem）は
       統一性レビュー F16 で削除した：メッセージの文字サイズは
       全ページ本文サイズに統一する（board.go・newthread.go・
       posting.go・users.go の同規則も同時に外した）。 */
    /* タイトル見出し自体が「5chで開く」リンクや; リンク色やなく
       見出し自身の見た目を保つで。統一性レビュー F10：素の
       h1 a やとベースの a:link（詳細度で勝つ）に負けて題字まで
       リンク色になっとったため、:link／:visited 付きで本文色
       （--ink と同じ inherit）に固定する。リンクらしさは
       hover の下線で示す（ベースの a:hover の地色も効く）。 */
    h1 a, h1 a:link, h1 a:visited { color: inherit; text-decoration: none; }
    h1 a:hover { text-decoration: underline; }
    /* バーのレイアウトはトップレベル画面のタブバーと同じや:
       全リンクが等幅セグメント (flex: 1 1 0) で、存在する
       セグメントが全幅を分け合って、細線で区切られて、横
       スクロールはあらへん。フォントサイズはタブバーと同じ
       0.92rem 固定や（§2.4.7） */
    nav.floatbar { position: fixed; left: 0; right: 0; bottom: 0; z-index: 10; display: flex; flex-wrap: nowrap; background: var(--bar-bg); -webkit-transform: translateZ(0); transform: translateZ(0); padding: 5px; padding-bottom: env(safe-area-inset-bottom); font-size: 0.92rem; }
    nav.floatbar a { flex: 1 1 0; min-width: 0; display: flex; align-items: center; justify-content: center; text-align: center; overflow: hidden; color: var(--accent-strong); font-weight: 700; text-decoration: none; white-space: nowrap; padding: 10px 0; }
    nav.floatbar a + a { border-left: 1px solid var(--line); }
    nav.floatbar a:active { background: var(--bar-pressed); }
    article.post { border: 1px solid var(--line); padding: 10px 14px; margin-bottom: 8px; scroll-margin-top: calc(var(--toolbar-height, 0px) + 8px); }
    article.post.new { background: #fff6d8; border-color: rgba(180, 120, 20, 0.45); }
    /* ツリー表示で新しいレスに付くグレー表示のアンカー先コピー
       や (ChMate の配置): 見て分かる文脈であって、この位置の
       レスやない — フラットなグレー地に muted なテキストと
       破線の縁で、ヘッダの番号/名前もアクセントを失うで */
    article.post.context { background: rgba(107, 98, 88, 0.10); color: var(--muted); border-style: dashed; }
    /* あぼーん表示や (WishList 22): 内容を隠したレスは番号だけ
       残して「あぼーんやで」と出す。文脈コピーと同じく muted な
       見た目やけど、実在のレスやから破線にはせえへん */
    article.post.aboon { background: rgba(107, 98, 88, 0.08); }
    article.post.aboon .post-body { color: var(--muted); }
    /* あぼーんの表示/非表示トグルや: ボタン地を消して点線下線だけ
       の見た目にして、タップできる印にする (返信ポップアップの
       番号ボタンと同じ形や) */
    .aboon-toggle { background: none; border: 0; padding: 0; font: inherit; color: var(--muted); cursor: pointer; text-decoration: underline dotted; text-underline-offset: 2px; }
    .aboon-content[hidden] { display: none; }
    .aboon-content { margin-top: 6px; padding-top: 6px; border-top: 1px dashed var(--line); }
    /* スレ内検索や (WishList 23): タイトル下の検索バーと
       ヒット箇所のハイライトや。mark はライト/ダーク両方で
       読めるよう色を直書きするで */
    /* 検索バーと AI 要約バーの上部固定帯や。本文幅 (.shell) に収めて、
       不透明なテーマ変数 (--bar-bg) で塗ることでスクロールした本文が
       透けて見えへんようにしとる。要約パネルは帯の外（通常フロー）に開くで。 */
    .thread-toolbar { position: sticky; top: 0; z-index: 5; background: var(--bar-bg, var(--panel, #fffbf5)); border-bottom: 1px solid var(--line); padding: 6px 8px; margin-bottom: 10px; }
    .search-bar { display: flex; gap: 8px; align-items: center; margin: 0; }
    .search-bar input[type="search"] { flex: 1; min-width: 0; font: inherit; padding: 8px 10px; border-radius: 8px; border: 1px solid var(--line); background: var(--paper, #fff); color: inherit; }
    .search-bar button { border: 1px solid var(--line); padding: 8px 10px; font: inherit; background: var(--paper, #fff); color: var(--accent); font-weight: 700; cursor: pointer; white-space: nowrap; }
    .search-count { font-size: 0.85rem; color: var(--muted); white-space: nowrap; }
    .summarize-bar { display: flex; gap: 8px; align-items: center; margin: 6px 0 0; flex-wrap: wrap; }
    .summarize-bar button { border: 1px solid var(--line); padding: 6px 12px; font: inherit; font-weight: 700; background: var(--input-bg); color: var(--ink); cursor: pointer; }
    .summarize-bar button:disabled { opacity: 0.6; cursor: default; }
    .summarize-panel { border: 1px solid var(--line); border-left: 4px solid var(--accent); padding: 10px 12px; margin: 0 0 12px; background: var(--panel); scroll-margin-top: calc(var(--toolbar-height, 0px) + 8px); }
    .summarize-panel[hidden] { display: none; }
    .summarize-panel-head { display: flex; align-items: center; gap: 8px; border-bottom: 1px dashed var(--line); padding-bottom: 6px; margin-bottom: 6px; }
    .summarize-panel-title { font-weight: 700; color: var(--ink); }
    .summarize-panel-head button { margin-left: auto; background: none; border: 0; padding: 2px 6px; font: inherit; color: var(--muted); cursor: pointer; }
    .summarize-note { font-size: 0.85rem; color: var(--muted); margin: 0 0 6px; }
    .summarize-note[hidden] { display: none; }
    .summarize-body { white-space: pre-wrap; line-height: 1.6; color: var(--ink); }
    .summarize-body.is-error { color: var(--danger); }
    mark { background: #fde047; color: #1d1a17; scroll-margin-top: calc(var(--toolbar-height, 0px) + 8px); }
    mark.current { background: #f97316; color: #fff; }
    article.post.context .post-head, article.post.context .post-head .num, article.post.context .post-head .name { color: var(--muted); }
    article.post:target { border-color: var(--accent); box-shadow: 0 0 0 2px rgba(15,118,110,0.35); }
    .new-chip { display: inline-block; padding: 0 6px; font-size: 0.72rem; font-weight: 700; vertical-align: 1px; }
    .post-head { font-size: 0.85rem; color: var(--muted); margin-bottom: 6px; word-break: break-all; }
    .post-head .num { font-weight: 700; color: var(--ink); }
    /* レス番号は書き込み有効時は返信ポップアップを開くボタンや
       (WishList 14)。ボタン地を消して span と同じ見た目にし、
       点線下線だけがクリックできる印や。書き込み無効時は
       span のままで、ポップアップもスクリプトも出えへん。
       本文中の >>N リンクは別もんで、#resN へのジャンプの
       ままや (ここは触らへん) */
    .post-head button.num { background: none; border: 0; padding: 0; font: inherit; cursor: pointer; text-decoration: underline dotted; text-underline-offset: 2px; }
    .post-head button.num:active { background: rgba(15, 118, 110, 0.16); }
    /* 返信ポップアップ (WishList 14): フロートバーのすぐ上に
       固定で出る。背景は --paper (ライトでは白) で、ダーク
       でもそのまま読めるで */
    .reply-popup { position: fixed; left: 50%; bottom: 72px; transform: translateX(-50%); z-index: 20; display: flex; gap: 8px; align-items: center; background: var(--paper, #fff); border: 1px solid var(--line); border-radius: 0; padding: 10px 12px; font-size: 0.92rem; max-width: calc(100vw - 16px); flex-wrap: wrap; justify-content: center; }
    .reply-popup[hidden] { display: none; }
    .reply-popup a { color: var(--accent); font-weight: 700; text-decoration: none; padding: 6px 10px; border-radius: 0; background: rgba(15, 118, 110, 0.08); }
    .reply-popup a:active { background: rgba(15, 118, 110, 0.16); }
    .reply-popup button { background: none; border: 0; padding: 6px; font: inherit; color: var(--muted); cursor: pointer; }
    .reply-popup .ng-form { flex-basis: 100%; display: flex; gap: 8px; flex-wrap: wrap; align-items: center; justify-content: center; border-top: 1px dashed var(--line); padding-top: 8px; }
    .reply-popup .ng-form .ng-label { color: var(--muted); font-size: 0.88rem; }
    .reply-popup .ng-btn { color: var(--accent); font-weight: 700; text-decoration: none; padding: 6px 10px; border-radius: 0; background: rgba(15, 118, 110, 0.08); }
    .reply-popup .ng-btn:active { background: rgba(15, 118, 110, 0.16); }
    .reply-popup .ng-btn[hidden] { display: none; }
    /* アンカー先ポップアップ: 返信ポップアップと同じ画面下部
       （フロートバーの上）固定パネルや */
    .anchor-popup { position: fixed; left: 50%; bottom: 72px; transform: translateX(-50%); z-index: 20; display: flex; flex-direction: column; gap: 8px; background: var(--paper, #fff); border: 1px solid var(--line); border-radius: 0; padding: 10px 12px; font-size: 0.92rem; width: min(640px, calc(100vw - 16px)); max-width: calc(100vw - 16px); max-height: min(55vh, 420px); }
    .anchor-popup[hidden] { display: none; }
    .anchor-popup-bar { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; border-bottom: 1px dashed var(--line); padding-bottom: 6px; }
    .anchor-popup-title { font-weight: 700; color: var(--ink); }
    .anchor-popup-bar a { margin-left: auto; color: var(--accent); font-weight: 700; text-decoration: none; padding: 4px 10px; border-radius: 0; background: rgba(15, 118, 110, 0.08); white-space: nowrap; }
    .anchor-popup-bar a:active { background: rgba(15, 118, 110, 0.16); }
    .anchor-popup-bar button { background: none; border: 0; padding: 4px 6px; font: inherit; color: var(--muted); cursor: pointer; }
    .anchor-popup-body { overflow-y: auto; -webkit-overflow-scrolling: touch; min-height: 0; }
    .anchor-popup-body article.post { margin: 0; }
    .anchor-popup-body .num, .anchor-popup-body .aboon-toggle, .anchor-popup-body a.name-link, .anchor-popup-body a.trip-link, .anchor-popup-body a.filter-link, .anchor-popup-body img.thumb { cursor: default; }
    .post-head .name { color: var(--accent); font-weight: 700; }
    /* 名前・トリップ・ID・ワッちょいは個別の抽出リンクや
       (WishList 03 / 11): 項目ごとに点線下線と余白を持たせて、
       どこからどこまでが1つのクリック対象か見て分かるように
       するんや。全部が繋がって反応して見えたらあかんで。
       padding がタップ領域を広げて、margin が隣の項目との
       境界を作る。ヘッダ自身の色は保つから、ヘッダはボタン
       の列やなくヘッダとして読めるままやで */
    .post-head a.name-link, .post-head a.trip-link, .post-head a.filter-link { text-decoration: none; border-bottom: 1px dotted var(--muted); padding: 2px 4px; margin: 0 1px; border-radius: 4px; }
    .post-head a.filter-link, .post-head a.trip-link { color: inherit; }
    .post-head a.name-link:active, .post-head a.trip-link:active, .post-head a.filter-link:active { background: rgba(15, 118, 110, 0.16); }
    .post-body { line-height: 1.65; word-break: break-word; overflow-wrap: anywhere; }
    .post-body a { color: #1d4ed8; }
    /* 画像サムネイルや (WishList 13): 固定枠の中に原寸中継の
       画像を CSS で縮小して入れる。枠の高さが固定やから、
       画像が読み込まれてもレイアウトがずれてツリー表示の
       既読追跡やジャンプ位置が狂うことはあらへんで。
       モザイクは blur + scale (端の透け防止) で、クリックで
       鮮明化、もう1回で原寸を開くんや */
    .thumb-wrap { display: block; width: 160px; height: 120px; margin: 6px 0; overflow: hidden; background: rgba(107, 98, 88, 0.12); }
    .thumb-wrap img.thumb { width: 100%; height: 100%; object-fit: cover; display: block; cursor: pointer; }
    .thumb-wrap img.thumb.blurred { filter: blur(14px); transform: scale(1.15); }
    .tree article.post[data-depth="1"] { margin-left: 14px; }
    .tree article.post[data-depth="2"] { margin-left: 28px; }
    .tree article.post[data-depth="3"] { margin-left: 42px; }
    .tree article.post[data-depth="4"] { margin-left: 56px; }
    .tree article.post[data-depth="5"] { margin-left: 70px; }
    .tree article.post[data-depth="6"] { margin-left: 84px; }
    .tree article.post[data-depth="7"] { margin-left: 98px; }
    .tree article.post[data-depth="8"] { margin-left: 112px; }
    .tree article.post[data-depth="9"] { margin-left: 126px; }
    .tree article.post[data-depth="10"] { margin-left: 140px; }
  </style>
  {{if .JumpTo}}
  <script>
    // URL のフラグメントは読み手が選んだ明示的な着地や (表示
    // モード切替が持ち越す); 下で導くジャンプがそれを上書き
    // したらあかんで
    document.addEventListener('DOMContentLoaded', () => {
      if (window.location.hash) { return; }
      const el = document.getElementById('res{{.JumpTo}}');
      if (el) { el.scrollIntoView(); }
    });
  </script>
  {{end}}
</head>
<body>
  <main class="shell{{if .Tree}} tree{{end}}">
    <!-- ヘッダナビはあらへん: 常時表示のフロートバーが一覧 /
         隣 / モード / 書き込みのリンクを持っとるから、ページの
         上部はタイトルだけや。タイトル自体が「5chで開く」
         リンクで、ヘッダのリンクと同じ target/rel を持ち、
         h1 は id="top" を持つ — フロートバーの ↑ 先頭や の
         ターゲットで、ページにちょうど1つやで -->
    <h1 id="top"><a href="{{.URL}}" target="_blank" rel="noopener">{{.Title}}</a></h1>
    {{if not .Filter}}<p class="sub">{{if .Tree}}ツリー表示やで{{else}}通常表示やで{{end}}</p>{{end}}
    {{if .Stale}}<p class="notice warn">新しいの取れんかったから、キャッシュ出しとるで</p>{{end}}
    {{if .Archived}}<p class="notice notice-state">このスレは DAT落ちしとるから、過去ログ倉庫から持ってきたで</p>{{end}}
    {{if .Full}}<p class="notice notice-state">このスレは1000件いったで。もう書き込めへんわ</p>{{end}}
    {{if .Message}}<p class="notice" id="thread-message">{{.Message}}</p>{{end}}
    {{if .Filter}}<p class="notice notice-state">{{.Filter.Label}} のレスだけ出してるで（{{.Filter.Count}}件） <a href="{{.Filter.ClearURL}}">抽出やめる</a></p>{{end}}
    {{if .NG}}<p class="notice notice-state">{{.NG.Count}}件あぼーんしたで</p>{{end}}
    <div class="thread-toolbar" id="thread-toolbar">
      <div class="search-bar">
        <input type="search" id="thread-search" placeholder="スレ内検索やで" aria-label="スレ内検索">
        <span class="search-count" id="thread-search-count"></span>
        <button type="button" id="thread-search-prev">前へ</button>
        <button type="button" id="thread-search-next">次へ</button>
      </div>
      {{if or .CanSummarizeUnread .CanSummarizeAll}}
      <div class="summarize-bar">
        {{if .CanSummarizeUnread}}<button type="button" id="summarize-btn" class="summarize-trigger" data-mode="unread" data-url="{{.URL}}" data-start="{{.SummarizeStart}}">未読分を AI 要約するで</button>{{end}}
        {{if .CanSummarizeAll}}<button type="button" id="summarize-all-btn" class="summarize-trigger" data-mode="all" data-url="{{.URL}}">スレ全体を AI 要約するで</button>{{end}}
      </div>
      {{end}}
    </div>
    <script>
      // 固定帯の実高さを --toolbar-height に入れて、初期ジャンプ・#resN 着地・
      // ツリー表示の既読追跡（IntersectionObserver）の余白に使うで。
      (() => {
        const toolbar = document.getElementById('thread-toolbar');
        if (!toolbar) { return; }
        let lastHeight = -1;
        const syncHeight = () => {
          const h = Math.ceil(toolbar.getBoundingClientRect().height);
          if (h === lastHeight) { return; }
          lastHeight = h;
          document.documentElement.style.setProperty('--toolbar-height', h + 'px');
          window.dispatchEvent(new CustomEvent('nanjsync:toolbar-resize', { detail: { height: h } }));
        };
        syncHeight();
        if ('ResizeObserver' in window) {
          new ResizeObserver(syncHeight).observe(toolbar);
        }
        window.addEventListener('resize', syncHeight);
        window.addEventListener('load', syncHeight);
        window.addEventListener('pageshow', syncHeight);
      })();
    </script>
    {{if or .CanSummarizeUnread .CanSummarizeAll}}
    <section id="summarize-panel" class="panel summarize-panel" hidden aria-live="polite">
      <div class="summarize-panel-head">
        <span id="summarize-panel-title" class="summarize-panel-title">AI 要約</span>
        <button type="button" id="summarize-close" aria-label="閉じる">✕</button>
      </div>
      <p id="summarize-note" class="summarize-note" hidden></p>
      <div id="summarize-body" class="summarize-body"></div>
    </section>
    {{end}}
    {{range .Posts}}
    <article class="post{{if .IsNew}} new{{end}}{{if .Context}} context{{end}}{{if .Aboon}} aboon{{end}}"{{if not .Context}} id="res{{.Number}}"{{end}} data-depth="{{.Depth}}">
      {{if .Aboon}}
      <div class="post-head"><span class="num">{{.Number}}</span></div>
      <div class="post-body"><button type="button" class="aboon-toggle">あぼーんやで</button></div>
      <div class="aboon-content" hidden>
        <div class="post-head"><button type="button" class="num" data-res="{{.Number}}" data-ng-name="{{.NGName}}" data-ng-id="{{.NGID}}" data-ng-watchoi="{{.NGWatchoi}}">{{.Number}}</button>{{if .IsNew}} <span class="new-chip">新着</span>{{end}} {{if .NameLink}}<a class="name-link" href="{{.NameLink}}"><span class="name">{{.NameHTML}}</span></a>{{else}}<span class="name">{{.NameHTML}}</span>{{end}}{{if .TripLink}} <a class="trip-link" href="{{.TripLink}}">{{.TripHTML}}</a>{{end}}{{if .Mail}} [{{.Mail}}]{{end}} {{.DateHTML}}</div>
        <div class="post-body">{{.BodyHTML}}</div>
      </div>
      {{else}}
      <div class="post-head"><button type="button" class="num" data-res="{{.Number}}" data-ng-name="{{.NGName}}" data-ng-id="{{.NGID}}" data-ng-watchoi="{{.NGWatchoi}}">{{.Number}}</button>{{if .IsNew}} <span class="new-chip">新着</span>{{end}} {{if .NameLink}}<a class="name-link" href="{{.NameLink}}"><span class="name">{{.NameHTML}}</span></a>{{else}}<span class="name">{{.NameHTML}}</span>{{end}}{{if .TripLink}} <a class="trip-link" href="{{.TripLink}}">{{.TripHTML}}</a>{{end}}{{if .Mail}} [{{.Mail}}]{{end}} {{.DateHTML}}</div>
      <div class="post-body">{{.BodyHTML}}</div>
      {{end}}
    </article>
    {{end}}
    <!-- フロートバーの ↓ 末尾や リンクは #bottom を狙う; マーカーは
         最後のレスの後に残る。以前それを持っとったインラインの
         下部ナビはもうあらへんけどな (常時表示バーで冗長に
         なったんや) -->
    <span id="bottom"></span>
  </main>
  <nav class="floatbar"><a href="/">← 一覧やで</a>{{if .PrevUnread}}<a href="/thread?url={{urlquery .PrevUnread.URL}}" title="{{.PrevUnread.Title}}">← 前の未読や</a>{{end}}{{if .Tree}}<a href="/thread?url={{urlquery .URL}}&view=normal{{if .LinkSig}}&sig={{urlquery .LinkSig}}{{end}}{{.JumpFragment}}">通常表示やで</a>{{else}}<a href="/thread?url={{urlquery .URL}}&view=tree{{if .LinkSig}}&sig={{urlquery .LinkSig}}{{end}}{{.JumpFragment}}">ツリー表示やで</a>{{end}}{{if .NextUnread}}<a href="/thread?url={{urlquery .NextUnread.URL}}" title="{{.NextUnread.Title}}">次の未読や →</a>{{end}}{{if .CanPost}}<a href="/threads/post?url={{urlquery .URL}}">書き込みや</a>{{end}}{{if .CanNextThread}}<a href="/threads/new?board={{urlquery .BoardURL}}&next={{urlquery .URL}}">次スレや</a>{{end}}<a href="#top">↑ 先頭や</a><a href="#bottom">↓ 末尾や</a></nav>
  <script>
    // 画像サムネイルのクリックや (WishList 13): モザイク中は
    // 鮮明化、鮮明化後は原寸を新規タブで開くんや。取得に
    // 失敗したサムネイルは枠ごと隠す (壊れた画像アイコンを
    // 並べへんためや; リンク自体は本文に残っとる)。
    // error イベントはバブルせえへんから capture で拾うで
    (() => {
      document.addEventListener('click', (event) => {
        const img = event.target.closest('img.thumb');
        if (!img) { return; }
        if (img.closest('#anchor-popup-body')) { return; }
        event.preventDefault();
        if (img.classList.contains('blurred')) {
          img.classList.remove('blurred');
        } else if (img.dataset.full) {
          window.open(img.dataset.full, '_blank', 'noopener');
        }
      });
      document.addEventListener('error', (event) => {
        const img = event.target;
        if (img && img.classList && img.classList.contains('thumb')) {
          const wrap = img.closest('.thumb-wrap');
          if (wrap) { wrap.style.display = 'none'; }
        }
      }, true);
    })();
  </script>
  <script>
    (() => {
      document.addEventListener('click', (event) => {
        const btn = event.target.closest('.aboon-toggle');
        if (!btn) { return; }
        if (btn.closest('#anchor-popup-body')) { return; }
        const article = btn.closest('article.post.aboon');
        if (!article) { return; }
        const content = article.querySelector('.aboon-content');
        if (!content) { return; }
        const wasHidden = content.hidden;
        content.hidden = !wasHidden;
        btn.textContent = wasHidden ? '隠すで' : 'あぼーんやで';
      });
    })();
  </script>
  <script>
    (() => {
      const input = document.getElementById('thread-search');
      const countEl = document.getElementById('thread-search-count');
      const prevBtn = document.getElementById('thread-search-prev');
      const nextBtn = document.getElementById('thread-search-next');
      if (!input || !countEl || !prevBtn || !nextBtn) { return; }
      let marks = [];
      let current = -1;
      const clearMarks = () => {
        for (const mark of marks) {
          const parent = mark.parentNode;
          if (!parent) { continue; }
          parent.replaceChild(document.createTextNode(mark.textContent), mark);
          parent.normalize();
        }
        marks = [];
        current = -1;
      };
      const updateCount = () => {
        if (!input.value) {
          countEl.textContent = '';
        } else if (marks.length === 0) {
          countEl.textContent = '0件や';
        } else {
          countEl.textContent = marks.length + '件ヒット (' + (current + 1) + '/' + marks.length + '件目)';
        }
      };
      const showCurrent = (scroll) => {
        for (const mark of marks) { mark.classList.remove('current'); }
        if (current < 0 || current >= marks.length) { return; }
        const mark = marks[current];
        mark.classList.add('current');
        if (scroll) { mark.scrollIntoView({ block: 'center' }); }
        updateCount();
      };
      const step = (delta) => {
        if (marks.length === 0) { return; }
        current = (current + delta + marks.length) % marks.length;
        showCurrent(true);
      };
      const runSearch = () => {
        clearMarks();
        const query = input.value;
        if (!query) { updateCount(); return; }
        const found = [];
        const articles = document.querySelectorAll('main.shell article.post');
        for (const article of articles) {
          if (article.classList.contains('context')) { continue; }
          const resMatch = article.id.match(/^res(\d+)$/);
          if (!resMatch) { continue; }
          const resNum = parseInt(resMatch[1], 10);
          const bodies = article.querySelectorAll(':scope > .post-body');
          for (const body of bodies) {
            const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
            const nodes = [];
            let node = walker.nextNode();
            while (node) {
              if (!node.parentNode.closest('button')) { nodes.push(node); }
              node = walker.nextNode();
            }
            for (const textNode of nodes) {
              const text = textNode.nodeValue;
              const starts = [];
              let from = 0;
              let idx = text.indexOf(query, from);
              while (idx !== -1) {
                starts.push(idx);
                from = idx + query.length;
                idx = text.indexOf(query, from);
              }
              for (let i = starts.length - 1; i >= 0; i--) {
                const range = document.createRange();
                range.setStart(textNode, starts[i]);
                range.setEnd(textNode, starts[i] + query.length);
                const mark = document.createElement('mark');
                range.surroundContents(mark);
                found.push({ res: resNum, mark: mark });
              }
            }
          }
        }
        found.sort((a, b) => {
          if (a.res !== b.res) { return a.res - b.res; }
          const pos = a.mark.compareDocumentPosition(b.mark);
          if (pos & Node.DOCUMENT_POSITION_FOLLOWING) { return -1; }
          if (pos & Node.DOCUMENT_POSITION_PRECEDING) { return 1; }
          return 0;
        });
        marks = found.map((item) => item.mark);
        if (marks.length > 0) {
          current = 0;
          showCurrent(true);
        } else {
          updateCount();
        }
      };
      input.addEventListener('input', (event) => {
        if (event.isComposing) { return; }
        runSearch();
      });
      input.addEventListener('compositionend', runSearch);
      input.addEventListener('keydown', (event) => {
        if (event.key === 'Enter') {
          event.preventDefault();
          step(1);
        }
      });
      prevBtn.addEventListener('click', () => step(-1));
      nextBtn.addEventListener('click', () => step(1));
    })();
  </script>
  <script>
    // iOS WebKit (Safari も iOS Chrome も同じや) は、最初の
    // フラグメントやスクリプトのジャンプの後、読み手が1回
    // スクロールするまでこの position:fixed バーを未描画の
    // ままにすることがある — 手動スクロールが再描画の
    // トリガーになっとったんや。代わりに、読み込みが落ち着いた
    // らそのトリガーを供給する: バーの transform を等価な
    // 表記に切り替えてレイアウトを読むことで合成レイヤーが
    // 再ラスタライズされて、それからプロパティをスタイル
    // シートに返す。このスクリプトはバーの後ろに座って、
    // DOMContentLoaded リスナーをジャンプスクリプトの後で
    // 登録して、二重のアニメーションフレームでジャンプの
    // スクロールが先に落ち着くから、2つが競合することは
    // あらへん; URL にフラグメントがある場合も、フレームが
    // 走る頃にはブラウザ自身のジャンプは終わっとる。pageshow は
    // 戻る/進むキャッシュをカバーして、visualViewport の
    // リサイズはバーの下でブラウザツールバーが伸び縮みする
    // のをカバーするで
    (() => {
      const bar = document.querySelector('nav.floatbar');
      if (!bar) { return; }
      let scheduled = false;
      const repaint = () => {
        if (scheduled) { return; }
        scheduled = true;
        requestAnimationFrame(() => {
          requestAnimationFrame(() => {
            scheduled = false;
            bar.style.transform = 'translate3d(0, 0, 0)';
            void bar.offsetHeight;
            bar.style.transform = '';
          });
        });
      };
      document.addEventListener('DOMContentLoaded', repaint);
      window.addEventListener('load', repaint);
      window.addEventListener('pageshow', repaint);
      if (window.visualViewport) {
        window.visualViewport.addEventListener('resize', repaint);
      }
    })();
  </script>
  {{if and .Tree .IsFavorite}}
  <script>
    // ツリー表示: 実際に画面に届いたレスを覚えて一番大きい
    // やつを報告する。そうしたら表示された分ちょうどが既読に
    // なる — ChMate の既読の付け方や。ツリー表示のサーバー側
    // 書き戻しはわざと既読位置に触らへん (レスが並び替わっとる
    // ときは開くことは読むことやない); 代わりに進めるのが
    // このスクリプトで、JavaScript が無かったら前と同じく
    // 何も進まへん。ツリー順では表示番号は連続せえへんけど、
    // 既読位置は1つの数字やから、報告された最大値がそこまでの
    // 全部を代表する — ChMate がやるのと同じ数値位置の
    // トレードオフや。報告は pagehide と ページが隠れたとき
    // (モバイルブラウザが遷移時に保証するパスや) に、スクロール
    // 中は間引いて、sendBeacon と keepalive fetch の両方で出る
    // から、ページを離れるのがブロックされることはあらへんで
    (() => {
      if (!('IntersectionObserver' in window)) { return; }
      const threadURL = new URLSearchParams(window.location.search).get('url');
      if (!threadURL) { return; }
      let maxSeen = 0;
      let dirty = false;
      let timer = null;
      const report = () => {
        if (!dirty || maxSeen <= 0) { return; }
        dirty = false;
        const csrfMatch = document.cookie.match(/(?:^|; )nanjsync_csrf=([^;]*)/);
        const params = new URLSearchParams({ url: threadURL, seen: String(maxSeen), csrf: csrfMatch ? decodeURIComponent(csrfMatch[1]) : '' });
        // iOS Chrome (WKWebView) では pagehide 時の sendBeacon が
        // 届かへんことがあるから、keepalive fetch も一緒に送るで。
        // /threads/viewed は最大値マージで冪等やから二重送信は無害や。
        if (navigator.sendBeacon) { navigator.sendBeacon('/threads/viewed', params); }
        if (window.fetch) {
          window.fetch('/threads/viewed', { method: 'POST', body: params, keepalive: true }).catch(() => {});
        }
      };
      const schedule = () => {
        if (timer !== null) { return; }
        timer = window.setTimeout(() => { timer = null; report(); }, 3000);
      };
      const noteSeen = (el) => {
        const n = parseInt(el.id.replace('res', ''), 10);
        if (!isNaN(n) && n > maxSeen) {
          maxSeen = n;
          dirty = true;
          schedule();
        }
      };
      const readToolbarHeight = () => {
        const raw = window.getComputedStyle(document.documentElement).getPropertyValue('--toolbar-height');
        const parsed = parseFloat(raw);
        return Number.isFinite(parsed) && parsed > 0 ? Math.ceil(parsed) : 0;
      };
      const posts = document.querySelectorAll('article.post[id^="res"]');
      let observer = null;
      let observedTopMargin = -1;
      // 固定帯の下に隠れただけのレスを既読に数えへんよう、観測範囲の
      // 上端から --toolbar-height を差し引いて observer を組むで。
      const rebuildObserver = () => {
        const topMargin = readToolbarHeight();
        if (observer && topMargin === observedTopMargin) { return; }
        if (observer) { observer.disconnect(); }
        observedTopMargin = topMargin;
        observer = new IntersectionObserver((entries) => {
          for (const entry of entries) {
            if (entry.isIntersecting) { noteSeen(entry.target); }
          }
        }, { rootMargin: (-topMargin) + 'px 0px 0px 0px' });
        posts.forEach((el) => observer.observe(el));
      };
      rebuildObserver();
      window.addEventListener('nanjsync:toolbar-resize', rebuildObserver);
      // 戻るボタン (や任意の遷移) で離れると pagehide が発火
      // して、sendBeacon はページのアンロード中でも届く —
      // その時点までの読みが報告されるで
      window.addEventListener('pagehide', report);
      document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'hidden') { report(); }
      });
      // 戻るボタンで戻ってくると、このページは戻る/進む
      // キャッシュからスクリプト状態 (maxSeen、observer) が
      // そのままで復元される — 追跡はそのまま再開や。けど
      // フリーズ前に間引かれた報告がまだ保留中かもしれんし、
      // 復元されたスクロール位置が画面にあるものの真実の
      // 出所や: それに対して見えるレスを再確認して、保留中の
      // もんを全部流すで
      window.addEventListener('pageshow', (event) => {
        if (!event.persisted) { return; }
        const topOffset = readToolbarHeight();
        posts.forEach((el) => {
          const rect = el.getBoundingClientRect();
          if (rect.bottom > topOffset && rect.top < window.innerHeight) { noteSeen(el); }
        });
        if (timer !== null) { window.clearTimeout(timer); timer = null; }
        report();
      });
    })();
  </script>
  {{end}}
  <div id="reply-popup" class="reply-popup" hidden>
    {{if .CanPost}}<span>レス <span id="reply-popup-num"></span> に返信するで</span>
    <a id="reply-popup-reply" href="#">返信</a>
    <a id="reply-popup-quote" href="#">引用返信</a>{{else}}<span>レス <span id="reply-popup-num"></span></span>{{end}}
    <button type="button" id="reply-popup-close" aria-label="閉じる">✕</button>
    <form id="reply-popup-ng-form" method="post" action="/settings/ng/add" class="ng-form">
      <input type="hidden" name="csrf" value="{{.CSRFToken}}">
      <input type="hidden" name="kind" id="reply-popup-ng-kind" value="">
      <input type="hidden" name="value" id="reply-popup-ng-value" value="">
      <input type="hidden" name="return_to" id="reply-popup-ng-return" value="">
      <span class="ng-label">このレスを NG にするで</span>
      <button type="submit" class="ng-btn" id="reply-popup-ng-name" data-kind="name">ネームを NG</button>
      <button type="submit" class="ng-btn" id="reply-popup-ng-id" data-kind="id">ID を NG</button>
      <button type="submit" class="ng-btn" id="reply-popup-ng-watchoi" data-kind="watchoi">ワッチョイを NG</button>
    </form>
  </div>
  <div id="anchor-popup" class="anchor-popup" hidden role="dialog" aria-label="アンカー先レス">
    <div class="anchor-popup-bar">
      <span class="anchor-popup-title">レス <span id="anchor-popup-num"></span></span>
      <a id="anchor-popup-jump" href="#">そのレスへ移動</a>
      <button type="button" id="anchor-popup-close" aria-label="閉じる">✕</button>
    </div>
    <div id="anchor-popup-body" class="anchor-popup-body"></div>
  </div>
  <script>
    (() => {
      const popup = document.getElementById('reply-popup');
      if (!popup) { return; }
      const numLabel = document.getElementById('reply-popup-num');
      const replyLink = document.getElementById('reply-popup-reply');
      const quoteLink = document.getElementById('reply-popup-quote');
      const threadURL = new URLSearchParams(window.location.search).get('url');
      if (!threadURL) { return; }
      const close = () => { popup.hidden = true; };
      document.getElementById('reply-popup-close').addEventListener('click', close);
      const ngForm = document.getElementById('reply-popup-ng-form');
      const ngKind = document.getElementById('reply-popup-ng-kind');
      const ngValue = document.getElementById('reply-popup-ng-value');
      const ngReturn = document.getElementById('reply-popup-ng-return');
      const ngBtns = {
        name: document.getElementById('reply-popup-ng-name'),
        id: document.getElementById('reply-popup-ng-id'),
        watchoi: document.getElementById('reply-popup-ng-watchoi'),
      };
      const setNGButton = (btn, label, value) => {
        if (!btn) { return; }
        if (!value) { btn.hidden = true; return; }
        btn.hidden = false;
        const short = value.length > 18 ? value.slice(0, 18) + '…' : value;
        btn.textContent = label + '「' + short + '」を NG';
        btn.dataset.value = value;
      };
      if (ngForm) {
        ngForm.addEventListener('click', (event) => {
          const b = event.target.closest('.ng-btn');
          if (!b || b.hidden) { return; }
          ngKind.value = b.dataset.kind;
          ngValue.value = b.dataset.value || '';
        });
      }
      document.addEventListener('click', (event) => {
        const btn = event.target.closest('button.num');
        if (btn) {
          if (btn.closest('#anchor-popup-body')) { return; }
          const ap = document.getElementById('anchor-popup');
          if (ap) { ap.hidden = true; }
          const n = btn.dataset.res;
          if (numLabel) { numLabel.textContent = n; }
          {{if .CanPost}}if (replyLink && quoteLink) {
            const base = '/threads/post?url=' + encodeURIComponent(threadURL) + '&reply=' + encodeURIComponent(n);
            replyLink.href = base;
            quoteLink.href = base + '&quote=1';
          }{{end}}
          setNGButton(ngBtns.name, 'ネーム', btn.dataset.ngName);
          setNGButton(ngBtns.id, 'ID', btn.dataset.ngId);
          setNGButton(ngBtns.watchoi, 'ワッチョイ', btn.dataset.ngWatchoi);
          if (ngReturn) {
            const params = new URLSearchParams(window.location.search);
            params.delete('message');
            const qs = params.toString();
            ngReturn.value = window.location.pathname + (qs ? '?' + qs : '') + '#res' + n;
          }
          popup.hidden = false;
          return;
        }
        if (!event.target.closest('#reply-popup')) { close(); }
      });
      document.addEventListener('keydown', (event) => {
        if (event.key === 'Escape') { close(); }
      });
    })();
  </script>
  <script>
    // アンカー先ポップアップや: 本文中の >>N をタップ/クリックしたら
    // 参照先の article#resN を複製して画面下部に表示する。複製側では
    // id を除去してページ内唯一性と既読追跡を保ち、対話要素も表示専用に
    // 無効化するで（動作するのはポップアップ内の >>N と「そのレスへ移動」だけや）。
    (() => {
      const popup = document.getElementById('anchor-popup');
      const numEl = document.getElementById('anchor-popup-num');
      const jumpEl = document.getElementById('anchor-popup-jump');
      const closeBtn = document.getElementById('anchor-popup-close');
      const bodyEl = document.getElementById('anchor-popup-body');
      if (!popup || !numEl || !jumpEl || !closeBtn || !bodyEl) { return; }

      const close = () => {
        popup.hidden = true;
        bodyEl.textContent = '';
      };

      const sanitizeClone = (source) => {
        const clone = source.cloneNode(true);
        clone.removeAttribute('id');
        clone.removeAttribute('data-depth');
        clone.classList.remove('context');
        clone.querySelectorAll('[id]').forEach((el) => el.removeAttribute('id'));

        if (clone.classList.contains('aboon')) {
          clone.querySelectorAll('.aboon-content').forEach((el) => el.remove());
          const toggle = clone.querySelector('.aboon-toggle');
          if (toggle) { toggle.textContent = 'あぼーんやで'; }
        }

        clone.querySelectorAll('button').forEach((btn) => {
          const span = document.createElement('span');
          span.className = btn.className;
          span.textContent = btn.textContent;
          btn.replaceWith(span);
        });

        clone.querySelectorAll('a').forEach((a) => {
          const href = a.getAttribute('href') || '';
          if (/^#res\d+$/.test(href)) { return; }
          a.removeAttribute('href');
          a.removeAttribute('target');
          a.removeAttribute('rel');
          a.setAttribute('aria-disabled', 'true');
        });

        clone.querySelectorAll('img.thumb').forEach((img) => {
          img.removeAttribute('data-full');
        });

        return clone;
      };

      const open = (num) => {
        const source = document.querySelector('main.shell article.post#res' + num);
        if (!source) { return false; }
        const rp = document.getElementById('reply-popup');
        if (rp) { rp.hidden = true; }
        numEl.textContent = num;
        jumpEl.setAttribute('href', '#res' + num);
        bodyEl.textContent = '';
        bodyEl.appendChild(sanitizeClone(source));
        bodyEl.scrollTop = 0;
        popup.hidden = false;
        return true;
      };

      closeBtn.addEventListener('click', close);
      jumpEl.addEventListener('click', close);

      document.addEventListener('click', (event) => {
        const link = event.target.closest('.post-body a[href^="#res"]');
        if (link) {
          const href = link.getAttribute('href') || '';
          const m = href.match(/^#res(\d+)$/);
          if (m && open(m[1])) {
            event.preventDefault();
            return;
          }
          close();
          return;
        }
        if (!event.target.closest('#anchor-popup')) { close(); }
      });

      document.addEventListener('keydown', (event) => {
        if (event.key === 'Escape') { close(); }
      });
    })();
  </script>
  <script>
    // スレ画面の上のお知らせメッセージ（NG追加の失敗など）は一時的な
    // もんやから、8秒たったらフェードして消えるで。DAT落ち・1000件・
    // 抽出中・あぼーん件数などの状態バナーは消えへん。
    (() => {
      ` + stripMessageQueryJS + `
      const el = document.getElementById('thread-message');
      if (!el) { return; }
      setTimeout(() => {
        el.style.transition = 'opacity 0.5s';
        el.style.opacity = '0';
        setTimeout(() => el.remove(), 500);
      }, 8000);
    })();
  </script>
  <script>
    // 戻るボタンで bfcache から復元されたとき、設定で変えたテーマと
    // フォントサイズを描き直すで (M1 案 B-1)。スレ画面はわざと
    // no-store にしてへんから、復元された HTML は古いテーマのまま
    // なんや。ツリー表示の条件の中やなく無条件に置くで：通常表示でも
    // 効かせなあかんからな。fetch が失敗したら古いまま（エラー表示なし）。
    // テーマは保存値 (auto 含む) をそのまま data-theme に入れるんや：
    // 実効値に解決したら auto の端末追従が死ぬからな。
    (() => {
      window.addEventListener('pageshow', (event) => {
        if (!event.persisted) { return; }
        fetch('/settings/theme', { cache: 'no-store' }).then((res) => {
          if (!res.ok) { return null; }
          return res.json();
        }).then((data) => {
          if (!data) { return; }
          if (data.theme) { document.documentElement.setAttribute('data-theme', data.theme); }
          const style = document.getElementById('font-scale-style');
          if (style && data.font_size_percent) {
            style.textContent = 'html { font-size: ' + data.font_size_percent + '%; }';
          }
        }).catch(() => {});
      });
    })();
  </script>
  {{if or .CanSummarizeUnread .CanSummarizeAll}}
  <script>
    (() => {
      const triggers = Array.from(document.querySelectorAll('.summarize-trigger'));
      const panel = document.getElementById('summarize-panel');
      const titleEl = document.getElementById('summarize-panel-title');
      const closeBtn = document.getElementById('summarize-close');
      const noteEl = document.getElementById('summarize-note');
      const bodyEl = document.getElementById('summarize-body');
      if (triggers.length === 0 || !panel || !titleEl || !closeBtn || !noteEl || !bodyEl) { return; }

      let pollTimer = null;
      let activeSeq = 0;
      const setDisabled = (disabled) => {
        for (const b of triggers) { b.disabled = disabled; }
      };
      const modeTitle = (mode) => (mode === 'all' ? 'スレ全体の AI 要約' : '未読分の AI 要約');
      const stopPoll = () => {
        if (pollTimer !== null) {
          window.clearTimeout(pollTimer);
          pollTimer = null;
        }
      };
      const showError = (message) => {
        stopPoll();
        setDisabled(false);
        noteEl.hidden = true;
        noteEl.textContent = '';
        bodyEl.classList.add('is-error');
        bodyEl.textContent = message;
        panel.hidden = false;
      };
      const readCSRF = () => {
        const m = document.cookie.match(/(?:^|; )nanjsync_csrf=([^;]*)/);
        return m ? decodeURIComponent(m[1]) : '{{.CSRFToken}}';
      };

      const poll = (jobID, fallbackMode, seq) => {
        window.fetch('/threads/summarize/status?job_id=' + encodeURIComponent(jobID), {
          credentials: 'same-origin',
          cache: 'no-store',
        }).then((res) => res.json().then((data) => ({ ok: res.ok, data }))).then(({ ok, data }) => {
          if (seq !== activeSeq) { return; }
          if (!ok || !data) {
            showError((data && data.error) ? data.error : '要約状態の取得に失敗したわ');
            return;
          }
          const mode = data.mode || fallbackMode;
          titleEl.textContent = modeTitle(mode);
          if (data.truncated) {
            noteEl.hidden = false;
            if (mode === 'all') {
              noteEl.textContent = '全 ' + (data.total_posts || 0) + ' 件のうち、新しい ' + (data.used_posts || 0) + ' 件が対象やで';
            } else {
              noteEl.textContent = '未読 ' + (data.total_unread || 0) + ' 件のうち、新しい ' + (data.used_posts || 0) + ' 件が対象やで';
            }
          } else {
            noteEl.hidden = true;
            noteEl.textContent = '';
          }
          if (data.status === 'running') {
            bodyEl.classList.remove('is-error');
            bodyEl.textContent = '要約を生成中やで…';
            pollTimer = window.setTimeout(() => poll(jobID, mode, seq), 2000);
            return;
          }
          stopPoll();
          setDisabled(false);
          if (data.status === 'done') {
            bodyEl.classList.remove('is-error');
            bodyEl.textContent = data.summary || '';
          } else {
            bodyEl.classList.add('is-error');
            bodyEl.textContent = data.error || 'AI 要約に失敗したわ';
          }
        }).catch(() => {
          if (seq !== activeSeq) { return; }
          showError('要約状態の取得に失敗したわ');
        });
      };

      for (const btn of triggers) {
        btn.addEventListener('click', () => {
          const seq = ++activeSeq;
          const mode = btn.dataset.mode === 'all' ? 'all' : 'unread';
          stopPoll();
          setDisabled(true);
          titleEl.textContent = modeTitle(mode);
          panel.hidden = false;
          noteEl.hidden = true;
          noteEl.textContent = '';
          bodyEl.classList.remove('is-error');
          bodyEl.textContent = '要約ジョブを開始しとるで…';
          panel.scrollIntoView({ block: 'start' });

          const csrf = readCSRF();
          const params = new URLSearchParams({
            url: btn.dataset.url || '',
            mode,
            csrf,
          });
          if (mode === 'unread') {
            params.set('start', btn.dataset.start || '');
          }
          window.fetch('/threads/summarize', {
            method: 'POST',
            credentials: 'same-origin',
            headers: {
              'Content-Type': 'application/x-www-form-urlencoded',
              'X-CSRF-Token': csrf,
            },
            body: params.toString(),
          }).then((res) => res.json().then((data) => ({ ok: res.ok, data }))).then(({ ok, data }) => {
            if (seq !== activeSeq) { return; }
            if (!ok || !data || !data.job_id) {
              showError((data && data.error) ? data.error : '要約ジョブの開始に失敗したわ');
              return;
            }
            bodyEl.textContent = '要約を生成中やで…';
            poll(data.job_id, data.mode || mode, seq);
          }).catch(() => {
            if (seq !== activeSeq) { return; }
            showError('要約ジョブの開始に失敗したわ');
          });
        });
      }

      closeBtn.addEventListener('click', () => {
        activeSeq++;
        stopPoll();
        setDisabled(false);
        panel.hidden = true;
      });
    })();
  </script>
  {{end}}
</body>
</html>`))

var viewerErrorTmpl = template.Must(template.New("thread-view-error").Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>スレ出せんかったわ</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    * { box-sizing: border-box; }
    body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; background: #fbf6ee; color: #1d1a17; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 24px auto; }
    .warn { padding: 12px 16px; }
    /* a の色は統一性レビュー F4 で直書きティールをやめて
       --accent-strong にした（実際に勝つのはベースの a:link／
       nav.links a で、計算スタイルは変わらへん）。
       ホームリンクの文言は統一性レビュー F15 の定義
       （← は来た画面への帰還にだけ付ける）で ← なしにした。 */
    a { color: var(--accent-strong); font-weight: 700; }
  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/">お気に入り一覧やで</a></nav>
    <div class="warn">
      <p><strong>{{.Message}}</strong></p>
      <p>このスレはスマホで開いてや: <a href="{{.URL}}" target="_blank" rel="noopener">{{.URL}}</a></p>
    </div>
  </main>
</body>
</html>`))

// handleThreadView はお気に入りスレ1件をブラウザに描いて、取得が
// 成功したら既読位置を store に書き戻すやつや。通常表示はスレを
// 末尾まで既読にする (v1); ツリー表示は構造を覗くもんや — 新しい
// レスは読み通すために並んどるんやなく返信ツリーのあちこちに
// 散らばっとる — せやからその書き戻しは Count を更新するだけで、
// 既読位置はあった場所のままや。その代わりツリーページは、実際に
// 表示されたレスを追跡して一番大きいのを /threads/viewed に報告
// するスクリプトを持っとって、それが表示された分ちょうどだけ
// 位置を進めるんや (handleThreadViewed を見てや)
func (s *Server) handleThreadView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	threadURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	// 保存済みお気に入り、またはレス本文リンク経由の未登録スレを表示するで。
	// 未登録スレはオープンプロキシ化と直打ち閲覧を防ぐため、
	// (1) 認証済み、(2) サーバーがレス本文の内部リンク生成時に発行した HMAC 署名 (sig) 一致、
	// (3) 同一オリジン遷移（Sec-Fetch-Site があれば same-origin のみ・none/cross-site 拒否、先読み拒否）、
	// (4) 5ch 系ホストまたは設定済み BBS MENU に含まれる板の read.cgi URL（したらば対象外）
	// のすべてを満たす場合のみ許可し、お気に入りへの自動追加はせえへん。
	record, isFavorite, err := s.store.GetThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("viewer: スレ取れんかったわ: %v", err)
		return
	}
	var allowedBoards map[string]bool
	allowedBoardsLoaded := false
	loadAllowedBoards := func() map[string]bool {
		if allowedBoardsLoaded {
			return allowedBoards
		}
		allowedBoardsLoaded = true
		if provider, ok := s.menu.(menuBoardSetProvider); ok {
			bbsMenuRaw, berr := s.store.BBSMenuURLs(r.Context(), username)
			if berr != nil {
				log.Printf("viewer: bbsmenu 設定取れんかったわ: %v", berr)
			}
			menuCtx, cancel := context.WithTimeout(r.Context(), 1*time.Second)
			allowedBoards = provider.MenuBoardSet(menuCtx, bbsMenuRaw)
			cancel()
		}
		return allowedBoards
	}
	linkSig := ""
	if !isFavorite {
		if !isStrictSameOriginNavigation(r) || isPrefetchRequest(r) || dat.IsShitarabaHost(threadURL) {
			http.NotFound(w, r)
			return
		}
		loc, ok := dat.ParseThreadURL(threadURL)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !dat.Is5chHost(loc.Host) {
			boards := loadAllowedBoards()
			if !boards[dat.BoardKey(loc.Host, loc.Board)] {
				http.NotFound(w, r)
				return
			}
		}
		sig := strings.TrimSpace(r.URL.Query().Get("sig"))
		if !s.verifyThreadLinkSig(username, threadURL, sig) {
			http.NotFound(w, r)
			return
		}
		linkSig = sig
	}
	oldRead := int64(0)
	if isFavorite {
		oldRead = record.Read
	}

	// 隣の未読スレは、この表示の書き戻しの「前」に保存リストから
	// 選ぶ。せやないと隣の集合が、ユーザーがお気に入りリストで
	// 見た未読状態と合わんくなる。findUnreadNeighbors はその
	// リストをリストページの表示順 (星ランク、次にタイトル) で
	// 歩くで
	var prevUnread, nextUnread *store.ThreadRecord
	if isFavorite {
		if threads, lerr := s.store.ListThreads(r.Context(), username); lerr == nil {
			showArchived, serr := s.store.ShowArchivedThreads(r.Context(), username)
			if serr != nil {
				showArchived = true
			}
			prevUnread, nextUnread = findUnreadNeighborsFiltered(threads, threadURL, showArchived)
		} else {
			log.Printf("viewer: 隣接スレ用の一覧取れんかったわ: %v", lerr)
		}
	}

	if s.dat == nil {
		s.renderViewerError(w, r, http.StatusServiceUnavailable, threadURL, "スレ閲覧はこのサーバーでは使えんのや")
		return
	}

	// 開いたときの新着チェック (既定 OFF): OFF やと保存しとる
	// dat だけ表示して、ネットワークには触らへん。キャッシュに
	// 無かったら普通の Fetch に落とすで (何も表示できへんからな)。
	// ON やと今まで通り、開くときに差分だけ取りに行くで。
	// 例外が1つある (ズレ検出時の取得、§10.12): 同期は Count
	// だけを進めて DAT キャッシュには触らへんから、「サーバーは
	// Count まで知っとるのに、キャッシュはそこまで無い」状態が
	// 生まれる。そのままキャッシュだけ出すと、新着は表示されず・
	// 強調されず・既読もキャッシュの末尾までしか進まん (調査
	// 報告書 nanjsync-viewer-stale-investigation.md 参照)。せやから
	// Count がキャッシュの最終レス番号を追い越したときだけ、
	// キャッシュミスのときと同じ普通の Fetch に落とす。取得に
	// 失敗したら Fetch 自身がキャッシュ + Stale で代用するから、
	// 表示は今より悪くならへん。ただし、取得しても揃わんと
	// 分かっとるスレは対象外や — 開くたびに無駄な取得を繰り返
	// さへんためや:
	//   - IsDead なスレ (DAT落ちの記録があるか、Count が 1000
	//     に届いとる。store の死んだスレの定義そのまま)
	//   - キャッシュ自体が過去ログ倉庫 (oyster) 由来のスレ:
	//     現行 DAT はもう無いと取得時に分かっとる。プリフィル
	//     経由でキャッシュだけ入って記録がまだ無い場合も、
	//     こっちで拾えるで
	checkFresh, cerr := s.store.CheckFreshOnOpen(r.Context(), username)
	if cerr != nil {
		log.Printf("viewer: 開いたときの新着チェック設定取れんかったわ: %v", cerr)
	}
	var result *dat.Result
	if !checkFresh {
		if cached, found, ferr := s.dat.FetchCached(r.Context(), threadURL); ferr == nil && found {
			result = cached
			if isFavorite &&
				record.Count > int64(cached.Thread.LastPostNumber()) &&
				!record.IsDead() &&
				cached.Source != dat.SourceOyster {
				result = nil
			}
		}
	}
	if result == nil {
		result, err = s.dat.Fetch(r.Context(), threadURL)
	}
	if err != nil {
		message := "DAT 取れんかったわ…"
		if errors.Is(err, dat.ErrForbidden) {
			message = "5ch 側に取得を拒否されたわ（403）。このスレはスマホで読んでや"
		} else if errors.Is(err, dat.ErrNotFound) {
			message = "DAT があらへんかったわ（DAT落ち先にも無いわ）"
		}
		log.Printf("viewer: %s 取れんかったわ: %v", threadURL, err)
		s.renderViewerError(w, r, http.StatusBadGateway, threadURL, message)
		return
	}

	// 合計はレス番号単位 (最後のレスの番号) で、保存された
	// Read/Now/Count の単位や。5ch の DAT ではそれはレス数と
	// 等しい; 生の形が削除されたレスの行を落とす板 (したらば)
	// では、生き残ったレスの数はそれを過小評価して、ChMate の
	// カウンタと単位が混ざってしまうで
	total := result.Thread.LastPostNumber()

	// ジャンプ先は、この表示の書き戻しの「前」の既読位置から
	// 決める; 書き戻しの後はスレは末尾まで既読で、ジャンプする
	// 先はあらへんくなる。3ケースや:
	//   - 未読レスが残っとる (前の位置があって合計に届いてへん):
	//     最初の未読レスに着く。
	//   - 全既読 (前の位置がもう合計をカバーしとる): 最後の
	//     レスに着く。専用ブラウザが読み通したスレを開く
	//     やり方や。
	//   - 初回オープン (前の位置が無い): ジャンプなし — スレは
	//     先頭から読む。初回オープンは「全既読」やない。まだ
	//     何も既読にマークされとらんくてもな
	jumpTo := 0
	switch {
	case oldRead >= 1 && oldRead < int64(total):
		// 最初の未読レスに着く: 既読位置より先の最小のレス
		// 番号や。(素の数字としての oldRead+1 やない: 番号に
		// 隙間のある板では、その番号は着く要素の無い削除済み
		// レスかもしれん。隙間の無いスレでは両者は同じや)
		for _, post := range result.Thread.Posts {
			if int64(post.Number) > oldRead {
				jumpTo = post.Number
				break
			}
		}
	case total > 0 && oldRead >= int64(total):
		jumpTo = total
	}

	// 投稿者抽出 (WishList 03 / 11): ?filter=<kind>&fv=<value>
	// でページが1人の投稿者のレスに絞られる — 各レスの名前、
	// トリップ、ID、ワッちょいのリンクがこの URL を作る。
	// 項目は個別抽出や：名前は名前のみ、トリップはトリップ
	// のみで絞るで。未知の kind や空の値は抽出では一切
	// あらへんし、ページは前とまったく同じに全体を描くで
	filterKind := strings.TrimSpace(r.URL.Query().Get("filter"))
	filterValue := r.URL.Query().Get("fv")
	filterActive := filterValue != "" &&
		(filterKind == "id" || filterKind == "watchoi" || filterKind == "name" || filterKind == "trip")
	if filterActive {
		// 抽出中は意味のある着地レスはあらへん: 最初の未読
		// レスが出とらんかもしれんからな
		jumpTo = 0
	}

	// 「新着」の分離 (H2): 書き戻し前の既読位置より後のレスは
	// 新着で、makeViewerPost がレスごとにマークする (ツリー
	// 表示では buildTreeViewPosts が自分らのブロックに集める)。
	// 初めて開かれるスレ (oldRead == 0) は全レスが新着や:
	// 未読一覧が「未読 N 件」と出しとるのに開いたら何も
	// 新着やない、は整合せえへんからや (2026-12-11 運用者判断)。
	// 着地ジャンプだけは初読ではせえへん (先頭から読む)。
	// この分離は以前は
	// ページ上部のジャンプリンクナビにも供給しとった; その
	// ナビはもうあらへん (自動ジャンプがもう最初の新着レスに
	// 着くから)、せやから境界値はもうテンプレートに渡されへん。
	// 書き戻し自体は変わっとらんで

	// ツリー表示はレスを返信構造順に並べる。モードはここで
	// 決める。書き戻しの範囲も決めるからや。表示モードは
	// ちょうど1つだけあって、全体の既定表示設定に保持される:
	// このページの明示的な ?view= 切替はその設定を書き換える
	// (設定フォームも同じ値を編集する)、せやから全スレが同じ
	// 開き方をして、スレごとのモード記憶はあらへん。明示的な
	// 切替が無かったら、保存された設定が適用される。切替
	// リンクが出す正確な値 ("tree" / "normal") だけが切替として
	// 数えられる: それ以外の ?view= 値は切替やないから、この
	// 表示を切り替えもせえへんし、全体モードを書き換えも
	// せえへんで (設定はユーザー別や、WishList 06)
	// GET の副作用 (表示モード保存・既読進行) は同一オリジン
	// からの遷移でだけやるんや (決定事項15)。他サイトの <img>
	// やリンクで既読を潰されへんようにやで。表示自体は
	// cross-site でもそのまま出す (読むだけは無害や)。
	sideEffects := sameOriginRequest(r)
	// DAT落ちの印を記録するで (スレ一覧の表示フィルタ用): 現行 DAT
	// が無くて過去ログ倉庫 (oyster) から取れたら立つ、現行 DAT が
	// 取れたら外れる。総数が 1000 に届いとったらそれも立つ —
	// 1000件いったスレはもう書き込めへんから DAT落ち扱いや
	// (したらばには過去ログ倉庫があらへんから、こっちの条件だけが
	// したらばの DAT落ち判定になるで)。取得に失敗したときは上で
	// 返っとるから、ここに来とるのは取れたときだけや。書き戻しと
	// 同じく同一オリジンからの遷移のときだけやるで。
	if isFavorite && sideEffects {
		if err := s.store.SetThreadArchived(r.Context(), username, threadURL, result.Source == dat.SourceOyster || total >= 1000); err != nil {
			log.Printf("viewer: %s DAT落ちの印付けられんかったわ: %v", threadURL, err)
		}
	}
	treeMode := false
	switch viewParam := r.URL.Query().Get("view"); viewParam {
	case "tree", "normal":
		treeMode = viewParam == "tree"
		if sideEffects {
			if err := s.store.SetDefaultViewTree(r.Context(), username, treeMode); err != nil {
				// このページは切り替えたモードで描かれるままや;
				// 遅れるのは保存されたモードだけや
				log.Printf("viewer: 表示モード保存できんかったわ: %v", err)
			}
		}
	default:
		if defaultTree, derr := s.store.DefaultViewTree(r.Context(), username); derr != nil {
			log.Printf("viewer: 既定の表示設定取れんかったわ: %v", derr)
		} else {
			treeMode = defaultTree
		}
	}

	if isFavorite && total > 0 && sideEffects {
		// 書き戻しはレス番号 (位置) で定義されて、表示順では
		// 絶対あらへん。通常表示はスレを末尾まで既読にする;
		// ツリー表示はしたらあかん — レスが並び替わっとるから、
		// 開くことは新しいレスを読んだことにはならへん。保存
		// された Read/Now をそのまま返す (max-merge はそれらに
		// 触らへん) して、Count だけを取得した合計に更新する。
		// 新着チェックがやるのと同じやで
		readPos, nowPos := int64(total), int64(total)
		if treeMode || filterActive {
			// ツリー表示はレスを並び替えるし、抽出は1人の
			// 投稿者の分だけ出すから、どっちを開いてもスレを
			// 読み通したことにはならへん: 両方とも既読位置は
			// そのままにして、Count だけ更新するで
			readPos, nowPos = oldRead, record.Now
		}
		if _, err := s.store.UpdateThreadProgress(r.Context(), username, threadURL, readPos, nowPos, int64(total)); err != nil {
			// ページ自体は問題あらへん; 遅れるのは共有の既読
			// 位置だけや。ログして続けるで
			log.Printf("viewer: %s への書き戻しできんかったわ: %v", threadURL, err)
		}

		// 読み込み履歴 (WishList 18): この表示を履歴に残す。
		// 書き戻しと同じ条件や — 同一オリジンの通常表示だけや。
		// ツリー表示でも開いたことは開いたことやから残すで。
		// 失敗してもページは壊さん (ログだけや)
		if err := s.store.RecordRead(r.Context(), username, threadURL, record.Title); err != nil {
			log.Printf("viewer: 読み込み履歴残せんかったわ %s: %v", threadURL, err)
		}
	}

	title := result.Thread.Title
	if title == "" {
		title = record.Title
	}

	// 画像サムネイル・レス内内部リンクの設定や。
	renderOpts := dat.RenderOptions{
		InternalLinks: true,
		AllowedBoards: loadAllowedBoards(),
		SignThreadLink: func(targetURL string) string {
			return s.signThreadLink(username, targetURL)
		},
	}
	if sloc, ok := dat.ParseShitarabaURL(threadURL); ok {
		renderOpts.CurrentShitaraba = sloc
	} else if loc, ok := dat.ParseThreadURL(threadURL); ok {
		renderOpts.CurrentThread = loc
	}
	if s.thumbs != nil {
		if enabled, terr := s.store.ThumbEnabled(r.Context(), username); terr != nil {
			log.Printf("viewer: サムネイル設定取れんかったわ: %v", terr)
		} else {
			renderOpts.Thumbs = enabled
		}
		if renderOpts.Thumbs {
			if mosaic, terr := s.store.ThumbMosaic(r.Context(), username); terr != nil {
				log.Printf("viewer: モザイク設定取れんかったわ: %v", terr)
				renderOpts.Mosaic = true
			} else {
				renderOpts.Mosaic = mosaic
			}
		}
	}

	// ツリー表示は同じレスを時系列やなく返信構造順に出す。新着の
	// 分離、ジャンプ先、#resN の id は通常表示と共有やから、
	// アンカーは両方で効き続ける; 違うのは順序と書き戻しの
	// 範囲 (上記) だけやで
	var posts []viewerPost
	switch {
	case filterActive:
		for _, post := range result.Thread.Posts {
			if postMatchesFilter(post, filterKind, filterValue) {
				posts = append(posts, makeViewerPost(post, oldRead, isFavorite, threadURL, linkSig, renderOpts))
			}
		}
	case treeMode:
		posts = buildTreeViewPosts(result.Thread.Posts, oldRead, isFavorite, threadURL, linkSig, renderOpts)
	default:
		posts = make([]viewerPost, 0, len(result.Thread.Posts))
		for _, post := range result.Thread.Posts {
			posts = append(posts, makeViewerPost(post, oldRead, isFavorite, threadURL, linkSig, renderOpts))
		}
	}

	// NG (WishList 22): ルールを読み込んで、あぼーん集合を作る。
	// ルールが取れんかったら NG なしで進む (ページは壊さん)。
	// 抽出フィルタのあとに NG を適用するで。
	var ngInfo *viewerNGInfo
	if rules, err := s.store.ListNGRules(r.Context(), username); err != nil {
		log.Printf("viewer: NGルール取れんかったわ: %v", err)
	} else if len(rules) > 0 {
		chain, cerr := s.store.NGChainAboon(r.Context(), username)
		if cerr != nil {
			log.Printf("viewer: 連鎖あぼーん設定取れんかったわ: %v", cerr)
		}
		hidden := computeAboonSet(result.Thread.Posts, rules, chain)
		var ngCount int
		posts, ngCount = applyAboon(posts, hidden)
		if ngCount > 0 {
			ngInfo = &viewerNGInfo{Count: ngCount}
		}
	}

	var filterInfo *viewerFilterInfo
	if filterActive {
		clearURL := "/thread?url=" + neturl.QueryEscape(threadURL)
		if linkSig != "" {
			clearURL += "&sig=" + neturl.QueryEscape(linkSig)
		}
		filterInfo = &viewerFilterInfo{
			Label:    filterLabel(filterKind, filterValue),
			Count:    len(posts),
			ClearURL: clearURL,
		}
	}

	var jumpFragment template.URL
	if jumpTo > 0 {
		jumpFragment = template.URL("#res" + strconv.Itoa(jumpTo))
	}

	// AI 要約の開始レス番号は、この表示時点の既読位置（oldRead）から決める。
	// 通常表示は上で既読位置が末尾まで書き戻されるため、クライアントから
	// この開始番号を POST に含めて渡すで。未読分は未読あり・抽出なし・
	// LLM 設定済み・お気に入りのときだけ出し、全体要約は全既読や抽出表示
	// でも（LLM 設定済み・お気に入り・レスありなら）出すで。
	summarizeStart := 0
	if isFavorite && total > 0 && oldRead < int64(total) {
		for _, post := range result.Thread.Posts {
			if int64(post.Number) > oldRead {
				summarizeStart = post.Number
				break
			}
		}
	}

	data := viewerPageData{
		Title:              title,
		URL:                threadURL,
		Posts:              posts,
		Total:              total,
		JumpTo:             jumpTo,
		JumpFragment:       jumpFragment,
		Stale:              result.Stale,
		Archived:           result.Source == dat.SourceOyster,
		Full:               total >= 1000,
		Tree:               treeMode && !filterActive,
		IsFavorite:         isFavorite,
		LinkSig:            linkSig,
		CanPost:            isFavorite && s.posterFactory != nil && post.PostableThreadURL(threadURL),
		Filter:             filterInfo,
		NG:                 ngInfo,
		Message:            r.URL.Query().Get("message"),
		CSRFToken:          csrfTokenFromContext(r),
		CanSummarizeUnread: isFavorite && s.llm != nil && summarizeStart > 0 && !filterActive,
		CanSummarizeAll:    isFavorite && s.llm != nil && total > 0,
		SummarizeStart:     summarizeStart,
		FontStyle:          s.fontStyle(r.Context()),
		Theme:              s.themeName(r.Context()),
	}
	// 次スレは 5ch の板だけや (したらばはスレ立てに対応しとらん)。
	// スレキーの長さは関係あらへん (新しく立てるスレやからな)。
	if isFavorite {
		if loc, ok := dat.ParseThreadURL(threadURL); ok && !dat.IsShitarabaURL(threadURL) {
			data.BoardURL = loc.BoardURL()
			data.CanNextThread = s.posterFactory != nil
		}
	}
	if prevUnread != nil {
		data.PrevUnread = &viewerNavLink{URL: prevUnread.URL, Title: prevUnread.Title}
	}
	if nextUnread != nil {
		data.NextUnread = &viewerNavLink{URL: nextUnread.URL, Title: nextUnread.Title}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := viewerPageTmpl.Execute(w, data); err != nil {
		log.Printf("スレ画面描けんかったわ: %v", err)
	}
}

// handleThreadViewed はツリー表示の「実際に表示されたレス」の
// 報告を受け取って、スレの既読位置を読み手の画面が出した最大の
// レス番号まで進めるやつや。ツリー表示自体はページを開いても
// 位置を絶対進めへん (レスが並び替わっとるから、開くことは
// 読むことやない); 代わりにそのスクリプトが、どのレスが
// ビューポートに入ったかを追跡して最大値をここに報告する。
// ChMate が表示されたレスを覚えてちょうどその分を既読にする
// やり方や。位置は1つの数字やから、古い位置と報告された最大値
// の間のレスは、ツリー順が画面に置かんかったとしてもそれで
// カバーされる — ChMate がやるのと同じ数値位置のトレード
// オフや。マージは store の通常の max-merge (巻き戻しなし) で、
// 報告は保存された Count にクランプされて、Now は既読位置に
// 従う。WebUI 専用や: ここは何も同期 API に触らへんで
func (s *Server) handleThreadViewed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	// sendBeacon は値をフォーム符号化で post する (ボディか
	// クエリ文字列で); FormValue は両方をカバーするで
	threadURL := strings.TrimSpace(r.FormValue("url"))
	seen, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("seen")), 10, 64)
	if threadURL == "" || err != nil || seen < 0 {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	// 報告できるのは保存済みお気に入りだけや。viewer 自身と
	// 同じや: このエンドポイントが読み手自身のリストの外の
	// スレを作ったり触ったりしたらあかんで
	record, found, err := s.store.GetThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("viewed: スレ取れんかったわ: %v", err)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}

	// 保存された Count にクランプする: クライアントが見られた
	// のはサーバーが知っとるレスだけやし、末尾を越えた報告が
	// max-merge 経由で Count を膨らましたらあかんで
	if seen > record.Count {
		seen = record.Count
	}
	if seen > record.Read {
		if _, err := s.store.UpdateThreadProgress(r.Context(), username, threadURL, seen, seen, record.Count); err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			log.Printf("viewed: %s への書き戻しできんかったわ: %v", threadURL, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// buildTreeViewPosts はツリー表示のレスリストを、ChMate が
// 新着のあるスレを出すやり方で組み立てるやつや:
//
//   - 既読部分 (oldRead までのレス番号) は dat.BuildTree の
//     素の返信ツリーを、確立したルール (レスの親はその最初の
//     アンカーや) の下で保つ。既読レスの親は常にその前に
//     来るから、既読部分はそれだけで完全なツリーや。
//   - 新着 (oldRead を越えた番号) はそのツリーには入らへん
//     — 入ったら、新しい返信は親がおる場所に埋もれてしまう。
//     代わりに既読部分の後ろに、自分らの
//     森として続く。同じ親ルールを新着だけに絞って作るんや:
//     最初のアンカーが別の新着を指す新着は、その本物のレスの
//     下に巣食うから、新着同士で返信構造を保つ。
//   - 最初のアンカーが既読部分のレスを指す新着は巣食えへん
//     (親が森の外におる)、せやから森のルートになって、その
//     既読レスがグレー表示の文脈コピーとして直前に付く。
//     何への返信かが新着自身の位置で見えるようにな; ルートと
//     その部分木全体は1段深く出て、コピーの下にその返信として
//     ぶら下がる。コピーは Context マーク付きや: テンプレートは
//     それに id を付けへん (本物が唯一の #resN を保持するから、
//     ジャンプと表示済みレス追跡は影響を受けへん) し、深さ 0 に
//     座る。アンカーが無い、不正、存在せえへんレスを指す新着は、
//     コピー無しの深さ 0 の素のルートや。
//
// 前の位置が無い (初読) か新着が無い場合、結果は全レスへの素の
// BuildTree で、前とまったく同じや — 初読は1つのツリーや
// (全レスに新着マークは付くけどな)
// isStrictSameOriginNavigation は未登録スレのリンク経由表示で、
// ブラウザのアドレスバー直打ち（Sec-Fetch-Site: none）や他サイト遷移
// （cross-site / same-site）を弾き、同一オリジン内のクリック遷移だけを許可するで。
func isStrictSameOriginNavigation(r *http.Request) bool {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		return sfs == "same-origin"
	}
	return sameOriginRequest(r)
}

func isPrefetchRequest(r *http.Request) bool {
	for _, h := range []string{"Sec-Purpose", "Sec-Fetch-Mode", "Purpose", "X-Purpose", "X-Moz"} {
		v := strings.ToLower(r.Header.Get(h))
		if strings.Contains(v, "prefetch") || strings.Contains(v, "prerender") {
			return true
		}
	}
	return false
}

func buildTreeViewPosts(all []dat.Post, oldRead int64, markNew bool, threadURL, linkSig string, renderOpts dat.RenderOptions) []viewerPost {
	plain := func() []viewerPost {
		entries := dat.BuildTree(all)
		posts := make([]viewerPost, 0, len(entries))
		for _, entry := range entries {
			post := makeViewerPost(entry.Post, oldRead, markNew, threadURL, linkSig, renderOpts)
			post.Depth = entry.Depth
			posts = append(posts, post)
		}
		return posts
	}
	if !markNew || oldRead < 1 {
		return plain()
	}

	// レスを既読境界で分ける。重複した番号は先勝ちで解決する。
	// BuildTree が適用するのと同じルールやから、下の検索マップは
	// ツリー自身の見方と一致するで
	byNumber := make(map[int]dat.Post, len(all))
	readPosts := make([]dat.Post, 0, len(all))
	var newPosts []dat.Post
	for _, post := range all {
		if _, dup := byNumber[post.Number]; dup {
			continue
		}
		byNumber[post.Number] = post
		if int64(post.Number) > oldRead {
			newPosts = append(newPosts, post)
		} else {
			readPosts = append(readPosts, post)
		}
	}
	if len(newPosts) == 0 {
		return plain()
	}

	posts := make([]viewerPost, 0, len(all)+len(newPosts))
	for _, entry := range dat.BuildTree(readPosts) {
		post := makeViewerPost(entry.Post, oldRead, markNew, threadURL, linkSig, renderOpts)
		post.Depth = entry.Depth
		posts = append(posts, post)
	}
	// 新着は自分らの森を作る: 新着だけへの BuildTree は確立した
	// 親ルールをブロック内に適用するから、別の新着にアンカーした
	// 新着はその本物のレスの下に巣食って、コピーは作られへん。
	// 既読部分にアンカーした新着はこの森のルートとして出てくる
	// (対象が集合の外におる); 最初のアンカーで識別されて、既読の
	// 対象が文脈コピーとして前に付き、ルートはその部分木全体と
	// 一緒に1段深くずれる。エントリは前順やから、ルートの部分木は
	// 次の深さ 0 エントリまでのエントリの並びで、1つのシフト値が
	// それをカバーするで
	shift := 0
	for _, entry := range dat.BuildTree(newPosts) {
		if entry.Depth == 0 {
			shift = 0
			if target := dat.FirstAnchor(entry.Post.Body); target >= 1 && target < entry.Post.Number && int64(target) <= oldRead {
				if targetPost, ok := byNumber[target]; ok {
					contextCopy := makeViewerPost(targetPost, oldRead, markNew, threadURL, linkSig, renderOpts)
					contextCopy.IsNew = false
					contextCopy.Context = true
					posts = append(posts, contextCopy)
					shift = 1
				}
			}
		}
		post := makeViewerPost(entry.Post, oldRead, markNew, threadURL, linkSig, renderOpts)
		depth := entry.Depth + shift
		if depth > dat.MaxTreeDepth {
			depth = dat.MaxTreeDepth
		}
		post.Depth = depth
		posts = append(posts, post)
	}
	return posts
}

// makeViewerPost はパースしたレス1件をそのビューモデルに変換
// するやつや。oldRead はこの表示の書き戻し前の既読位置で、
// 新着マークを決める。threadURL はスレ自身の URL で、ヘッダの
// 抽出リンク (WishList 03) はそれに対して作られるで
func makeViewerPost(post dat.Post, oldRead int64, markNew bool, threadURL, linkSig string, renderOpts dat.RenderOptions) viewerPost {
	// 名前とトリップは別項目や (WishList 11)：名前部分と
	// トリップ部分を分けて描いて、それぞれ単体の抽出リンクを
	// 付けるで。分割は dat.SplitNameField が生フィールドで
	// 行い、各断片は RenderName のホワイトリストを通るから、
	// 安全設計は緩まへんで
	nameRaw, tripRaw := dat.SplitNameField(post.Name)
	header := dat.SplitHeader(post.Date)
	vp := viewerPost{
		Number:   post.Number,
		NameHTML: template.HTML(dat.RenderName(strings.TrimRight(nameRaw, " "))),
		NameLink: filterURL(threadURL, linkSig, "name", dat.NameKey(post.Name)),
		Mail:     post.Mail,
		DateHTML: renderDateHeader(post.Date, threadURL, linkSig),
		BodyHTML: template.HTML(dat.RenderBodyWithOptions(post.Body, renderOpts)),
		IsNew:    markNew && int64(post.Number) > oldRead,
		// 返信ポップアップからの NG 設定 (WishList 25) 用の値や。
		// 名前は判定と同じ NameKey (トリップ除き) で、ID と
		// ワッチョイは日付欄からや。
		NGName:    dat.NameKey(post.Name),
		NGID:      header.ID,
		NGWatchoi: header.Watchoi,
	}
	if tripRaw != "" {
		vp.TripHTML = template.HTML(dat.RenderName(tripRaw))
		vp.TripLink = filterURL(threadURL, linkSig, "trip", dat.TripKey(post.Name))
	}
	return vp
}

// filterURL はキー1つ分の投稿者抽出 URL を作るやつや: スレ
// ページを、ヘッダがこの名前 / トリップ / ID / ワッちょいを
// 持つレスに絞ったもんや。空の値は抽出が無くて "" を生む
// (リンクは描かれへん)
func filterURL(threadURL, linkSig, kind, value string) string {
	if value == "" {
		return ""
	}
	query := neturl.Values{}
	query.Set("url", threadURL)
	if linkSig != "" {
		query.Set("sig", linkSig)
	}
	query.Set("filter", kind)
	query.Set("fv", value)
	return "/thread?" + query.Encode()
}

// renderDateHeader はレスの日付/ID 欄をヘッダ行用に描くやつや。
// ID と ワッちょい のトークンは抽出リンクになる。どっちの
// トークンも無い欄は verbatim (エスケープ済み) で描かれる。
// 抽出が存在する前の素の欄とまったく同じや; トークンがある
// 場合は、行は分解された部分から再組み立てされる — 日付
// テキスト (と他のトークン。例: BE 値。それらは主要部に
// 残る)、次にリンクされた識別子やで
func renderDateHeader(date, threadURL, linkSig string) template.HTML {
	parts := dat.SplitHeader(date)
	if parts.ID == "" && parts.Watchoi == "" {
		return template.HTML(html.EscapeString(date))
	}
	var b strings.Builder
	b.WriteString(html.EscapeString(parts.Main))
	if parts.ID != "" {
		b.WriteString(" ID:")
		b.WriteString(filterLinkHTML(filterURL(threadURL, linkSig, "id", parts.ID), parts.ID))
	}
	if parts.Watchoi != "" {
		b.WriteString(" ﾜｯﾁｮｲ ")
		b.WriteString(filterLinkHTML(filterURL(threadURL, linkSig, "watchoi", parts.Watchoi), parts.Watchoi))
	}
	return template.HTML(b.String())
}

// filterLinkHTML はレスヘッダ内の抽出リンク1つや
func filterLinkHTML(href, text string) string {
	return `<a class="filter-link" href="` + html.EscapeString(href) + `">` + html.EscapeString(text) + `</a>`
}

// postMatchesFilter は、レスが抽出キーの指す投稿者のものか
// どうかを返すやつや
func postMatchesFilter(post dat.Post, kind, value string) bool {
	switch kind {
	case "id":
		return dat.SplitHeader(post.Date).ID == value
	case "watchoi":
		return dat.SplitHeader(post.Date).Watchoi == value
	case "name":
		return dat.NameKey(post.Name) == value
	case "trip":
		return dat.TripKey(post.Name) == value
	}
	return false
}

// filterLabel はバナー用に抽出に名前を付けるやつや
func filterLabel(kind, value string) string {
	switch kind {
	case "id":
		return "ID: " + value
	case "watchoi":
		return "ﾜｯﾁｮｲ " + value
	case "name":
		return "名前: " + value
	case "trip":
		return "トリップ: " + value
	}
	return value
}

// findUnreadNeighbors は、currentURL の前後でまだ未読レスのある
// 一番近いスレを返すやつや。お気に入りを管理リストの表示順
// (sortThreadsForDisplay: 星ランクグループ、次にタイトル) で
// 歩くから、前/次リンクはリストページが出すのと同じ順序で
// 未読スレをたどる。今のスレ自身は絶対返されへんし、その側に
// 未読スレが存在せえへん場合 (か currentURL がリストに
// まったく無い場合) はどっちの結果も nil やで
func findUnreadNeighbors(threads []store.ThreadRecord, currentURL string) (prev, next *store.ThreadRecord) {
	return findUnreadNeighborsFiltered(threads, currentURL, true)
}

func findUnreadNeighborsFiltered(threads []store.ThreadRecord, currentURL string, showArchived bool) (prev, next *store.ThreadRecord) {
	ordered := make([]store.ThreadRecord, len(threads))
	copy(ordered, threads)
	sortThreadsForDisplay(ordered)

	index := -1
	for i, record := range ordered {
		if record.URL == currentURL {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, nil
	}
	for i := index - 1; i >= 0; i-- {
		if !showArchived && ordered[i].IsDead() {
			continue
		}
		if ordered[i].Unread() > 0 {
			prev = &ordered[i]
			break
		}
	}
	for i := index + 1; i < len(ordered); i++ {
		if !showArchived && ordered[i].IsDead() {
			continue
		}
		if ordered[i].Unread() > 0 {
			next = &ordered[i]
			break
		}
	}
	return prev, next
}

type viewerErrorData struct {
	URL       string
	Message   string
	FontStyle template.HTML
	Theme     string
}

func (s *Server) renderViewerError(w http.ResponseWriter, r *http.Request, status int, threadURL, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := viewerErrorTmpl.Execute(w, viewerErrorData{URL: threadURL, Message: message, FontStyle: s.fontStyle(r.Context()), Theme: s.themeName(r.Context())}); err != nil {
		log.Printf("スレのエラー画面描けんかったわ: %v", err)
	}
}
