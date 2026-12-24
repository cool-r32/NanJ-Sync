package post

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/romtenma/monasync/pkg/dat"
)

// jbbs_test.go はしたらば（JBBS）投稿経路をモックの write.cgi に対して試すんやで。ParseShitarabaURL は実際の jbbs.shitaraba.net ホストだけを受け付けるから、DAT 層のしたらばテストと同じで、リクエストはホスト書き換えトランスポートでローカルのテストサーバーへ迂回させるんやで。テストは決して実際のしたらばには届かへんのや。

const (
	jbbsThreadURL  = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"
	jbbsWritePath  = "/bbs/write.cgi/computer/44649/1504256668/"
	jbbsSession    = "JBBSSESS=mock-jbbs-1"
	jbbsServedTime = "1700000000"
)

// jbbsRequest はモックが受け取った write.cgi POST 1つやで。フォームは EUC-JP からテキストへデコード済みや。
type jbbsRequest struct {
	path    string
	fields  []formField
	referer string
	ua      string
	cookie  string
}

func (c *jbbsRequest) field(name string) (string, bool) {
	return fieldValue(c.fields, name)
}

// mockJBBS は jbbs.shitaraba.net の write.cgi の代わりを務めるんやで。そのスクリプトは実際の確認フローを写しとるんや。
//
//   - hidden な "ticket" フィールドを運ぶフォームは確認の送信やで。セッション cookie があったら成功して、無かったらエラーやで。
//   - セッション cookie なしで "confirm" で始まる MESSAGE は 書き込み確認 ページで答えて cookie をセットするんやで。
//   - MESSAGE "kisei" は ＥＲＲＯＲ ページで答えるんや（ホスト規制や）。MESSAGE "rentou" はプレーンテキストの "ERROR: ..." ボディで答えるんやで（間隔規制や）。
//   - それ以外は全部一発で成功するんやで。
type mockJBBS struct {
	mu       sync.Mutex
	requests []jbbsRequest
}

func (m *mockJBBS) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	fields := decodePostedFormEUC(raw)
	m.mu.Lock()
	m.requests = append(m.requests, jbbsRequest{
		path:    r.URL.Path,
		fields:  fields,
		referer: r.Header.Get("Referer"),
		ua:      r.Header.Get("User-Agent"),
		cookie:  r.Header.Get("Cookie"),
	})
	m.mu.Unlock()

	message, _ := fieldValue(fields, "MESSAGE")
	_, isConfirm := fieldValue(fields, "ticket")
	hasCookie := strings.Contains(r.Header.Get("Cookie"), jbbsSession)

	writeEUC := func(page string) {
		encoded, err := EncodeEUCJP(page)
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "text/html; charset=EUC-JP")
		_, _ = w.Write(encoded)
	}

	switch {
	case isConfirm:
		if !hasCookie {
			writeEUC(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - Cookie が確認できません。</body></html>`)
			return
		}
		writeEUC(jbbsSuccessPage())
	case strings.HasPrefix(message, "confirm") && !hasCookie:
		w.Header().Set("Set-Cookie", jbbsSession+"; Path=/")
		writeEUC(jbbsConfirmationPage(fields))
	case message == "kisei":
		writeEUC(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - このホストは規制中です。</body></html>`)
	case message == "rentou":
		encoded, err := EncodeEUCJP("ERROR: 投稿間隔が短すぎます。しばらく時間を空けてから投稿してください。")
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "text/plain; charset=EUC-JP")
		_, _ = w.Write(encoded)
	default:
		writeEUC(jbbsSuccessPage())
	}
}

func (m *mockJBBS) captured() []jbbsRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]jbbsRequest{}, m.requests...)
}

func jbbsSuccessPage() string {
	return `<html><head><title>書きこみました</title></head><body>書きこみました。<br>` +
		`<a href="/bbs/read.cgi/computer/44649/1504256668/">スレに戻る</a></body></html>`
}

// jbbsConfirmationPage は write.cgi の cookie なし確認画面を写しとるんやで。■ 書き込み確認 ■ 見出し、投稿プレビュー、cookie の通知、投稿を hidden フィールドとして運ぶフォームや。TIME は固定の配信値やから、テストは中継がフィールドを配信されたとおりそのまま再生することを証明できるんやで。
func jbbsConfirmationPage(fields []formField) string {
	get := func(name string) string {
		value, _ := fieldValue(fields, name)
		return escapeHTML(value)
	}
	return `<html><head><title>書き込み確認</title></head><body>` +
		`■ 書き込み確認 ■<br>書きこみ＆クッキー確認<br>` +
		`名前：` + get("NAME") + `<br>メール：` + get("MAIL") + `<br>本文：` + get("MESSAGE") + `<br>` +
		`現在、荒らし対策でクッキーを設定していないと書きこみできないようにしています。<br>` +
		`<form method="POST" action="/bbs/write.cgi/computer/44649/1504256668/">` +
		`<input type="hidden" name="DIR" value="computer">` +
		`<input type="hidden" name="BBS" value="44649">` +
		`<input type="hidden" name="KEY" value="1504256668">` +
		`<input type="hidden" name="TIME" value="` + jbbsServedTime + `">` +
		`<input type="hidden" name="NAME" value="` + get("NAME") + `">` +
		`<input type="hidden" name="MAIL" value="` + get("MAIL") + `">` +
		`<input type="hidden" name="MESSAGE" value="` + get("MESSAGE") + `">` +
		`<input type="hidden" name="ticket" value="j-6789">` +
		`<input type="submit" name="submit" value="書き込む">` +
		`</form></body></html>`
}

// decodePostedFormEUC は encodeFormEUC を逆転させるんやで。分割して、raw な EUC-JP バイト列へパーセントデコードして、テキストへデコードするんや。フィールド順序は保持されるんやで。
func decodePostedFormEUC(raw []byte) []formField {
	var fields []formField
	for _, pair := range strings.Split(string(raw), "&") {
		name, value, _ := strings.Cut(pair, "=")
		decodedName, err := url.QueryUnescape(name)
		if err != nil {
			continue
		}
		decodedValue, err := url.QueryUnescape(value)
		if err != nil {
			continue
		}
		fields = append(fields, formField{
			Name:  dat.DecodeEUCJP([]byte(decodedName)),
			Value: dat.DecodeEUCJP([]byte(decodedValue)),
		})
	}
	return fields
}

// jbbsRewriteTransport は jbbs.shitaraba.net 宛のリクエストをローカルのモックサーバーへ迂回させるんやで。
type jbbsRewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t jbbsRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	return t.base.RoundTrip(clone)
}

// newMockJBBSService は、サービスの実際の cookie jar を使いながらモックの write.cgi と話す HTTP クライアントを持つ Service を構築するんやで。リダイレクトはデフォルトクライアントとまさに同じで無効や。
func newMockJBBSService(t *testing.T) (*Service, *mockJBBS) {
	t.Helper()
	mock := &mockJBBS{}
	return newJBBSServiceWithHandler(t, mock.handler), mock
}

// newJBBSServiceWithHandler は、スクリプト化されたモックの代わりに単発ハンドラ向けの newMockJBBSService やで。
func newJBBSServiceWithHandler(t *testing.T, handler http.HandlerFunc) *Service {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse mock server URL: %v", err)
	}
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	service.Client = &http.Client{
		Jar:       service.Jar,
		Transport: jbbsRewriteTransport{target: target, base: http.DefaultTransport},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return service
}

func TestPostJBBSImmediateSuccess(t *testing.T) {
	service, mock := newMockJBBSService(t)

	result, err := service.Post(context.Background(), jbbsThreadURL, "名無しさん", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (message %q detail %q)", result.Kind, result.Message, result.Detail)
	}
	if result.ThreadURL != jbbsThreadURL {
		t.Errorf("thread URL = %q, want %q", result.ThreadURL, jbbsThreadURL)
	}

	requests := mock.captured()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	got := requests[0]
	if got.path != jbbsWritePath {
		t.Errorf("path = %q, want the write.cgi path %q", got.path, jbbsWritePath)
	}
	wantOrder := []string{"BBS", "KEY", "DIR", "TIME", "submit", "NAME", "MAIL", "MESSAGE"}
	if len(got.fields) != len(wantOrder) {
		t.Fatalf("fields = %v, want order %v", got.fields, wantOrder)
	}
	for i, name := range wantOrder {
		if got.fields[i].Name != name {
			t.Fatalf("field %d = %q, want %q (order matters)", i, got.fields[i].Name, name)
		}
	}
	checks := map[string]string{
		"BBS":     "44649",
		"KEY":     "1504256668",
		"DIR":     "computer",
		"submit":  "書き込む",
		"NAME":    "名無しさん",
		"MAIL":    "sage",
		"MESSAGE": "テスト書き込みです",
	}
	for name, want := range checks {
		if value, _ := got.field(name); value != want {
			t.Errorf("field %s = %q, want %q", name, value, want)
		}
	}
	if stamp, _ := got.field("TIME"); stamp == "" {
		t.Error("TIME field is empty, want a unix timestamp")
	} else if _, err := strconv.ParseInt(stamp, 10, 64); err != nil {
		t.Errorf("TIME field = %q, want a unix timestamp", stamp)
	}
	if got.referer != jbbsThreadURL {
		t.Errorf("referer = %q, want the thread URL %q", got.referer, jbbsThreadURL)
	}
	if !strings.Contains(got.ua, "Monazilla/1.00") {
		t.Errorf("user agent = %q, want the Monazilla convention", got.ua)
	}
}

func TestPostJBBSConfirmationFlow(t *testing.T) {
	service, mock := newMockJBBSService(t)

	result, err := service.Post(context.Background(), jbbsThreadURL, "", "", "confirm-me")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindConfirmation || result.Confirmation == nil {
		t.Fatalf("kind = %v, want confirmation (message %q)", result.Kind, result.Message)
	}
	confirmation := result.Confirmation
	if confirmation.Token == "" {
		t.Fatal("confirmation token is empty")
	}
	if confirmation.SubmitLabel != "書き込む" {
		t.Errorf("submit label = %q, want 書き込む", confirmation.SubmitLabel)
	}
	for _, want := range []string{"書き込み確認", "confirm-me", "クッキーを設定していないと"} {
		if !strings.Contains(confirmation.BodyHTML, want) {
			t.Errorf("confirmation body missing %q: %q", want, confirmation.BodyHTML)
		}
	}
	for _, banned := range []string{"<form", "<input", "<button"} {
		if strings.Contains(confirmation.BodyHTML, banned) {
			t.Errorf("confirmation body still contains %q: %q", banned, confirmation.BodyHTML)
		}
	}
	if got := len(mock.captured()); got != 1 {
		t.Fatalf("requests before confirm = %d, want 1", got)
	}

	confirmed, err := service.Confirm(context.Background(), confirmation.Token)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if confirmed.Kind != KindSuccess {
		t.Fatalf("confirm kind = %v, want success (message %q detail %q)", confirmed.Kind, confirmed.Message, confirmed.Detail)
	}
	if confirmed.ThreadURL != jbbsThreadURL {
		t.Errorf("confirm thread URL = %q, want %q", confirmed.ThreadURL, jbbsThreadURL)
	}

	requests := mock.captured()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	second := requests[1]
	if second.path != jbbsWritePath {
		t.Errorf("confirm path = %q, want %q", second.path, jbbsWritePath)
	}
	if !strings.Contains(second.cookie, jbbsSession) {
		t.Errorf("confirm request cookie = %q, want it to carry %q", second.cookie, jbbsSession)
	}
	if value, _ := second.field("ticket"); value != "j-6789" {
		t.Errorf("confirm ticket field = %q, want j-6789 (fields replayed as served)", value)
	}
	if value, _ := second.field("TIME"); value != jbbsServedTime {
		t.Errorf("confirm TIME = %q, want the served %q, not a fresh timestamp", value, jbbsServedTime)
	}
	if value, _ := second.field("MESSAGE"); value != "confirm-me" {
		t.Errorf("confirm MESSAGE = %q, want confirm-me", value)
	}
	if value, _ := second.field("submit"); value != "書き込む" {
		t.Errorf("confirm submit = %q, want 書き込む (the pressed button's own field)", value)
	}

	// トークンは単回使用やで。
	again, err := service.Confirm(context.Background(), confirmation.Token)
	if err != nil {
		t.Fatalf("Confirm reuse: %v", err)
	}
	if again.Kind != KindError {
		t.Fatalf("reused token kind = %v, want error", again.Kind)
	}
	if got := len(mock.captured()); got != 2 {
		t.Fatalf("requests after token reuse = %d, want 2 (nothing resent)", got)
	}
}

// セッション cookie が存在するようになったら ― ここでは確認の往復を1回全部終えた後や ― 同じ投稿はまっすぐ通るんやで。ブラウザとまさに一緒や。
func TestPostJBBSWithSessionSkipsConfirmation(t *testing.T) {
	service, mock := newMockJBBSService(t)

	result, err := service.Post(context.Background(), jbbsThreadURL, "", "", "confirm-me")
	if err != nil || result.Kind != KindConfirmation {
		t.Fatalf("first post: kind=%v err=%v", result.Kind, err)
	}
	if _, err := service.Confirm(context.Background(), result.Confirmation.Token); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	result, err = service.Post(context.Background(), jbbsThreadURL, "", "", "confirm-me again")
	if err != nil {
		t.Fatalf("second post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("second post kind = %v, want success without confirmation (message %q)", result.Kind, result.Message)
	}
	requests := mock.captured()
	last := requests[len(requests)-1]
	if !strings.Contains(last.cookie, jbbsSession) {
		t.Errorf("second post cookie = %q, want it to carry %q", last.cookie, jbbsSession)
	}
}

// 成功フレーズ自体を含むメッセージが、自身の確認ページを偽の成功に化けさせたらあかんのやで（5ch 回帰テストの JBBS 版の双子や）。
func TestPostJBBSConfirmationWithSuccessPhraseInMessage(t *testing.T) {
	service, mock := newMockJBBSService(t)

	result, err := service.Post(context.Background(), jbbsThreadURL, "", "", "confirm 書きこみました！")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindConfirmation || result.Confirmation == nil {
		t.Fatalf("kind = %v, want confirmation (the post is not through yet)", result.Kind)
	}
	confirmed, err := service.Confirm(context.Background(), result.Confirmation.Token)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if confirmed.Kind != KindSuccess {
		t.Fatalf("confirm kind = %v, want success", confirmed.Kind)
	}
	if got := len(mock.captured()); got != 2 {
		t.Fatalf("requests = %d, want 2", got)
	}
}

// メッセージ内のアンカーは、hidden フィールド内側のエスケープされたテキストとして確認ページを通って旅して、バイト単位で正確に戻ってこなあかんのやで（EUC-JP とエンティティの往復が一緒や）。
func TestPostJBBSConfirmationFlowWithAnchorText(t *testing.T) {
	service, mock := newMockJBBSService(t)

	const message = "confirm:>>1 それな"
	result, err := service.Post(context.Background(), jbbsThreadURL, "", "", message)
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindConfirmation || result.Confirmation == nil {
		t.Fatalf("kind = %v, want confirmation", result.Kind)
	}
	if !strings.Contains(result.Confirmation.BodyHTML, "&gt;&gt;1") {
		t.Errorf("confirmation body should carry the preview as served (escaped): %q", result.Confirmation.BodyHTML)
	}
	confirmed, err := service.Confirm(context.Background(), result.Confirmation.Token)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if confirmed.Kind != KindSuccess {
		t.Fatalf("confirm kind = %v, want success (detail %q)", confirmed.Kind, confirmed.Detail)
	}
	requests := mock.captured()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	if value, _ := requests[1].field("MESSAGE"); value != message {
		t.Errorf("relayed MESSAGE = %q, want %q (escape/unescape round trip)", value, message)
	}
}

// エラーページは write.cgi フォームを載せとってもエラーのままやで。
func TestPostJBBSErrorPageWithFormStaysError(t *testing.T) {
	service := newJBBSServiceWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		page := `<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - このホストは規制中です。` +
			`<form method="POST" action="/bbs/write.cgi/computer/44649/1504256668/"><input type="hidden" name="KEY" value="1504256668"><input type="submit" value="再投稿"></form></body></html>`
		encoded, _ := EncodeEUCJP(page)
		_, _ = w.Write(encoded)
	})
	result, err := service.Post(context.Background(), jbbsThreadURL, "", "", "hello")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for an ＥＲＲＯＲ page carrying a form", result.Kind)
	}
	if !strings.Contains(result.Message, "規制") {
		t.Errorf("message = %q, want the 規制 reason", result.Message)
	}
}

func TestPostJBBSErrorClassification(t *testing.T) {
	service, _ := newMockJBBSService(t)

	cases := []struct {
		message string
		want    string
	}{
		{"kisei", "規制"},
		{"rentou", "投稿間隔"},
	}
	for _, tc := range cases {
		result, err := service.Post(context.Background(), jbbsThreadURL, "", "", tc.message)
		if err != nil {
			t.Fatalf("Post(%q): %v", tc.message, err)
		}
		if result.Kind != KindError {
			t.Fatalf("Post(%q) kind = %v, want error", tc.message, result.Kind)
		}
		if !strings.Contains(result.Message, tc.want) {
			t.Errorf("Post(%q) message = %q, want it to name %q", tc.message, result.Message, tc.want)
		}
		if result.Detail == "" {
			t.Errorf("Post(%q) detail is empty, want write.cgi's own error text kept", tc.message)
		}
	}
}

func TestEncodeEUCJP(t *testing.T) {
	encoded, err := EncodeEUCJP("あ")
	if err != nil {
		t.Fatalf("EncodeEUCJP: %v", err)
	}
	if got := fmt.Sprintf("% x", encoded); got != "a4 a2" {
		t.Fatalf("EncodeEUCJP(あ) = %s, want the EUC-JP bytes a4 a2", got)
	}
	roundTrip, err := EncodeEUCJP("テスト書き込みです。")
	if err != nil {
		t.Fatalf("EncodeEUCJP round trip: %v", err)
	}
	if got := dat.DecodeEUCJP(roundTrip); got != "テスト書き込みです。" {
		t.Fatalf("EUC-JP round trip = %q", got)
	}
	// EUC-JP バイト列は Shift_JIS バイト列やあらへんのやで。2つのネットワークのエンコーディングを混同したらあかんのや。
	sjis, err := EncodeSJIS("あ")
	if err != nil {
		t.Fatalf("EncodeSJIS: %v", err)
	}
	if string(sjis) == string(encoded) {
		t.Fatal("EUC-JP and Shift_JIS encodings of あ must differ")
	}
	// 表現できん文字は、投稿全体を失敗させるんやなく '?' へ劣化するんやで。
	encoded, err = EncodeEUCJP("a😀b")
	if err != nil {
		t.Fatalf("EncodeEUCJP emoji: %v", err)
	}
	if got := string(encoded); got != "a&#128512;b" {
		t.Fatalf("EncodeEUCJP(a😀b) = %q, want a&#128512;b", got)
	}
}

func TestSupportedShitarabaThreadURL(t *testing.T) {
	cases := []struct {
		url       string
		shitaraba bool
		postable  bool
	}{
		{"https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/", true, true},
		{"https://jbbs.shitaraba.net/bbs/read.cgi/sports/12345/1504256668/", true, true},
		// 5ch 形式は 5ch ゲートを通してだけ投稿可能なままやで。
		{"https://egg.5ch.io/test/read.cgi/software/1740123456/", false, true},
		// ParseShitarabaURL 自身のルールは数字であって、長さやあらへんのやで。短くても数字のキーはまだ JBBS 形式や。
		{"https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/123/", true, true},
		// どこにも投稿できんのやで。間違ったホスト、ずれた非 JBBS の形、短い 5ch キーや。
		{"https://example.com/bbs/read.cgi/computer/44649/1504256668/", false, false},
		{"https://example.com/test/read.cgi/board/100/", false, false},
		{"not a url", false, false},
	}
	for _, tc := range cases {
		if got := SupportedShitarabaThreadURL(tc.url); got != tc.shitaraba {
			t.Errorf("SupportedShitarabaThreadURL(%q) = %v, want %v", tc.url, got, tc.shitaraba)
		}
		if got := PostableThreadURL(tc.url); got != tc.postable {
			t.Errorf("PostableThreadURL(%q) = %v, want %v", tc.url, got, tc.postable)
		}
	}
}

// したらば URL は決して 5ch 経路へ落ちたらあかんのやで。5ch ゲートは、板 ID がタイムスタンプキーに見えるほど長くてもそれを拒否するんや。Post はそれを write.cgi へディスパッチするんやで（上のモックテストでカバーされとるんや）。
func TestShitarabaNeverPasses5chGate(t *testing.T) {
	if SupportedThreadURL(jbbsThreadURL) {
		t.Error("SupportedThreadURL must reject したらば URLs")
	}
	longBoard := "https://jbbs.shitaraba.net/bbs/read.cgi/computer/123456789/1504256668/"
	if SupportedThreadURL(longBoard) {
		t.Error("SupportedThreadURL must reject したらば URLs even with a long board id")
	}
	if !SupportedShitarabaThreadURL(longBoard) {
		t.Error("SupportedShitarabaThreadURL must accept a long numeric board id")
	}
}

// このセクションのテスト（TestPostJBBSRealSuccessPage 以降や）は JBBS 経路の2回目レビューから来たんやで。各々が、専用クライアントか実際のキャプチャで証明されたレスポンスの形をエンコードして、その形が得なあかん分類を述べとるんや。

// 実際の write.cgi 成功ページやで。キャプチャしたレスポンスから verbatim や（onihusube/2chAPIProxy doc/したらば.txt や）。タイトルは書きこみました。、ボディテキストは 書きこみが終りました や。成功フレーズはタイトルにだけ出てくるんやで。script ブロックと meta Refresh もあって、フォームはどこにもあらへんのや。
const jbbsRealSuccessPage = `<!DOCTYPE html>
<html lang="ja">
  <head>
    <meta name="robots" content="noarchive,noindex">
    <meta charset="EUC-JP">
    <meta http-equiv="Cache-Control" content="no-cache">
    <meta http-equiv="Pragma" content="no-cache">
    <meta http-equiv="Refresh" content="10;url=http://jbbs.shitaraba.net/computer/44649/">
    <script>
      (function(name, mail) {
          var date = new Date();
          date.setMonth(date.getMonth() + 1);
          var cf = ';expires=' + date.toGMTString() + '; path=/';
          if ("checked" == "checked"){
              document.cookie = 'NAME=' + escape(name) + cf;
          }
          if ("checked" == "checked"){
              document.cookie = 'MAIL=' + escape(mail) + cf;
          }
      })("", "sage");
    </script>
    <title>書きこみました。</title>
  </head>
  <body>
    書きこみが終りました。<br><br>
    画面を切り替えるまでしばらくお待ち下さい。<br><br>
    <br>
    <a href="http://jbbs.shitaraba.net/computer/44649/">掲示板に戻る</a>
    <br>
  </body>
</html>`

func TestPostJBBSRealSuccessPage(t *testing.T) {
	service := newJBBSServiceWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		encoded, _ := EncodeEUCJP(jbbsRealSuccessPage)
		w.Header().Set("Content-Type", "text/html; charset=EUC-JP")
		_, _ = w.Write(encoded)
	})
	result, err := service.Post(context.Background(), jbbsThreadURL, "", "sage", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success for the real captured success page (message %q detail %q)", result.Kind, result.Message, result.Detail)
	}
}

func TestPostJBBSRedirects(t *testing.T) {
	cases := []struct {
		name     string
		location string
		want     Kind
	}{
		{"to thread", "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/", KindSuccess},
		{"to board top", "https://jbbs.shitaraba.net/computer/44649/", KindError},
	}
	for _, tc := range cases {
		service := newJBBSServiceWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", tc.location)
			w.WriteHeader(http.StatusFound)
		})
		result, err := service.Post(context.Background(), jbbsThreadURL, "", "", "テスト")
		if err != nil {
			t.Fatalf("%s: Post: %v", tc.name, err)
		}
		if result.Kind != tc.want {
			t.Errorf("%s: kind = %v, want %v (message %q)", tc.name, result.Kind, tc.want, result.Message)
		}
	}
}

// 確認シグナルを運ぶ確認ページやで（タイトル 書き込み確認 と 2ch_X:cookie マーカーや。専用クライアントがキーにする2つのシグナルや）。セッション cookie をセットするけど、送信可能なフォームはあらへんのや。JDim の JBBS 経路は、cookie が存在するようになったら元のフィールドを再送信してそういう投稿を完了させるんや。中継は、不透明なエラーを報告するんやなく、同じ完了を提供せなあかんのやで。
func TestPostJBBSFormlessConfirmation(t *testing.T) {
	var sawCookieOnSecond bool
	var secondFields []formField
	count := 0
	service := newJBBSServiceWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		count++
		raw := make([]byte, 0)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			raw = append(raw, buf[:n]...)
			if err != nil {
				break
			}
		}
		if count == 2 {
			sawCookieOnSecond = strings.Contains(r.Header.Get("Cookie"), jbbsSession)
			secondFields = decodePostedFormEUC(raw)
		}
		if strings.Contains(r.Header.Get("Cookie"), jbbsSession) {
			encoded, _ := EncodeEUCJP(jbbsSuccessPage())
			_, _ = w.Write(encoded)
			return
		}
		w.Header().Set("Set-Cookie", jbbsSession+"; Path=/")
		page := `<html><head><title>書き込み確認</title></head><body><!-- 2ch_X:cookie -->` +
			`■ 書き込み確認 ■<br>書きこみ＆クッキー確認<br>` +
			`現在、荒らし対策でクッキーを設定していないと書きこみできないようにしています。<br>` +
			`クッキーを有効にして、もう一度書き込んでください。</body></html>`
		encoded, _ := EncodeEUCJP(page)
		_, _ = w.Write(encoded)
	})

	result, err := service.Post(context.Background(), jbbsThreadURL, "", "", "本文です")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindConfirmation || result.Confirmation == nil {
		t.Fatalf("kind = %v, want confirmation for a formless confirmation page (message %q detail %q)", result.Kind, result.Message, result.Detail)
	}
	confirmed, err := service.Confirm(context.Background(), result.Confirmation.Token)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if confirmed.Kind != KindSuccess {
		t.Fatalf("confirm kind = %v, want success (message %q detail %q)", confirmed.Kind, confirmed.Message, confirmed.Detail)
	}
	if !sawCookieOnSecond {
		t.Error("confirmation resubmission did not carry the session cookie")
	}
	if value, _ := fieldValue(secondFields, "MESSAGE"); value != "本文です" {
		t.Errorf("resubmitted MESSAGE = %q, want the original post 本文です", value)
	}
	if value, _ := fieldValue(secondFields, "KEY"); value != "1504256668" {
		t.Errorf("resubmitted KEY = %q, want 1504256668", value)
	}
}

// ＥＲＲＯＲ タイトルの代わりに機械可読な <!-- 2ch_X:error --> コメントでマークされたエラーページやで（JBBS が 2ch 式の板と共有するマーカープロトコルや）。再投稿フォームを運んどるけど、エラーのままでなあかんのやで。中継された確認になったら決してあかんのや。
func TestPostJBBSErrorMarkerPageWithForm(t *testing.T) {
	service := newJBBSServiceWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		page := `<html><head><title>したらば</title></head><body><!-- 2ch_X:error -->ＥＲＲＯＲ - このホストは規制中です。` +
			`<form method="POST" action="/bbs/write.cgi/computer/44649/1504256668/"><input type="hidden" name="KEY" value="1504256668"><input type="submit" value="再投稿"></form></body></html>`
		encoded, _ := EncodeEUCJP(page)
		_, _ = w.Write(encoded)
	})
	result, err := service.Post(context.Background(), jbbsThreadURL, "", "", "hello")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for a 2ch_X:error page carrying a form", result.Kind)
	}
}

// 機械可読な <!-- 2ch_X:true --> マーカーだけで与えられた成功の答え（日本語の成功フレーズはどこにもあらへんのや）は、成功として分類せなあかんのやで。
func TestPostJBBSMarkerOnlySuccess(t *testing.T) {
	service := newJBBSServiceWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		page := `<html><head><title>したらば</title></head><body><!-- 2ch_X:true -->投稿を受け付けました。</body></html>`
		encoded, _ := EncodeEUCJP(page)
		_, _ = w.Write(encoded)
	})
	result, err := service.Post(context.Background(), jbbsThreadURL, "", "", "hello")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success for a 2ch_X:true page (message %q)", result.Kind, result.Message)
	}
}
