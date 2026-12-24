// Package post は Sync2ch-WebUI の 5ch 投稿
// （書き込み）を独自モジュールとして実装しとるんやで。読み取り経路（pkg/dat）や
// 同期からはわざわざ独立させとるんや。5ch が投稿フローを変えて
// このモジュールが壊れても、止まるのは投稿だけやで。
//
// 設計は、ユーザーが適応させた posting-research.md の条件に従っとるんやで。
//
//   - どんぐりの認証情報は、デフォルトでは使わへんし保存もせんのや。
//     サーバーは自分自身の未登録の警備員として投稿するんや。識別は
//     永続的な cookie jar（jar.go を見てや）とサーバーの自宅 IP で
//     やるんやで。板が投稿を拒否したら（レベル、ホスト規制、その他や）、
//     その拒否はそのまま表示するんや。回避しようとするもんは何も
//     あらへんのやで。オプトイン例外は2つや。UPLIFT（5ch の有料
//     メンバーシップ、uplift.go を見てや）と、どんぐりの警備員●
//     ログイン（donguri.go を見てや、WishList 12）や。運営者が
//     環境変数経由で渡す認証情報は ― 設定ストア経由では絶対
//     あらへん ― メモリ上にだけ保持して、セッションを取得するため
//     だけに使うんや。どっちが失敗しても、黙って上の未登録投稿へ
//     劣化するんやで。レベル稼ぎの自動投稿は絶対に入れへんのや。
//   - bbs.cgi が確認ページで答えたら、そのページの
//     内容は無修正で読者へ中継するんや。送信するのは読者自身のボタン押下だけやで（Confirm を見てや）。何も
//     確認を自動送信せんのやで。
//   - 確認ページへの唯一の機械的な変更は
//     フォームの送信経路や。cookie はサーバー側にあるから、
//     フォームは WebUI の中継エンドポイントへ向け直して、その
//     フィールドはサーバー側で運ぶんや。表示内容（投稿
//     プレビュー、注意事項）とフィールド値は、配信されたとおりそのままやで。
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
// *_test.go から true にするフックや。本番バイナリでは常に false やで。
var testAllowLoopback bool

const maxPendingConfirmations = 32

// DefaultUserAgent は Monazilla の慣習に従っとるんやで。読み取り経路の UA と揃えて、
// 投稿と読み取りが1つのクライアントとして見えるようにしとるんや。
const DefaultUserAgent = dat.DefaultUserAgent

// DefaultTimeout は bbs.cgi 往復1回を制限するんやで。HTTP サーバーの
// WriteTimeout は 15s やから、投稿はその十分内側で終わらなあかんのや。
const DefaultTimeout = 10 * time.Second

// confirmTTL は、中継した確認ページが送信可能なままでおれる時間やで。
// bbs.cgi 自身のセッションウィンドウは文書化されとらんのや。15分は
// 人間がボタンを押すには十分余裕があって、古いトークンが溜まらん程度に短いんやで。
const confirmTTL = 15 * time.Minute

// maxResponseSize は bbs.cgi レスポンスの上限やで。
const maxResponseSize = 1 << 20

// Kind は投稿か確認の結果カテゴリやで。
type Kind int

const (
	KindSuccess Kind = iota
	KindConfirmation
	KindError
)

// Confirmation は中継された bbs.cgi 確認ページやで。BodyHTML は
// ページのボディ内容（UTF-8）で、フォームコントロールと全ての
// アクティブコンテンツを取り除いたもんや。WebUI はそれを Token を送信する自前のフォームで包むんやで。
// 元のフィールド値はサーバーから決して出ていかへんのや。
type Confirmation struct {
	Token       string
	BodyHTML    string
	SubmitLabel string
}

// Result は Post か Confirm の結果やで。
type Result struct {
	Kind         Kind
	ThreadURL    string
	Message      string
	Detail       string
	PostedBody   string
	Subject      string
	Confirmation *Confirmation
}

func postedBody(fields []formField) string {
	for _, field := range fields {
		if field.Name == "MESSAGE" {
			return field.Value
		}
	}
	return ""
}

// formField は順序付きフォームの名前/値ペア1つやで。順序が大事なんや。
// bbs.cgi はフィールド順序を気にすると報告されとるし、
// 確認フォームのフィールドは配信された順序で再生されるんやで。
type formField struct {
	Name  string
	Value string
}

// SupportedThreadURL は、スレッド URL がこのモジュールで投稿できる形式かどうかを返すんやで。
// スレッドキーが unix タイムスタンプ数値（9桁以上）の read.cgi URL や。このチェックが大事なんは、
// ParseThreadURL がずれた形も受け付けるからや。したらばの
// /read.cgi/<category>/<board>/<key>/ は、例えば短い
// 板 ID をキースロットに入れるんや。そういうやつは、導出される bbs.cgi ターゲットと
// bbs/key フィールドが黙って間違ってまうんやで。タイムスタンプキーで同じ bbs.cgi プロトコルを話す板（5ch とその
// ミラー、open2ch 式の板）は通るんやで。
func SupportedThreadURL(threadURL string) bool {
	// したらばはここからは決して投稿できんのや。板 ID がどう見えてもやで。下の数字チェックが
	// たまたま今日の短い板 ID を拒否しとるけど、除外は
	// ネットワークの性質であって、ID の長さの性質やあらへんのやで。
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

// PostOptions は投稿フォームが提示する投稿ごとの選択を運ぶんやで。
type PostOptions struct {
	// NoUplift はこの1投稿を ― bbs.cgi が
	// 確認ページで答えたら、その再送信も ―
	// UPLIFT メンバーシップセッションなしで送信するんや。プロバイダが設定されとってもやで
	// （WishList 08：投稿フォームのチェックが外れた「UPLIFT で書き込むで」ボックスや）。影響を受けるのはこの投稿だけやで。
	// プロバイダのキャッシュ済みセッションはそのまま残して、
	// 次にオプトアウトせん投稿がまたそれを提示するんやで。したらば投稿はこのオプションを無視するんや。
	// メンバーシップセッションは元々そっちには適用されとらんからやで。
	NoUplift bool
	// NoDonguri はこの1投稿を ― bbs.cgi が確認ページで答えたら、
	// その再送信も ― どんぐり警備員●の acorn なしで送信するんや。
	// プロバイダが設定されとってもやで（WishList 12：投稿フォームの
	// チェックが外れた「どんぐりで書き込むで」ボックスや）。影響を
	// 受けるのはこの投稿だけやで。プロバイダのキャッシュ済み
	// セッションはそのまま残して、次にオプトアウトせん投稿がまた
	// それを提示するんやで。したらば投稿はこのオプションを
	// 無視するんや。どんぐりは元々そっちには適用されとらんからやで。
	NoDonguri bool
}

func (s *Service) Post(ctx context.Context, threadURL, name, mail, message string) (*Result, error) {
	return s.PostWithOptions(ctx, threadURL, name, mail, message, PostOptions{})
}

func (s *Service) PostWithOptions(ctx context.Context, threadURL, name, mail, message string, opts PostOptions) (*Result, error) {
	// したらば URL は最初にディスパッチするんや。その形は別物やからな
	// （dat.ParseShitarabaURL がホストを固定するんや）。数字の
	// 板 ID がそうせんかったら 5ch 形式チェックを通ってまうかもしれんし、
	// ずれたパスから導出された間違った bbs.cgi へ投稿されてまうからやで。
	if loc, ok := dat.ParseShitarabaURL(threadURL); ok {
		return s.postJBBS(ctx, threadURL, loc, name, mail, message)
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
	// フィールド順序は長年続く bbs.cgi フォームに従うんやで
	// （submit、key、FROM、mail、MESSAGE、bbs、time や）。フィールド順序は
	// bbs.cgi のプロキシチェックに影響すると報告されとるんや。
	fields := []formField{
		{Name: "submit", Value: "書き込む"},
		{Name: "key", Value: loc.Key},
		{Name: "FROM", Value: name},
		{Name: "mail", Value: mail},
		{Name: "MESSAGE", Value: message},
		{Name: "bbs", Value: loc.Board},
		{Name: "time", Value: strconv.FormatInt(time.Now().Unix(), 10)},
	}
	return s.submit(ctx, threadURL, bbsURL, threadURL, fields, opts.NoUplift, opts.NoDonguri)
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
	if pending.jbbs {
		return s.submitJBBS(ctx, pending.threadURL, pending.action, pending.action, pending.fields)
	}
	// 新規スレ立ての確認 (WishList 16): 再送信も新規スレとして
	// 分類して、成功時は新しいスレの URL を抜くんや。抜けへん
	// かったら subject.txt で探すんや。
	var nt *newThreadInfo
	if pending.newThread {
		if loc, ok := dat.ParseBoardURL(pending.threadURL); ok {
			nt = &newThreadInfo{boardURL: pending.threadURL, board: loc.Board, subject: pending.subject}
		}
	}
	result, err := s.doSubmit(ctx, pending.threadURL, pending.action, pending.action, pending.fields, pending.noUplift, pending.noDonguri, nt)
	if err != nil {
		return nil, err
	}
	if nt != nil {
		result = s.resolveNewThreadResult(ctx, nt, result)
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

func (s *Service) getBoundedPage(ctx context.Context, target, label string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build %s request: %w", label, err)
	}
	req.Header.Set("User-Agent", s.userAgent())
	resp, err := s.httpClient().Do(req)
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
	return s.doSubmit(ctx, threadURL, target, referer, fields, noUplift, noDonguri, nil)
}

func (s *Service) doSubmit(ctx context.Context, threadURL, target, referer string, fields []formField, noUplift, noDonguri bool, nt *newThreadInfo) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()

	sid := s.upliftSID(ctx, target, !noUplift)
	donguriAcorn := s.donguriAcorn(ctx, target, !noDonguri)

	body, err := encodeForm(fields)
	if err != nil {
		return nil, fmt.Errorf("encode post form: %w", err)
	}
	resp, raw, err := s.doFormPost(ctx, s.httpClientFor(target, sid, donguriAcorn), target, referer, body, "bbs.cgi")
	if err != nil {
		return nil, err
	}
	page := dat.DecodeSJIS(raw)
	staleTicket := s.scrubRejectedTicket(target, resp)
	result := s.classify(threadURL, target, resp, page, noUplift, noDonguri, nt)
	result.PostedBody = postedBody(fields)
	if staleTicket && result.Kind == KindError {
		result.Message = "5ch 側に古いセッション（MonaTicket）を拒否されたわ。セッションは捨てたから、もう一回書き込んでや"
	}
	if sid != "" && result.Kind == KindError && s.uplift != nil && upliftLoginRequired(page) {
		s.uplift.invalidate(sid)
	}
	if result.Kind == KindError && donguriBroken(page) {
		if donguriAcorn != "" {
			s.donguri.invalidate(donguriAcorn)
		} else {
			s.scrubBrokenAcorn(target)
		}
	}
	return result, nil
}

// scrubRejectedTicket は bbs.cgi の古いチケット拒否を扱うんやで。
// 保存した MonaTicket がサーバー側で期限切れになっとったら、
// bbs.cgi は投稿を拒否するんや。レスポンスは
// "X-Chx-Error: E4000" ヘッダを運んで、BAN cookie をセットするんや
// （BAN=BOONBOONBOON や）。その cookie が提示されとる間は、
// その後の投稿は全部 [BANBANBAN] として拒否されるんやで。ブラウザは
// cookie をクリアしてこれを肩をすくめてやり過ごすんや。専用ブラウザのユーザーがまさにこの答えに対して記録した対処法も
// （Jane Style スレ、2025-07 や）同じや。cookie を消すんやで。
// このモジュールの jar は設計上永続的やから、
// 放っとったら BAN cookie と古いチケットが無期限に全投稿へ乗り続けてまうんや。どっちかのシグナルがあったら、
// 両方の cookie を jar から落とすんやで。投稿自身は
// リトライせんのや。拒否は配信されたとおり立つんや。読者の次の投稿はクリーンなセッションで出ていくんやで（bbs.cgi は
// 次のやり取りで新しい MonaTicket を発行するんや）。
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
		// BAN シグナルは値を持つ BAN cookie やで
		// （観測された答えでは BOONBOONBOON や）。空の
		// BAN cookie は逆の形や。有効期限切れの
		// クリアやから、有効なチケットを失わせたらあかんのやで。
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

func (s *Service) classify(threadURL, target string, resp *http.Response, page string, noUplift, noDonguri bool, nt *newThreadInfo) *Result {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// リダイレクトが無効やから、3xx は bbs.cgi が投稿者を先へ送っとるってことやで。
		// 成功した投稿の後にスレッドへ送るのが知られた形やで。新規スレ立てやと
		// 送り先がそのまま新しいスレになるから、Location を ThreadURL にするんや。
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
	// エラーページは、フォームを載せとってもエラーページのままやで（一部のエラーページは再投稿用にフォームを出すんや）。読者自身のテキストを映しとっても同じや。
	// ＥＲＲＯＲ タイトルが決定的で、ページ上の他の何よりも前にチェックするんやで。
	if pageHasErrorTitle(page) {
		message, detail := classifyError(page)
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: message, Detail: detail}
	}
	// 確認フォームは成功フレーズより前にチェックするんやで。
	// 確認ページは確認対象の投稿を映すから、書きこみました 自体を含むメッセージは、そうせんかったら
	// 起こらへんかった完了投稿として報告されてまうんやで。
	//
	// 新規スレ立てで UPLIFT 会員登録なしに送ると、bbs.cgi は
	// 結果の代わりに UPLIFT ショップのページを返す (2026-12-17
	// のスパイクで確認済み) — 成功でも確認でもあらへんから、
	// ここで会員登録が要る旨のエラーにするんや。
	if nt != nil && strings.Contains(page, "UPLIFT Shop") {
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "スレ立てには UPLIFT 会員登録が要るみたいや。UPLIFT にチェックを入れて（会員設定済みなら）もう一回やってや"}
	}
	if confirmation, ok := extractConfirmation(page, target); ok {
		return s.buildConfirmationResult(threadURL, confirmation, false, noUplift, noDonguri, nt, "5ch の書き込み確認画面が出たで。内容を見て、ボタンを押してや")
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

// classifyError は bbs.cgi エラーページを WebUI の言葉で名付けて、5ch 自身のテキストを detail として残すんやで。分類は
// 必然的にキーワードベースや（bbs.cgi の答えは散文 HTML やからな）。知られたパターンにマッチせんもんは、推測せんと汎用エラーとしてそのまま表示するんや。何も自動ではリトライせんのやで。リトライが規制を深めるかもしれんからや。
func classifyError(page string) (message, detail string) {
	text := visibleText(page)
	detail = excerptRunes(text, 300)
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

// isGuardLevelError は、エラーページがどんぐりの警備員レベルを責めとるかどうかを返すんやで。
// どんぐり/警備員 って素の言葉だけでは足らんのや。それらは定型文としても出てくるからな（一部の板では
// 投稿者の名前が 警備員[Lv.x] として映されるんや）。せやからレベル不足の
// シグナルが一緒に無かったらあかんのや。せんかったら、そういう板での無関係なエラー
// （例えば 連投規制 や）がレベル問題として誤ってラベルされてまうんやで。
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
