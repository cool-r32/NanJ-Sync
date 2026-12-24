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

// jbbs.go はしたらば（JBBS）スレへの投稿を実装しとるんやで。
// post.go の 5ch 経路の兄弟であって、その亜種やあらへんのや。
// 5ch の submit/classify コードには一切触らへん。JBBS の
// 違いは全部ここに集めとるんやで。
//
// JBBS の write.cgi フォームは、jbbs.shitaraba.net が出して
// 専用ブラウザが実装しとるやつや（フィールド集合と順序は
// JDim の ArticleJBBS::create_write_message に従うんや。それは
// 板自身の投稿フォームを写したもんや。同じフィールドは
// ブラウザのフォームでも hidden な DIR/BBS/KEY/TIME 入力として出てくるで）：
//
//	POST {scheme}://jbbs.shitaraba.net/bbs/write.cgi/<category>/<board>/<key>/
//	BBS=<board> KEY=<key> DIR=<category> TIME=<unix seconds>
//	submit=書き込む NAME=.. MAIL=.. MESSAGE=..
//
// 全部 EUC-JP やで。フォーム値もレスポンスページもや。
// 5ch の Shift_JIS とは違うんや。セッションはブラウザみたいに cookie ベースや。
// cookie が無かったら、write.cgi は投稿をフォームに載せた 書き込み確認
// ページを返すんや。そのフォームを送信したら投稿が完了して cookie がセットされるから、
// その後の投稿は一発で通るんやで。それはまさに Service が
// 5ch 向けに既にやっとる中継と一緒や。cookie jar は共有やで。cookie は
// ホストをキーにしとるから、JBBS セッションは 5ch セッションと
// 同じ本番ボリュームのファイルに永続化されるんやで。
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

func (s *Service) postJBBS(ctx context.Context, threadURL string, loc dat.ShitarabaLocation, name, mail, message string) (*Result, error) {
	// フィールド順序は、専用ブラウザが送る板自身の投稿フォームに従うんやで
	// （BBS、KEY、DIR、TIME、submit、
	// NAME、MAIL、MESSAGE や）。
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
	return s.submitJBBS(ctx, threadURL, writeCGIURL(loc), loc.ThreadURL(loc.Key), fields)
}

// submitJBBS は write.cgi への POST を1回やって、レスポンスを
// 分類するんやで。リトライはせん。5ch 経路とまったく一緒や。referer は
// 最初の投稿やったらスレッド URL、確認の再送信やったら write.cgi URL
// 自身や。ブラウザや専用クライアントが2つのリクエストを繋ぐやり方を写しとるんやで。送信した
// フィールドは分類器へ渡るんや。write.cgi が
// 自分では送信可能なフォームを持たん確認ページを返したら、
// 保留中の確認はまさにこれらのフィールドを再送信することにフォールバックするんやで（classifyJBBS を見てや）。
func (s *Service) submitJBBS(ctx context.Context, threadURL, target, referer string, fields []formField) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()

	body, err := encodeFormEUC(fields)
	if err != nil {
		return nil, fmt.Errorf("encode post form: %w", err)
	}
	resp, raw, err := s.doFormPost(ctx, s.httpClient(), target, referer, body, "write.cgi")
	if err != nil {
		return nil, err
	}
	result := s.classifyJBBS(threadURL, target, resp, dat.DecodeEUCJP(raw), fields)
	result.PostedBody = postedBody(fields)
	return result, nil
}

// classifyJBBS は write.cgi レスポンスを Result へ変換するんやで。
// target はフォームが POST された URL や（確認フォームの action を解決する
// ベースや）。submitted は
// 今 POST したフィールド集合や（フォームなし確認ページ向けのフォールバック
// ペイロードや。下を見てや）。チェックの
// 順序は 5ch 分類器の教訓を写しとるんや。エラー
// シグナルが決定的で、ページ上の他の何よりも優先するんやで。
// 確認フォームは成功フレーズより前にチェックするんや。確認ページは
// 確認対象の投稿を映しとるからやで。
//
// write.cgi は日本語の散文だけやなく、2ch 系のマーカープロトコルも話すんや。
// そのページは機械可読なコメント <!-- 2ch_X:true -->（成功）、<!-- 2ch_X:error -->
// （エラー）、<!-- 2ch_X:cookie -->（cookie 確認）を載せられるんやで。
// 専用クライアント（JDim、meriken のブラウザ、twopy）は
// タイトルと並んでこれらのマーカーで分類しとるから、この分類器も
// それらを尊重するんや。エラーマーカーはエラーチェックに加わるんやで
// （再投稿フォームを載せたエラーページを確認として中継したら絶対あかんのや）。成功マーカーは
// 成功チェックに加わるんや。確認フォームの後やで。マーカーは
// 映された投稿テキストで偽造できんからや（write.cgi が
// それを HTML エスケープするんや）。せやけど順序付けにコストはかからへんのやで。
func (s *Service) classifyJBBS(threadURL, target string, resp *http.Response, page string, submitted []formField) *Result {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// スレッドへ戻るリダイレクトは投稿が着地したってことやで。
		// 専用クライアントも write.cgi のリダイレクトを
		// 同じように成功として扱っとるんや。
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

	// write.cgi は一部の失敗を、HTML ページやなくて "ERROR" で始まるプレーンテキストの
	// ボディとして報告することもあるんやで。
	// どっちの形もステータス 200 でもエラーや。2ch_X:error コメントだけでマークされた
	// エラーページも同じやで。
	if pageHasErrorTitle(page) || strings.Contains(page, "2ch_X:error") ||
		strings.HasPrefix(strings.TrimSpace(visibleText(page)), "ERROR") {
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: classifyJBBSError(page), Detail: excerptText(page)}
	}

	const confirmPrompt = "したらばの書き込み確認画面が出たで。内容を見て、ボタンを押してや"
	if confirmation, ok := extractWriteConfirmation(page, target); ok {
		return s.buildConfirmationResult(threadURL, confirmation, true, false, false, nil, confirmPrompt)
	}

	// 自分では送信可能なフォームを持たん確認ページや。
	// ページのシグナル（書き込み確認 タイトルか
	// 2ch_X:cookie マーカーや）が、投稿が
	// レスポンスが今セットした cookie のために保留されとるって言っとるんや。JDim の JBBS 経路は
	// cookie が存在するようになったら元の投稿を再送信してこの形を完了させるんや。せやから保留中の確認は
	// フィールドを送信されたとおりそのまま運ぶんやで。読者の
	// ボタン押下がそれらを同じ write.cgi ターゲットへ送るんや。
	if jbbsConfirmationSignal(page) {
		fallback := &extractedConfirmation{
			action:      target,
			fields:      submitted,
			bodyHTML:    confirmationBody(page),
			submitLabel: "書き込む",
		}
		return s.buildConfirmationResult(threadURL, fallback, true, false, false, nil, confirmPrompt)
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

// classifyJBBSError は write.cgi エラーページを WebUI の言葉で名付けるんやで。
// 5ch 分類器と同じでキーワードベースや（write.cgi の答えは散文やからな）。
// レスポンス自身のテキストは呼び出し側が Result の detail として残すんや。何も
// 自動ではリトライせんのやで。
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
