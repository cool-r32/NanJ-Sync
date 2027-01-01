// Package post は Sync2ch-WebUI の 5ch 投稿
// （書き込み）を独自モジュールとして実装している。読み取り経路（pkg/dat）や
// 同期からはあえて独立させており、5ch が投稿フローを変更して
// このモジュールが壊れても、停止するのは投稿だけである。
//
// 設計は、ユーザーが適応させた posting-research.md の条件に従う。
//
//   - どんぐりの認証情報は、デフォルトでは使用せず保存もしない。
//     サーバーは自身を未登録の警備員として投稿する。識別は
//     永続的な cookie jar（jar.go を参照）とサーバーの自宅 IP で
//     行う。板が投稿を拒否した場合（レベル、ホスト規制、その他）、
//     その拒否はそのまま表示する。回避を試みる処理は一切
//     持たない。オプトイン例外は 2 つある。UPLIFT（5ch の有料
//     メンバーシップ、uplift.go を参照）と、どんぐりの警備員●
//     ログイン（donguri.go を参照、WishList 12）である。運営者が
//     環境変数経由で渡す認証情報は ― 設定ストア経由では決して
//     渡さない ― メモリ上にのみ保持し、セッション取得のため
//     だけに使う。どちらが失敗しても、黙って上記の未登録投稿へ
//     劣化する。レベル稼ぎの自動投稿は決して入れない。
//   - bbs.cgi が確認ページを返した場合は、そのページの
//     内容を無修正で読者へ中継する。送信するのは読者自身のボタン押下だけである（Confirm を参照）。
//     確認を自動送信することはない。
//   - 確認ページへの唯一の機械的な変更は
//     フォームの送信経路である。cookie はサーバー側にあるため、
//     フォームは WebUI の中継エンドポイントへ向け直し、その
//     フィールドはサーバー側で運ぶ。表示内容（投稿
//     プレビュー、注意事項）とフィールド値は、配信されたとおりそのまま保持する。
package post

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
)

// testAllowLoopback は pkg/post の単体テスト (httptest.NewServer) でのみ
// *_test.go から true にするフックである。本番バイナリでは常に false とする。
var testAllowLoopback bool

const maxPendingConfirmations = 32

// DefaultUserAgent は Monazilla の慣習に従う。読み取り経路の UA と揃え、
// 投稿と読み取りが 1 つのクライアントとして見えるようにしている。
const DefaultUserAgent = dat.DefaultUserAgent

// DefaultTimeout は bbs.cgi 往復 1 回を制限する。HTTP サーバーの
// WriteTimeout は 15s であるため、投稿はその十分内側で終わる必要がある。
const DefaultTimeout = 10 * time.Second

// confirmTTL は、中継した確認ページが送信可能なままでいられる時間である。
// bbs.cgi 自身のセッションウィンドウは文書化されていない。15 分は
// 人間がボタンを押すには十分余裕があり、古いトークンが溜まらない程度に短い。
const confirmTTL = 15 * time.Minute

// maxResponseSize は bbs.cgi レスポンスの上限である。
const maxResponseSize = 1 << 20

// Kind は投稿または確認の結果カテゴリである。
type Kind int

const (
	KindSuccess Kind = iota
	KindConfirmation
	KindError
)

// Confirmation は中継された bbs.cgi 確認ページである。BodyHTML は
// ページのボディ内容（UTF-8）で、フォームコントロールと全ての
// アクティブコンテンツを取り除いたものである。WebUI はそれを Token を送信する自前のフォームで包む。
// 元のフィールド値はサーバーから決して出ていかない。
type Confirmation struct {
	Token       string
	BodyHTML    string
	SubmitLabel string
}

// Result は Post または Confirm の結果である。
type Result struct {
	Kind          Kind
	ThreadURL     string
	BoardURL      string // 新規スレ立て時の元板 URL（確認中継経由でも保持する）
	Message       string
	Detail        string
	PostedName    string
	PostedMail    string
	PostedBody    string
	DefaultAction string
	Subject       string
	Confirmation  *Confirmation
}

func postedBody(fields []formField) string {
	for _, field := range fields {
		if field.Name == "MESSAGE" {
			return field.Value
		}
	}
	return ""
}

// formField は順序付きフォームの名前/値ペア 1 つを表す。順序が重要であり、
// bbs.cgi はフィールド順序を気にすると報告されているため、
// 確認フォームのフィールドは配信された順序で再生する。
type formField struct {
	Name  string
	Value string
}

// SupportedThreadURL は、スレッド URL がこのモジュールで投稿できる形式かどうかを返す。
// スレッドキーが unix タイムスタンプ数値（9 桁以上）の read.cgi URL が対象である。このチェックが重要なのは、
// ParseThreadURL がずれた形も受け付けるためである。例えばしたらばの
// /read.cgi/<category>/<board>/<key>/ は短い
// 板 ID をキースロットに入れる。そのような URL では、導出される bbs.cgi ターゲットと
// bbs/key フィールドが黙って誤ってしまう。タイムスタンプキーで同じ bbs.cgi プロトコルを話す板（5ch とその
// ミラー、open2ch 式の板）は通過する。
func SupportedThreadURL(threadURL string) bool {
	// したらばはここからは決して投稿できない。板 ID がどう見えても同様である。下の数字チェックが
	// たまたま現在の短い板 ID を拒否しているが、除外は
	// ネットワークの性質であって、ID の長さの性質ではない。
	if dat.IsShitarabaURL(threadURL) {
		return false
	}
	loc, ok := dat.ParseThreadURL(threadURL)
	if !ok || len(loc.Key) < 9 {
		return false
	}
	for _, r := range loc.Key {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// PostOptions は投稿フォームが提示する投稿ごとの選択を運ぶ。
type PostOptions struct {
	// NoUplift はこの 1 投稿を ― bbs.cgi が
	// 確認ページを返した場合は、その再送信も ―
	// UPLIFT メンバーシップセッションなしで送信する。プロバイダが設定されていても同様である
	// （WishList 08：投稿フォームのチェックが外れた「UPLIFT で書き込むで」ボックス）。影響を受けるのはこの投稿だけである。
	// プロバイダのキャッシュ済みセッションはそのまま残し、
	// 次にオプトアウトしない投稿が再びそれを提示する。したらば投稿はこのオプションを無視する。
	// メンバーシップセッションはもともとそちらには適用されないためである。
	NoUplift bool
	// NoDonguri はこの 1 投稿を ― bbs.cgi が確認ページを返した場合は、
	// その再送信も ― どんぐり警備員●の acorn なしで送信する。
	// プロバイダが設定されていても同様である（WishList 12：投稿フォームの
	// チェックが外れた「どんぐりで書き込むで」ボックス）。影響を
	// 受けるのはこの投稿だけである。プロバイダのキャッシュ済み
	// セッションはそのまま残し、次にオプトアウトしない投稿が再び
	// それを提示する。したらば投稿はこのオプションを
	// 無視する。どんぐりはもともとそちらには適用されないためである。
	NoDonguri bool
	// StrictCredentials は解禁された一般 DB ユーザー向けの一時資格情報中継モード。
	// true のとき永続 jar と環境変数資格情報を使わず、ログイン失敗時はエラー停止する。
	// DefaultAction は投稿成功後に適用する名前・メール既定値の保存指示文字列。
	// pkg/post 自身は内容を解釈せず、確認画面中継（pendingPost → Result）をまたいで引き継ぐ。
	DefaultAction     string
	StrictCredentials bool
	EphemeralUplift   *UpliftConfig
	EphemeralDonguri  *DonguriConfig
}

func (s *Service) Post(ctx context.Context, threadURL, name, mail, message string) (*Result, error) {
	return s.PostWithOptions(ctx, threadURL, name, mail, message, PostOptions{})
}

func (s *Service) PostWithOptions(ctx context.Context, threadURL, name, mail, message string, opts PostOptions) (*Result, error) {
	// したらば URL は最初にディスパッチする。URL の形式が別物であるためである
	// （dat.ParseShitarabaURL がホストを固定する）。そうしないと数字の
	// 板 ID が 5ch 形式チェックを通ってしまう可能性があり、
	// ずれたパスから導出された誤った bbs.cgi へ投稿されてしまう。
	if loc, ok := dat.ParseShitarabaURL(threadURL); ok {
		return s.postJBBS(ctx, threadURL, loc, name, mail, message, opts.DefaultAction)
	}
	if !SupportedThreadURL(threadURL) {
		return nil, fmt.Errorf("thread URL %q is not a board form this module can post to", threadURL)
	}
	loc, ok := dat.ParseThreadURL(threadURL)
	if !ok {
		return nil, fmt.Errorf("cannot derive board from thread URL %q", threadURL)
	}
	bbsURL, ok := dat.BBSCGIURL(threadURL)
	if !ok {
		return nil, fmt.Errorf("cannot derive bbs.cgi URL from %q", threadURL)
	}
	// フィールド順序は長年続く bbs.cgi フォームに従う
	// （submit、key、FROM、mail、MESSAGE、bbs、time）。フィールド順序は
	// bbs.cgi のプロキシチェックに影響すると報告されている。
	fields := []formField{
		{Name: "submit", Value: "書き込む"},
		{Name: "key", Value: loc.Key},
		{Name: "FROM", Value: name},
		{Name: "mail", Value: mail},
		{Name: "MESSAGE", Value: message},
		{Name: "bbs", Value: loc.Board},
		{Name: "time", Value: strconv.FormatInt(time.Now().Unix(), 10)},
	}
	meta := submittedMeta{name: name, mail: mail, defaultAction: opts.DefaultAction}
	return s.doSubmitWithState(ctx, threadURL, bbsURL, threadURL, fields, opts, nil, ephemeralState{}, meta, false)
}

func (s *Service) Confirm(ctx context.Context, token string) (*Result, error) {
	return s.confirm(ctx, token, nil)
}

func (s *Service) ConfirmPost(ctx context.Context, token string) (*Result, error) {
	wantNew := false
	return s.confirm(ctx, token, &wantNew)
}

func (s *Service) ConfirmNewThread(ctx context.Context, token string) (*Result, error) {
	wantNew := true
	return s.confirm(ctx, token, &wantNew)
}

func (s *Service) confirm(ctx context.Context, token string, expectNewThread *bool) (*Result, error) {
	pending := s.takePending(token, expectNewThread)
	if pending == nil {
		return &Result{
			Kind:    KindError,
			Message: "確認画面の期限が切れとるか、もう送ってもうたやつや。すまんけど、もう一回書き直してや",
		}, nil
	}
	eph := ephemeralState{
		active: pending.ephemeral,
		sid:    pending.ephemeralSID,
		acorn:  pending.ephemeralAcorn,
		jar:    pending.ephemeralJar,
	}
	if pending.jbbs {
		return s.submitJBBSWithState(ctx, pending.threadURL, pending.action, pending.action, pending.fields, eph, pending.meta)
	}
	// 新規スレ立ての確認 (WishList 16): 再送信も新規スレとして
	// 分類し、成功時は新しいスレの URL を抽出する。抽出できなければ
	// subject.txt から探す。
	var nt *newThreadInfo
	if pending.newThread {
		if loc, ok := dat.ParseBoardURL(pending.threadURL); ok {
			nt = &newThreadInfo{boardURL: pending.threadURL, board: loc.Board, subject: pending.subject}
		}
	}
	result, err := s.doSubmitWithState(ctx, pending.threadURL, pending.action, pending.action, pending.fields,
		PostOptions{NoUplift: pending.noUplift, NoDonguri: pending.noDonguri}, nt, eph, pending.meta, true)
	if err != nil {
		return nil, err
	}
	if nt != nil {
		result = s.resolveNewThreadResult(ctx, nt, result, eph.jar)
		applySubmittedMeta(result, pending.meta)
	}
	return result, nil
}

func (s *Service) doFormPost(ctx context.Context, client *http.Client, target, referer string, body []byte, label string) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("build post request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Referer", referer)

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("post to %s: %w", label, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read %s response: %w", label, err)
	}
	if len(raw) > maxResponseSize {
		return nil, nil, fmt.Errorf("%s response exceeds %d bytes", label, maxResponseSize)
	}
	return resp, raw, nil
}

func (s *Service) getBoundedPageWithJar(ctx context.Context, jar http.CookieJar, target, label string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build %s request: %w", label, err)
	}
	req.Header.Set("User-Agent", s.userAgent())
	resp, err := s.httpClientForJar(jar, target, "", "").Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", label, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: status %d", label, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", label, err)
	}
	if len(raw) > maxResponseSize {
		return nil, fmt.Errorf("%s exceeds %d bytes", label, maxResponseSize)
	}
	return raw, nil
}

func (s *Service) submit(ctx context.Context, threadURL, target, referer string, fields []formField, noUplift, noDonguri bool) (*Result, error) {
	return s.submitWithOptions(ctx, threadURL, target, referer, fields, PostOptions{NoUplift: noUplift, NoDonguri: noDonguri})
}

func (s *Service) submitWithOptions(ctx context.Context, threadURL, target, referer string, fields []formField, opts PostOptions) (*Result, error) {
	return s.doSubmitWithState(ctx, threadURL, target, referer, fields, opts, nil, ephemeralState{}, submittedMeta{defaultAction: opts.DefaultAction}, false)
}

func (s *Service) doSubmit(ctx context.Context, threadURL, target, referer string, fields []formField, noUplift, noDonguri bool, nt *newThreadInfo) (*Result, error) {
	return s.doSubmitWithState(ctx, threadURL, target, referer, fields, PostOptions{NoUplift: noUplift, NoDonguri: noDonguri}, nt, ephemeralState{}, submittedMeta{}, false)
}

func (s *Service) doSubmitWithState(ctx context.Context, threadURL, target, referer string, fields []formField, opts PostOptions, nt *newThreadInfo, eph ephemeralState, meta submittedMeta, fromConfirm bool) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()

	var sid, donguriAcorn string
	if eph.active || s.ephemeral || opts.StrictCredentials {
		eph.active = true
		if eph.jar == nil {
			eph.jar = newEphemeralJar()
		}
		if fromConfirm {
			sid = eph.sid
			donguriAcorn = eph.acorn
		} else {
			var errMsg string
			sid, donguriAcorn, errMsg = s.resolveEphemeralCredentials(ctx, target, opts)
			if errMsg != "" {
				res := &Result{Kind: KindError, ThreadURL: threadURL, Message: errMsg}
				applySubmittedMeta(res, meta)
				return res, nil
			}
			eph.sid = sid
			eph.acorn = donguriAcorn
		}
	} else {
		sid = s.upliftSID(ctx, target, !opts.NoUplift)
		donguriAcorn = s.donguriAcorn(ctx, target, !opts.NoDonguri)
	}

	body, err := encodeForm(fields)
	if err != nil {
		return nil, fmt.Errorf("encode post form: %w", err)
	}
	resp, raw, err := s.doFormPost(ctx, s.httpClientForJar(eph.jar, target, sid, donguriAcorn), target, referer, body, "bbs.cgi")
	if err != nil {
		return nil, err
	}
	page := dat.DecodeSJIS(raw)
	staleTicket := false
	if !eph.active {
		staleTicket = s.scrubRejectedTicket(target, resp)
	}
	result := s.classifyWithMeta(threadURL, target, resp, page, opts.NoUplift, opts.NoDonguri, nt, eph, meta)
	result.PostedBody = postedBody(fields)
	applySubmittedMeta(result, meta)
	if staleTicket && result.Kind == KindError {
		result.Message = "5ch 側に古いセッション（MonaTicket）を拒否されたわ。セッションは捨てたから、もう一回書き込んでや"
	}
	if sid != "" && result.Kind == KindError && s.uplift != nil && upliftLoginRequired(page) {
		s.uplift.invalidate(sid)
	}
	if result.Kind == KindError && donguriBroken(page) {
		if donguriAcorn != "" {
			if s.donguri != nil {
				s.donguri.invalidate(donguriAcorn)
			}
		} else if !eph.active {
			s.scrubBrokenAcorn(target)
		}
	}
	return result, nil
}

// scrubRejectedTicket は bbs.cgi の古いチケット拒否を扱う。
// 保存した MonaTicket がサーバー側で期限切れになっていると、
// bbs.cgi は投稿を拒否する。レスポンスは
// "X-Chx-Error: E4000" ヘッダを運び、BAN cookie をセットする
// （BAN=BOONBOONBOON）。その cookie が提示されている間は、
// その後の投稿はすべて [BANBANBAN] として拒否される。ブラウザは
// cookie をクリアしてこれをやり過ごす。専用ブラウザのユーザーがまさにこの応答に対して記録した対処法も
// （Jane Style スレ、2025-07）同じく cookie を消すことである。
// このモジュールの jar は設計上永続的であるため、
// 放置すると BAN cookie と古いチケットが無期限に全投稿へ乗り続けてしまう。どちらかのシグナルがあれば、
// 両方の cookie を jar から落とす。投稿自体は
// リトライしない。拒否は配信されたとおり扱い、読者の次の投稿はクリーンなセッションで送信する（bbs.cgi は
// 次のやり取りで新しい MonaTicket を発行する）。
func (s *Service) scrubRejectedTicket(target string, resp *http.Response) bool {
	if s.Jar == nil || resp == nil {
		return false
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return false
	}
	rejected := strings.HasPrefix(resp.Header.Get("X-Chx-Error"), "E4000")
	banned := false
	for _, cookie := range resp.Cookies() {
		// BAN シグナルは値を持つ BAN cookie である
		// （観測された応答では BOONBOONBOON）。空の
		// BAN cookie は逆の意味であり、有効期限切れによる
		// クリアであるため、有効なチケットを失わせてはいけない。
		if strings.EqualFold(cookie.Name, "BAN") && cookie.Value != "" {
			banned = true
			break
		}
	}
	if !rejected && !banned {
		return false
	}
	if banned {
		s.Jar.RemoveCookie(u, "BAN")
	}
	s.Jar.RemoveCookie(u, "MonaTicket")
	log.Printf("post: bbs.cgi に保存済みセッションを拒否されたわ。MonaTicket/BAN cookie は捨てたで")
	return true
}

func (s *Service) classify(threadURL, target string, resp *http.Response, page string, noUplift, noDonguri bool, nt *newThreadInfo, eph ephemeralState) *Result {
	return s.classifyWithMeta(threadURL, target, resp, page, noUplift, noDonguri, nt, eph, submittedMeta{})
}

func (s *Service) classifyWithMeta(threadURL, target string, resp *http.Response, page string, noUplift, noDonguri bool, nt *newThreadInfo, eph ephemeralState, meta submittedMeta) *Result {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// リダイレクトが無効であるため、3xx は bbs.cgi が投稿者を先へ送っていることを意味する。
		// 成功した投稿の後にスレッドへ送るのが既知の挙動である。新規スレ立ての場合は
		// 送り先がそのまま新しいスレになるため、Location を ThreadURL とする。
		if location := resp.Header.Get("Location"); strings.Contains(location, "read.cgi") {
			if nt != nil {
				if base, err := url.Parse(target); err == nil {
					if resolved, err := resolveAction(base, location); err == nil {
						return &Result{Kind: KindSuccess, ThreadURL: resolved, Message: "スレ立てたで！", Subject: nt.subject}
					}
				}
			}
			return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！"}
		}
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "5ch 側が変な応答（リダイレクト）返してきたわ"}
	}
	if resp.StatusCode != http.StatusOK {
		message := "5ch 側でエラーになったわ"
		if resp.StatusCode == http.StatusForbidden {
			message = "5ch 側に投稿を拒否されたわ（403）"
		}
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: message, Detail: excerptText(page)}
	}
	// エラーページは、フォームを載せていてもエラーページのままである（一部のエラーページは再投稿用にフォームを出す）。読者自身のテキストを映していても同じである。
	// ＥＲＲＯＲ タイトルが決定的であり、ページ上の他の何よりも前にチェックする。
	if pageHasErrorTitle(page) {
		message, detail := classifyError(page)
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: message, Detail: detail}
	}
	// 確認フォームは成功フレーズより前にチェックする。
	// 確認ページは確認対象の投稿を映すため、書きこみました 自体を含むメッセージが、チェック順によっては
	// 実際には起きていない完了投稿として報告されてしまう。
	//
	// 新規スレ立てで UPLIFT 会員登録なしに送信すると、bbs.cgi は
	// 結果の代わりに UPLIFT ショップのページを返す (2026-12-17
	// のスパイクで確認済み) — 成功でも確認でもないため、
	// ここで会員登録が必要である旨のエラーにする。
	if nt != nil && strings.Contains(page, "UPLIFT Shop") {
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "スレ立てには UPLIFT 会員登録が要るみたいや。UPLIFT にチェックを入れて（会員設定済みなら）もう一回やってや"}
	}
	if confirmation, ok := extractConfirmation(page, target); ok {
		return s.buildConfirmationResultWithMeta(threadURL, confirmation, false, noUplift, noDonguri, nt, eph, meta, "5ch の書き込み確認画面が出たで。内容を見て、ボタンを押してや")
	}
	if strings.Contains(page, "書きこみました") {
		threadURL := threadURL
		if nt != nil {
			if link := extractNewThreadLink(page, target, nt.board); link != "" {
				threadURL = link
			}
			return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！", Subject: nt.subject}
		}
		return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！"}
	}
	message, detail := classifyError(page)
	return &Result{Kind: KindError, ThreadURL: threadURL, Message: message, Detail: detail}
}

var titlePattern = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title\s*>`)

func pageHasErrorTitle(page string) bool {
	match := titlePattern.FindStringSubmatch(page)
	if match == nil {
		return false
	}
	return strings.Contains(match[1], "ＥＲＲＯＲ") ||
		strings.Contains(strings.ToUpper(match[1]), "ERROR")
}

func errorMarkerIndex(text string) int {
	asciiIdx := strings.Index(text, "ERROR")
	fullIdx := strings.Index(text, "ＥＲＲＯＲ")
	switch {
	case asciiIdx < 0:
		return fullIdx
	case fullIdx < 0:
		return asciiIdx
	case asciiIdx < fullIdx:
		return asciiIdx
	default:
		return fullIdx
	}
}

func errorDetailExcerpt(full, body string, max int) string {
	src := full
	if body != "" {
		src = body
	}
	if idx := errorMarkerIndex(src); idx >= 0 {
		src = src[idx:]
	}
	return excerptRunes(src, max)
}

// classifyError は bbs.cgi エラーページを WebUI の言葉で名付け、5ch 自身のテキストを detail として残す。分類は
// 必然的にキーワードベースである（bbs.cgi の応答は散文 HTML であるため）。既知のパターンに一致しないものは、推測せず汎用エラーとしてそのまま表示する。リトライが規制を深める恐れがあるため、自動リトライは行わない。
func classifyError(page string) (message, detail string) {
	text, bodyText := extractVisibleTexts(page)
	detail = errorDetailExcerpt(text, bodyText, 300)
	switch {
	case !strings.Contains(text, "ERROR") && !strings.Contains(text, "ＥＲＲＯＲ"):
		return "5ch 側が変な応答返してきたわ草", detail
	case strings.Contains(text, "連続投稿") || strings.Contains(text, "連投") || strings.Contains(text, "もう少し時間を"):
		return "連投規制で書き込めんかったわ草。時間おいてもう一回やってや", detail
	case strings.Contains(text, "このスレッドには書き込めません") || strings.Contains(text, "書き込みはできません"):
		return "このスレには書き込めんで（DAT落ち・スレッドストップ等や）", detail
	case donguriBroken(text):
		return "どんぐりが枯れとったわ。acorn は捨てたから、もう一回書き込んでや", detail
	case isGuardLevelError(text):
		return "どんぐりレベルが足らんくて書き込めんかったわ", detail
	case strings.Contains(text, "規制"):
		return "5ch 側の規制で書き込めんかったわ", detail
	case strings.Contains(text, "本文") && (strings.Contains(text, "ありません") || strings.Contains(text, "入力")):
		return "入力内容に不備があったわ", detail
	default:
		return "5ch 側でエラーになったわ", detail
	}
}

// isGuardLevelError は、エラーページがどんぐりの警備員レベルを問題にしているかどうかを返す。
// どんぐり/警備員 という素の言葉だけでは不十分である。それらは定型文としても出てくるためである（一部の板では
// 投稿者の名前が 警備員[Lv.x] として表示される）。したがってレベル不足の
// シグナルが併記されている必要がある。そうでなければ、そのような板での無関係なエラー
// （例えば連投規制）がレベル問題として誤分類されてしまう。
func isGuardLevelError(text string) bool {
	if !strings.Contains(text, "どんぐり") && !strings.Contains(text, "警備員") {
		return false
	}
	for _, signal := range []string{"不足", "必要", "以上", "未満", "達していません", "レベルが"} {
		if strings.Contains(text, signal) {
			return true
		}
	}
	return false
}
