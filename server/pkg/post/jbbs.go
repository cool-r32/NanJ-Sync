package post

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
)

// jbbs.go はしたらば（JBBS）スレへの投稿を実装する。
// post.go の 5ch 経路の兄弟であり、その亜種ではない。
// 5ch の submit/classify コードには一切触らない。JBBS の
// 違いはすべてここに集める。
//
// JBBS の write.cgi フォームは、jbbs.shitaraba.net が出して
// 専用ブラウザが実装しているもの（フィールド集合と順序は
// JDim の ArticleJBBS::create_write_message に従う。それは
// 板自身の投稿フォームを写したもの。同じフィールドは
// ブラウザのフォームでも hidden な DIR/BBS/KEY/TIME 入力として出てくる）：
//
//	POST {scheme}://jbbs.shitaraba.net/bbs/write.cgi/<category>/<board>/<key>/
//	BBS=<board> KEY=<key> DIR=<category> TIME=<unix seconds>
//	submit=書き込む NAME=.. MAIL=.. MESSAGE=..
//
// すべて EUC-JP（フォーム値もレスポンスページも）。
// 5ch の Shift_JIS とは異なる。セッションはブラウザ同様 cookie ベース。
// cookie が無ければ、write.cgi は投稿をフォームに載せた 書き込み確認
// ページを返す。そのフォームを送信すると投稿が完了して cookie がセットされ、
// その後の投稿は一発で通る。これは Service が
// 5ch 向けに既に行っている中継と同じ。cookie jar は共有。cookie は
// ホストをキーにしているため、JBBS セッションは 5ch セッションと
// 同じ本番ボリュームのファイルに永続化される。
func SupportedShitarabaThreadURL(threadURL string) bool {
	_, ok := dat.ParseShitarabaURL(threadURL)
	return ok
}

func PostableThreadURL(threadURL string) bool {
	return SupportedThreadURL(threadURL) || SupportedShitarabaThreadURL(threadURL)
}

func writeCGIURL(loc dat.ShitarabaLocation) string {
	return loc.Scheme + "://" + loc.Host + "/bbs/write.cgi/" +
		loc.Category + "/" + loc.Board + "/" + loc.Key + "/"
}

func (s *Service) postJBBS(ctx context.Context, threadURL string, loc dat.ShitarabaLocation, name, mail, message, defaultAction string) (*Result, error) {
	// フィールド順序は、専用ブラウザが送る板自身の投稿フォームに従う
	// （BBS、KEY、DIR、TIME、submit、
	// NAME、MAIL、MESSAGE）。
	fields := []formField{
		{Name: "BBS", Value: loc.Board},
		{Name: "KEY", Value: loc.Key},
		{Name: "DIR", Value: loc.Category},
		{Name: "TIME", Value: strconv.FormatInt(time.Now().Unix(), 10)},
		{Name: "submit", Value: "書き込む"},
		{Name: "NAME", Value: name},
		{Name: "MAIL", Value: mail},
		{Name: "MESSAGE", Value: message},
	}
	var eph ephemeralState
	if s.ephemeral {
		eph = ephemeralState{active: true, jar: newEphemeralJar()}
	}
	meta := submittedMeta{name: name, mail: mail, defaultAction: defaultAction}
	return s.submitJBBSWithState(ctx, threadURL, writeCGIURL(loc), loc.ThreadURL(loc.Key), fields, eph, meta)
}

func (s *Service) submitJBBS(ctx context.Context, threadURL, target, referer string, fields []formField) (*Result, error) {
	return s.submitJBBSWithState(ctx, threadURL, target, referer, fields, ephemeralState{}, submittedMeta{})
}

func (s *Service) submitJBBSWithState(ctx context.Context, threadURL, target, referer string, fields []formField, eph ephemeralState, meta submittedMeta) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()

	body, err := encodeFormEUC(fields)
	if err != nil {
		return nil, fmt.Errorf("encode post form: %w", err)
	}
	resp, raw, err := s.doFormPost(ctx, s.httpClientForJar(eph.jar, target, "", ""), target, referer, body, "write.cgi")
	if err != nil {
		return nil, err
	}
	result := s.classifyJBBSWithMeta(threadURL, target, resp, dat.DecodeEUCJP(raw), fields, eph, meta)
	result.PostedBody = postedBody(fields)
	applySubmittedMeta(result, meta)
	return result, nil
}

// classifyJBBS は write.cgi レスポンスを Result へ変換する。
// target はフォームが POST された URL（確認フォームの action を解決する
// ベース）。submitted は
// 今 POST したフィールド集合（フォームなし確認ページ向けのフォールバック
// ペイロード。下を参照）。チェックの
// 順序は 5ch 分類器の教訓を写している。エラー
// シグナルが決定的で、ページ上の他の何よりも優先する。
// 確認フォームは成功フレーズより前にチェックする。確認ページは
// 確認対象の投稿を映しているため。
//
// write.cgi は日本語の散文だけでなく、2ch 系のマーカープロトコルも話す。
// そのページは機械可読なコメント <!-- 2ch_X:true -->（成功）、<!-- 2ch_X:error -->
// （エラー）、<!-- 2ch_X:cookie -->（cookie 確認）を載せられる。
// 専用クライアント（JDim、meriken のブラウザ、twopy）は
// タイトルと並んでこれらのマーカーで分類しているため、この分類器も
// それらを尊重する。エラーマーカーはエラーチェックに加わる
// （再投稿フォームを載せたエラーページを確認として中継してはならない）。成功マーカーは
// 成功チェックに加わる（確認フォームの後）。マーカーは
// 映された投稿テキストで偽造できないため（write.cgi が
// それを HTML エスケープする）、順序付けにコストはかからない。
func (s *Service) classifyJBBS(threadURL, target string, resp *http.Response, page string, submitted []formField, eph ephemeralState) *Result {
	return s.classifyJBBSWithMeta(threadURL, target, resp, page, submitted, eph, submittedMeta{})
}

func (s *Service) classifyJBBSWithMeta(threadURL, target string, resp *http.Response, page string, submitted []formField, eph ephemeralState, meta submittedMeta) *Result {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// スレッドへ戻るリダイレクトは投稿が着地したことを示す。
		// 専用クライアントも write.cgi のリダイレクトを
		// 同じように成功として扱っている。
		if location := resp.Header.Get("Location"); strings.Contains(location, "read.cgi") {
			return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！"}
		}
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "したらば側が変な応答（リダイレクト）返してきたわ"}
	}
	if resp.StatusCode != http.StatusOK {
		message := "したらば側でエラーになったわ"
		if resp.StatusCode == http.StatusForbidden {
			message = "したらば側に投稿を拒否されたわ（403）"
		}
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: message, Detail: excerptText(page)}
	}

	// write.cgi は一部の失敗を、HTML ページではなく "ERROR" で始まるプレーンテキストの
	// ボディとして報告することもある。
	// どちらの形もステータス 200 でもエラー。2ch_X:error コメントだけでマークされた
	// エラーページも同じ。
	if pageHasErrorTitle(page) || strings.Contains(page, "2ch_X:error") ||
		strings.HasPrefix(strings.TrimSpace(visibleText(page)), "ERROR") {
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: classifyJBBSError(page), Detail: excerptText(page)}
	}

	const confirmPrompt = "したらばの書き込み確認画面が出たで。内容を見て、ボタンを押してや"
	if confirmation, ok := extractWriteConfirmation(page, target); ok {
		return s.buildConfirmationResultWithMeta(threadURL, confirmation, true, false, false, nil, eph, meta, confirmPrompt)
	}

	// 自分では送信可能なフォームを持たない確認ページ。
	// ページのシグナル（書き込み確認 タイトルか
	// 2ch_X:cookie マーカー）が、投稿が
	// レスポンスが今セットした cookie のために保留されていることを示す。JDim の JBBS 経路は
	// cookie が存在するようになったら元の投稿を再送信してこの形を完了させる。そのため保留中の確認は
	// フィールドを送信されたとおりそのまま運ぶ。読者の
	// ボタン押下がそれらを同じ write.cgi ターゲットへ送る。
	if jbbsConfirmationSignal(page) {
		fallback := &extractedConfirmation{
			action:      target,
			fields:      submitted,
			bodyHTML:    confirmationBody(page),
			submitLabel: "書き込む",
		}
		return s.buildConfirmationResultWithMeta(threadURL, fallback, true, false, false, nil, eph, meta, confirmPrompt)
	}

	if strings.Contains(page, "書きこみました") || strings.Contains(page, "2ch_X:true") {
		return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！"}
	}

	return &Result{Kind: KindError, ThreadURL: threadURL, Message: classifyJBBSError(page), Detail: excerptText(page)}
}

func jbbsConfirmationSignal(page string) bool {
	if strings.Contains(page, "2ch_X:cookie") {
		return true
	}
	match := titlePattern.FindStringSubmatch(page)
	return match != nil && strings.Contains(match[1], "書き込み確認")
}

// classifyJBBSError は write.cgi エラーページを WebUI の言葉で名付ける。
// 5ch 分類器と同じくキーワードベース（write.cgi の応答は散文のため）。
// レスポンス自身のテキストは呼び出し側が Result の detail として残す。何も
// 自動ではリトライしない。
func classifyJBBSError(page string) string {
	text := visibleText(page)
	switch {
	case !strings.Contains(text, "ERROR") && !strings.Contains(text, "ＥＲＲＯＲ"):
		return "したらば側が変な応答返してきたわ草"
	case strings.Contains(text, "連投") || strings.Contains(text, "連続投稿") || strings.Contains(text, "投稿間隔") ||
		strings.Contains(text, "時間をあけて") || strings.Contains(text, "時間を空けて") || strings.Contains(text, "もう少し時間を"):
		return "投稿間隔の規制で書き込めんかったわ草。時間おいてもう一回やってや"
	case strings.Contains(text, "スレッドがありません") || strings.Contains(text, "スレッドが存在しません") ||
		strings.Contains(text, "このスレッドには書き込めません") || strings.Contains(text, "書き込みはできません"):
		return "このスレには書き込めんで（スレッドがあらへんわ）"
	case strings.Contains(text, "規制"):
		return "したらば側の規制で書き込めんかったわ"
	case strings.Contains(text, "本文") && (strings.Contains(text, "ありません") || strings.Contains(text, "入力")):
		return "入力内容に不備があったわ"
	default:
		return "したらば側でエラーになったわ"
	}
}

func isWriteCGIPath(p string) bool {
	return strings.HasPrefix(strings.ToLower(p), "/bbs/write.cgi/") || strings.HasSuffix(strings.ToLower(p), "/write.cgi")
}

func extractWriteConfirmation(page, baseURL string) (*extractedConfirmation, bool) {
	return extractConfirmationForm(page, baseURL, isWriteCGIPath)
}
