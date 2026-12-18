package post

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"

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

// SupportedShitarabaThreadURL は、スレッド URL がこのモジュールで投稿できる
// したらば形式かどうかを返すんやで。jbbs.shitaraba.net 上の read.cgi URL で、
// 数字の板 ID とスレッドキーを持つやつや。DAT 層が取得するのと
// 同じ形やで（dat.ParseShitarabaURL や）。
func SupportedShitarabaThreadURL(threadURL string) bool {
	_, ok := dat.ParseShitarabaURL(threadURL)
	return ok
}

// PostableThreadURL は、サービスがそのスレッド URL へそもそも投稿できるかどうかを返すんやで。
// 5ch 形式（SupportedThreadURL）か、したらば形式
// （SupportedShitarabaThreadURL）やったら投稿できるんや。WebUI は
// これを使って、スレッドページに 書き込み リンクを出すかどうかと、
// 投稿エンドポイントがその URL を受け付けるかどうかを決めとるんやで。
func PostableThreadURL(threadURL string) bool {
	return SupportedThreadURL(threadURL) || SupportedShitarabaThreadURL(threadURL)
}

// writeCGIURL は、パース済みの位置からスレッドの write.cgi エンドポイントを組み立てるんやで。
func writeCGIURL(loc dat.ShitarabaLocation) string {
	return loc.Scheme + "://" + loc.Host + "/bbs/write.cgi/" +
		loc.Category + "/" + loc.Board + "/" + loc.Key + "/"
}

// readCGIURL は、パース済みの位置から正規のスレッド URL を再構築するんやで
// （保存されとる URL を正規化したもんや）。
func readCGIURL(loc dat.ShitarabaLocation) string {
	return loc.Scheme + "://" + loc.Host + "/bbs/read.cgi/" +
		loc.Category + "/" + loc.Board + "/" + loc.Key + "/"
}

// EncodeEUCJP は UTF-8 テキストを EUC-JP バイト列へ変換するんやで。JBBS の
// ワイヤーエンコーディングや。EncodeSJIS と同じで、EUC-JP で
// 表現できんルーンは、変換を中断せんと '?' に置き換えるんやで。
func EncodeEUCJP(value string) ([]byte, error) {
	encoded, _, err := transform.String(japanese.EUCJP.NewEncoder(), value)
	if err == nil {
		return []byte(encoded), nil
	}
	var buf bytes.Buffer
	for _, r := range value {
		encodedRune, _, err := transform.String(japanese.EUCJP.NewEncoder(), string(r))
		if err != nil {
			buf.WriteByte('?')
			continue
		}
		buf.WriteString(encodedRune)
	}
	return buf.Bytes(), nil
}

// decodeEUCJP は write.cgi レスポンスボディを UTF-8 へ変換するんやで。
func decodeEUCJP(raw []byte) string {
	decoded, _, err := transform.String(japanese.EUCJP.NewDecoder(), string(raw))
	if err != nil {
		return string(raw)
	}
	return decoded
}

// encodeFormEUC は encodeForm の Shift_JIS の代わりに EUC-JP を使う版やで。
// 各名前と値をまず EUC-JP エンコードして、それから
// パーセントエンコードするんや。指定されたフィールド順序でやで。
func encodeFormEUC(fields []formField) ([]byte, error) {
	var buf bytes.Buffer
	for i, field := range fields {
		if i > 0 {
			buf.WriteByte('&')
		}
		name, err := escapeEUC(field.Name)
		if err != nil {
			return nil, err
		}
		value, err := escapeEUC(field.Value)
		if err != nil {
			return nil, err
		}
		buf.WriteString(name)
		buf.WriteByte('=')
		buf.WriteString(value)
	}
	return buf.Bytes(), nil
}

func escapeEUC(value string) (string, error) {
	encoded, err := EncodeEUCJP(value)
	if err != nil {
		return "", err
	}
	return url.QueryEscape(string(encoded)), nil
}

// postJBBS はしたらばスレへの最初の投稿を送信するんやで。Post は
// 既に URL を dat.ParseShitarabaURL で照合済みやで。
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
	return s.submitJBBS(ctx, threadURL, writeCGIURL(loc), readCGIURL(loc), fields)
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build post request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Referer", referer)

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("post to write.cgi: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return nil, fmt.Errorf("read write.cgi response: %w", err)
	}
	if len(raw) > maxResponseSize {
		return nil, fmt.Errorf("write.cgi response exceeds %d bytes", maxResponseSize)
	}
	result := s.classifyJBBS(threadURL, target, resp, decodeEUCJP(raw), fields)
	// 書き込み履歴 (WishList 18) の抜粋用や (5ch 側と同じ理由で)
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

	if confirmation, ok := extractWriteConfirmation(page, target); ok {
		token, err := s.storePending(threadURL, confirmation, true, false, false, nil)
		if err == nil {
			return &Result{
				Kind:      KindConfirmation,
				ThreadURL: threadURL,
				Message:   "したらばの書き込み確認画面が出たで。内容を見て、ボタンを押してや",
				Confirmation: &Confirmation{
					Token:       token,
					BodyHTML:    confirmation.bodyHTML,
					SubmitLabel: confirmation.submitLabel,
				},
			}
		}
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "確認画面を中継できんかったわ。もう一回やってや"}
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
		token, err := s.storePending(threadURL, fallback, true, false, false, nil)
		if err == nil {
			return &Result{
				Kind:      KindConfirmation,
				ThreadURL: threadURL,
				Message:   "したらばの書き込み確認画面が出たで。内容を見て、ボタンを押してや",
				Confirmation: &Confirmation{
					Token:       token,
					BodyHTML:    fallback.bodyHTML,
					SubmitLabel: fallback.submitLabel,
				},
			}
		}
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "確認画面を中継できんかったわ。もう一回やってや"}
	}

	if strings.Contains(page, "書きこみました") || strings.Contains(page, "2ch_X:true") {
		return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！"}
	}

	return &Result{Kind: KindError, ThreadURL: threadURL, Message: classifyJBBSError(page), Detail: excerptText(page)}
}

// jbbsConfirmationSignal は、write.cgi ページが cookie 確認画面として
// 自分を提示しとるかどうかを返すんやで。専用クライアントがキーにするシグナルで判断するんや。
// 書き込み確認 タイトルか、ボディ内の <!-- 2ch_X:cookie --> マーカーやで。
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

// extractWriteConfirmation は write.cgi 向けの extractConfirmation の双子やで。
// action が write.cgi へ POST する最初のフォームを見つけて、解決済み action、
// ボタン押下が送信するはずの順序付きフィールド、表示用のボディ
// コンテンツへ分割するんや。ページが write.cgi フォームを載せてへんかったら ok は false や。
// つまり確認ページやあらへんってことやで。
func extractWriteConfirmation(page, baseURL string) (*extractedConfirmation, bool) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, false
	}
	var action string
	formOpenEnd := -1
	for _, loc := range formTagPattern.FindAllStringIndex(page, -1) {
		tag := page[loc[0]:loc[1]]
		if strings.HasPrefix(strings.ToLower(tag), "</") {
			continue
		}
		resolved, err := resolveAction(base, parseAttrs(tag)["action"])
		if err != nil || !strings.Contains(resolved, "write.cgi") {
			continue
		}
		action, formOpenEnd = resolved, loc[1]
		break
	}
	if formOpenEnd < 0 {
		return nil, false
	}
	region := page[formOpenEnd:]
	if loc := formTagPattern.FindStringIndex(region); loc != nil &&
		strings.HasPrefix(strings.ToLower(region[loc[0]:loc[1]]), "</") {
		region = region[:loc[0]]
	}

	fields, submitLabel := extractFormFields(region)
	return &extractedConfirmation{
		action:      action,
		fields:      fields,
		bodyHTML:    confirmationBody(page),
		submitLabel: submitLabel,
	}, true
}
