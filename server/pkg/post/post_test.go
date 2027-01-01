package post

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
)

// capturedRequest はモックが受け取った bbs.cgi POST 1 つである。フォームは Shift_JIS からテキストへデコード済み。
type capturedRequest struct {
	fields  []formField
	referer string
	ua      string
	cookie  string
}

func (c *capturedRequest) field(name string) (string, bool) {
	for _, field := range c.fields {
		if field.Name == name {
			return field.Value, true
		}
	}
	return "", false
}

// mockBBS は 5ch 板ホストの代わりを務める。挙動は次のとおりである。
//
//   - hidden な "ticket" フィールドを運ぶフォームは確認の送信である。セッション cookie があれば成功し、なければエラーになる（確認はセッション内側でのみ動作する）。
//   - セッション cookie なしの MESSAGE "confirm-me" は確認ページを返して cookie をセットする。
//   - MESSAGE "rentou" / "donguri" は一致するエラーページを返す。
//   - それ以外はすべて一発で成功する。
type mockBBS struct {
	mu       sync.Mutex
	requests []capturedRequest
}

const mockTicketCookie = "MonaTicket=mock-ticket-1"
const mockThreadKey = "1234567890"

func (m *mockBBS) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	fields := decodePostedForm(raw)
	m.mu.Lock()
	m.requests = append(m.requests, capturedRequest{
		fields:  fields,
		referer: r.Header.Get("Referer"),
		ua:      r.Header.Get("User-Agent"),
		cookie:  r.Header.Get("Cookie"),
	})
	m.mu.Unlock()

	message, _ := fieldValue(fields, "MESSAGE")
	_, isConfirm := fieldValue(fields, "ticket")
	hasCookie := strings.Contains(r.Header.Get("Cookie"), mockTicketCookie)

	writeSJIS := func(page string) {
		encoded, err := EncodeSJIS(page)
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
		_, _ = w.Write(encoded)
	}

	switch {
	case isConfirm:
		if !hasCookie {
			writeSJIS(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - Cookie が確認できません。</body></html>`)
			return
		}
		writeSJIS(successPage())
	case strings.HasPrefix(message, "confirm") && !hasCookie:
		w.Header().Set("Set-Cookie", mockTicketCookie+"; Path=/; Expires=Wed, 01 Jan 2031 00:00:00 GMT")
		writeSJIS(confirmationPage(fields))
	case message == "rentou":
		writeSJIS(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - 連続投稿はできません。もう少し時間を空けてから書き込んでください。</body></html>`)
	case message == "donguri":
		writeSJIS(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - どんぐりレベルが不足しています。この板では警備員レベル Lv.3 以上が必要です。</body></html>`)
	default:
		writeSJIS(successPage())
	}
}

func (m *mockBBS) captured() []capturedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedRequest{}, m.requests...)
}

func successPage() string {
	return `<html><head><title>書きこみました。</title></head><body>書きこみました。<br><a href="/test/read.cgi/board/` + mockThreadKey + `/">スレに戻る</a></body></html>`
}

// escapeHTML は bbs.cgi がユーザーテキストをページへ書くやり方を模す。可視テキストでも属性値でも同じエスケープである（">>1" アンカーは両方の場所で "&gt;&gt;1" として届く）。
func escapeHTML(value string) string {
	return strings.NewReplacer(
		"&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;",
	).Replace(value)
}

// confirmationPage は bbs.cgi の確認画面を模す。投稿プレビューと注意事項が可視テキストとしてあり、続けてデータが hidden フィールド（セッションチケット付き）として並んだフォームと submit ボタンがある。action は配信されたとおり相対である。
func confirmationPage(fields []formField) string {
	get := func(name string) string {
		value, _ := fieldValue(fields, name)
		return escapeHTML(value)
	}
	return `<html><head><title>書き込み確認</title></head><body>` +
		`書き込み確認<br>以下の内容で書き込みます。内容を確認してください。<br>` +
		`名前：` + get("FROM") + `<br>メール：` + get("mail") + `<br>本文：` + get("MESSAGE") + `<br>` +
		`注意：Cookie を受け入れる設定にしてください。書き込みには警備員レベルが関係します。<br>` +
		`<form method="POST" action="../test/bbs.cgi">` +
		`<input type="hidden" name="key" value="` + get("key") + `">` +
		`<input type="hidden" name="FROM" value="` + get("FROM") + `">` +
		`<input type="hidden" name="mail" value="` + get("mail") + `">` +
		`<input type="hidden" name="MESSAGE" value="` + get("MESSAGE") + `">` +
		`<input type="hidden" name="bbs" value="` + get("bbs") + `">` +
		`<input type="hidden" name="time" value="` + get("time") + `">` +
		`<input type="hidden" name="ticket" value="t-12345">` +
		`<input type="submit" name="submit" value="書き込む">` +
		`</form></body></html>`
}

func fieldValue(fields []formField, name string) (string, bool) {
	for _, field := range fields {
		if field.Name == name {
			return field.Value, true
		}
	}
	return "", false
}

// decodePostedForm は encodeForm を逆変換する。分割し、生の Shift_JIS バイト列へパーセントデコードしてからテキストへデコードする。フィールド順序は保持される。
func decodePostedForm(raw []byte) []formField {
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
			Name:  dat.DecodeSJIS([]byte(decodedName)),
			Value: dat.DecodeSJIS([]byte(decodedValue)),
		})
	}
	return fields
}

func newMockService(t *testing.T) (*Service, *mockBBS, string) {
	t.Helper()
	mock := &mockBBS{}
	server := httptest.NewServer(http.HandlerFunc(mock.handler))
	t.Cleanup(server.Close)
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	threadURL := server.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	return service, mock, threadURL
}

func TestPostImmediateSuccess(t *testing.T) {
	service, mock, threadURL := newMockService(t)

	result, err := service.Post(context.Background(), threadURL, "名無し", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (message %q detail %q)", result.Kind, result.Message, result.Detail)
	}

	requests := mock.captured()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	got := requests[0]
	wantOrder := []string{"submit", "key", "FROM", "mail", "MESSAGE", "bbs", "time"}
	if len(got.fields) != len(wantOrder) {
		t.Fatalf("fields = %v, want order %v", got.fields, wantOrder)
	}
	for i, name := range wantOrder {
		if got.fields[i].Name != name {
			t.Fatalf("field %d = %q, want %q (order matters)", i, got.fields[i].Name, name)
		}
	}
	checks := map[string]string{
		"submit":  "書き込む",
		"key":     mockThreadKey,
		"FROM":    "名無し",
		"mail":    "sage",
		"MESSAGE": "テスト書き込みです",
		"bbs":     "board",
	}
	for name, want := range checks {
		if value, _ := got.field(name); value != want {
			t.Errorf("field %s = %q, want %q", name, value, want)
		}
	}
	if stamp, _ := got.field("time"); stamp == "" || stamp == "0" {
		t.Errorf("time field = %q, want a unix timestamp", stamp)
	}
	if got.referer != threadURL {
		t.Errorf("referer = %q, want the thread URL %q", got.referer, threadURL)
	}
	if !strings.Contains(got.ua, "Monazilla/1.00") {
		t.Errorf("user agent = %q, want the Monazilla convention", got.ua)
	}
}

func TestPostConfirmationFlow(t *testing.T) {
	service, mock, threadURL := newMockService(t)

	result, err := service.Post(context.Background(), threadURL, "", "", "confirm-me")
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
	// 表示内容は 5ch のプレビューと注意事項を保持する。フォームコントロールは除去される（WebUI が自前のフォームを提供する）。
	for _, want := range []string{"書き込み確認", "本文：", "confirm-me", "Cookie を受け入れる設定にしてください"} {
		if !strings.Contains(confirmation.BodyHTML, want) {
			t.Errorf("confirmation body missing %q: %q", want, confirmation.BodyHTML)
		}
	}
	for _, banned := range []string{"<form", "<input", "<button"} {
		if strings.Contains(confirmation.BodyHTML, banned) {
			t.Errorf("confirmation body still contains %q: %q", banned, confirmation.BodyHTML)
		}
	}
	// 何も自動送信されない。モックが見たのは最初の POST だけである。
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
	if confirmed.ThreadURL != threadURL {
		t.Errorf("confirm thread URL = %q, want %q", confirmed.ThreadURL, threadURL)
	}

	requests := mock.captured()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	second := requests[1]
	if !strings.Contains(second.cookie, mockTicketCookie) {
		t.Errorf("confirm request cookie = %q, want it to carry %q", second.cookie, mockTicketCookie)
	}
	if value, _ := second.field("ticket"); value != "t-12345" {
		t.Errorf("confirm ticket field = %q, want t-12345 (fields replayed as served)", value)
	}
	if value, _ := second.field("MESSAGE"); value != "confirm-me" {
		t.Errorf("confirm MESSAGE = %q, want confirm-me", value)
	}
	if value, _ := second.field("submit"); value != "書き込む" {
		t.Errorf("confirm submit = %q, want 書き込む (the pressed button's own field)", value)
	}

	// トークンは単回使用である。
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

func TestPostConfirmationFlowWithAnchorText(t *testing.T) {
	service, mock, threadURL := newMockService(t)

	// ">>1" アンカーは実際の 5ch 投稿で最もよくある形である。確認ページでは hidden フィールド値の内側で "&gt;&gt;1" として運ばれ、バイト単位で正確に戻る必要がある。
	const message = "confirm:>>1 それな"
	result, err := service.Post(context.Background(), threadURL, "", "", message)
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

func TestPostCookiePersistsAcrossServices(t *testing.T) {
	mock := &mockBBS{}
	server := httptest.NewServer(http.HandlerFunc(mock.handler))
	t.Cleanup(server.Close)
	threadURL := server.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	cookiePath := filepath.Join(t.TempDir(), "cookies.json")

	first, err := NewService(cookiePath)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	result, err := first.Post(context.Background(), threadURL, "", "", "confirm-me")
	if err != nil || result.Kind != KindConfirmation {
		t.Fatalf("first post: kind=%v err=%v", result.Kind, err)
	}
	if _, err := first.Confirm(context.Background(), result.Confirmation.Token); err != nil {
		t.Fatalf("first confirm: %v", err)
	}

	// 同じ cookie ファイル上の新しいサービス（コンテナ再構築など）はセッションを引き継ぐ。同じ投稿は直接通り、確認の往復は発生しない。
	second, err := NewService(cookiePath)
	if err != nil {
		t.Fatalf("NewService (second): %v", err)
	}
	result, err = second.Post(context.Background(), threadURL, "", "", "confirm-me")
	if err != nil {
		t.Fatalf("second post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("second post kind = %v, want success without confirmation (message %q)", result.Kind, result.Message)
	}
	requests := mock.captured()
	last := requests[len(requests)-1]
	if !strings.Contains(last.cookie, mockTicketCookie) {
		t.Errorf("second service's cookie = %q, want it to carry the persisted %q", last.cookie, mockTicketCookie)
	}
}

func TestPostErrorClassification(t *testing.T) {
	service, _, threadURL := newMockService(t)

	cases := []struct {
		message string
		want    string
	}{
		{"rentou", "連投規制"},
		{"donguri", "どんぐりレベルが足らん"},
	}
	for _, tc := range cases {
		result, err := service.Post(context.Background(), threadURL, "", "", tc.message)
		if err != nil {
			t.Fatalf("Post(%q): %v", tc.message, err)
		}
		if result.Kind != KindError {
			t.Fatalf("Post(%q) kind = %v, want error", tc.message, result.Kind)
		}
		if !strings.Contains(result.Message, tc.want) {
			t.Errorf("Post(%q) message = %q, want it to name %q", tc.message, result.Message, tc.want)
		}
		if result.Detail == "" || !strings.Contains(result.Detail, "ＥＲＲＯＲ") {
			t.Errorf("Post(%q) detail = %q, want 5ch's own error text kept", tc.message, result.Detail)
		}
	}
}

func TestEncodeSJIS(t *testing.T) {
	encoded, err := EncodeSJIS("書き込む")
	if err != nil {
		t.Fatalf("EncodeSJIS: %v", err)
	}
	if got := fmt.Sprintf("% x", encoded); got != "8f 91 82 ab 8d 9e 82 de" {
		t.Fatalf("EncodeSJIS(書き込む) = %s, want the SJIS bytes 8f 91 82 ab 8d 9e 82 de", got)
	}
	roundTrip, err := EncodeSJIS("テスト書き込みです。")
	if err != nil {
		t.Fatalf("EncodeSJIS round trip: %v", err)
	}
	if got := dat.DecodeSJIS(roundTrip); got != "テスト書き込みです。" {
		t.Fatalf("SJIS round trip = %q", got)
	}
	// 表現できない文字は、投稿全体を失敗させるのではなく '?' へ劣化する。
	encoded, err = EncodeSJIS("a😀b")
	if err != nil {
		t.Fatalf("EncodeSJIS emoji: %v", err)
	}
	if got := string(encoded); got != "a&#128512;b" {
		t.Fatalf("EncodeSJIS(a😀b) = %q, want a&#128512;b", got)
	}
}

func TestJarPersistenceAndExpiry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.json")
	jar, err := NewJar(path)
	if err != nil {
		t.Fatalf("NewJar: %v", err)
	}
	boardURL, _ := url.Parse("https://egg.5ch.io/test/bbs.cgi")
	jar.SetCookies(boardURL, []*http.Cookie{
		{Name: "MonaTicket", Value: "ticket-1", Path: "/"},
		{Name: "gone", Value: "x", Path: "/", Expires: time.Now().Add(-time.Hour)},
	})

	reopened, err := NewJar(path)
	if err != nil {
		t.Fatalf("NewJar reopen: %v", err)
	}
	threadURL, _ := url.Parse("https://egg.5ch.io/test/read.cgi/board/1/")
	cookies := reopened.Cookies(threadURL)
	if len(cookies) != 1 || cookies[0].Name != "MonaTicket" || cookies[0].Value != "ticket-1" {
		t.Fatalf("reopened cookies = %v, want only the persisted MonaTicket", cookies)
	}
	otherHost, _ := url.Parse("https://other.5ch.io/test/read.cgi/board/1/")
	if got := reopened.Cookies(otherHost); len(got) != 0 {
		t.Fatalf("host-only cookie leaked to another host: %v", got)
	}
}

// --- 2回目レビューの回帰テスト ---

func TestSupportedThreadURL(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://egg.5ch.io/test/read.cgi/software/1740123456/", true},
		{"https://greta.5ch.net/test/read.cgi/poverty/1740123456/l50", true},
		{"https://hayabusa.open2ch.net/test/read.cgi/livejupiter/1740123456/", true},
		// したらばのずれた形。キースロットは短い板 ID を保持し、実際のキーは 1 セグメント深い位置にある。
		{"https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/", false},
		{"https://example.com/test/read.cgi/board/100/", false},
		{"https://example.com/board/1740123456/", false},
		{"not a url", false},
	}
	for _, tc := range cases {
		if got := SupportedThreadURL(tc.url); got != tc.want {
			t.Errorf("SupportedThreadURL(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestConfirmationBodyStripsActiveContent(t *testing.T) {
	page := `<html><head><title>書き込み確認</title></head><body>` +
		`書き込み確認<br>本文：テスト<br>` +
		`<img src="x" onerror="alert(1)">` +
		`<div onclick="alert(2)">注意文</div>` +
		`<a href="javascript:alert(3)">リンク</a>` +
		`<a href="https://example.com/rules">ルール</a>` +
		`<font color="red">警告</font>` +
		`<style>body{display:none}</style>` +
		`<svg onload="alert(4)"></svg>` +
		`<details open ontoggle="alert(5)"><summary>x</summary></details>` +
		`<script src="https://evil.example/x.js">` +
		`<form method="POST" action="/test/bbs.cgi"><input type="hidden" name="key" value="1"><input type="submit" value="書き込む"></form>` +
		`</body></html>`
	extracted, ok := extractConfirmation(page, "https://egg.5ch.io/test/bbs.cgi")
	if !ok {
		t.Fatal("no confirmation extracted")
	}
	body := extracted.bodyHTML
	for _, banned := range []string{"onerror", "onclick", "ontoggle", "onload", "javascript:", "<style", "<svg", "<script", "alert(", "evil.example"} {
		if strings.Contains(body, banned) {
			t.Errorf("active content %q survived sanitization: %q", banned, body)
		}
	}
	for _, want := range []string{"書き込み確認", "本文：テスト", "注意文", "警告", `href="https://example.com/rules"`, `color="red"`} {
		if !strings.Contains(body, want) {
			t.Errorf("display content %q lost in sanitization: %q", want, body)
		}
	}
}

// 成功フレーズ自体を含むメッセージが、自身の確認ページを偽の成功に化けさせてはいけない。
func TestPostConfirmationWithSuccessPhraseInMessage(t *testing.T) {
	service, mock, threadURL := newMockService(t)

	result, err := service.Post(context.Background(), threadURL, "", "", "confirm 書きこみました！")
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

// エラーページは bbs.cgi フォームを載せていてもエラーのままである（一部のエラーページは再投稿用にフォームを出す）。
func TestPostErrorPageWithFormStaysError(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := `<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - 連続投稿はできません。` +
			`<form method="POST" action="/test/bbs.cgi"><input type="hidden" name="key" value="1"><input type="submit" value="再投稿"></form></body></html>`
		encoded, _ := EncodeSJIS(page)
		_, _ = w.Write(encoded)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	service, err := NewService("")
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	threadURL := server.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	result, err := service.Post(context.Background(), threadURL, "", "", "hello")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for an ＥＲＲＯＲ page carrying a form", result.Kind)
	}
	if !strings.Contains(result.Message, "連投") {
		t.Errorf("message = %q, want the 連投 reason", result.Message)
	}
}

// エラーページ上の警備員レベルの定型文（投稿者の名前が 警備員[Lv.x] として表示されたもの）が、実際の理由より優先してはいけない。
func TestClassifyErrorGuardBoilerplate(t *testing.T) {
	page := `<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - 連続投稿はできません。もう少し時間を空けてください。<br>名前：警備員[Lv.5]</body></html>`
	message, _ := classifyError(page)
	if !strings.Contains(message, "連投") {
		t.Errorf("classified as %q, want the 連投 reason to win over boilerplate", message)
	}
	// 本物のレベルエラーは引き続きレベルエラーとして分類される。
	page = `<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - どんぐりレベルが不足しています。警備員レベル Lv.3 以上が必要です。</body></html>`
	message, _ = classifyError(page)
	if !strings.Contains(message, "どんぐりレベルが足らん") {
		t.Errorf("classified as %q, want どんぐりレベルが足らん", message)
	}
}

func TestVisibleTextStripsScriptAndStyle(t *testing.T) {
	page := `<html><head>
<title>ＥＲＲＯＲ</title>
<style>body { color: red; } div > p { font-size: 12px; }</style>
<script>var secret = "a < b && c > d";</script>
</head><body>
<!-- hidden comment -->
<script type="text/javascript" data-expr="a>b">function copyId(){navigator.clipboard.writeText("ID");}</script>
<p>表示される本文&amp;記号&amp;lt;tag&amp;gt;</p>
<p>foo<br>bar</p>
<style>.hidden { display: none; }</style>
<noscript><p>JavaScriptを有効にしてください</p></noscript>
<SCRIPT>upperCaseScript();</SCRIPT >
<STYLE>.upper { color: blue; }</STYLE>
<script>unclosedScriptLeak();</body></html>`

	got := visibleText(page)
	for _, want := range []string{"ＥＲＲＯＲ", "表示される本文&記号&lt;tag&gt;", "foo bar"} {
		if !strings.Contains(got, want) {
			t.Errorf("visibleText missing %q; got=%q", want, got)
		}
	}
	for _, banned := range []string{
		"color: red",
		"font-size",
		"secret",
		"hidden comment",
		"copyId",
		"navigator.clipboard",
		"display: none",
		"JavaScriptを有効にしてください",
		"upperCaseScript",
		"color: blue",
		"unclosedScriptLeak",
		"<p>",
		"<script",
		"<style",
		"<noscript",
	} {
		if strings.Contains(got, banned) {
			t.Errorf("visibleText leaked %q; got=%q", banned, got)
		}
	}
	if strings.Contains(got, "<tag>") {
		t.Errorf("visibleText double-unescaped entity; got=%q", got)
	}
}

func TestClassifyErrorDetailSkipsScriptAndBoilerplate(t *testing.T) {
	boilerplate := strings.Repeat("定型の案内文です。", 45)
	page := `<html><head>
<title>ＥＲＲＯＲ</title>
<style>.wrap { padding: 16px; color: #333; }</style>
<script>
function copyInquiryId() {
  var el = document.getElementById("inquiry-id");
  if (!el) { return; }
  navigator.clipboard.writeText(el.textContent).then(function() {
    el.setAttribute("data-copied", "1");
  });
}
` + strings.Repeat("var pad = 'script-padding-line';\n", 15) + `
</script>
</head><body>
<div class="header">` + boilerplate + `</div>
<script>
(function() {
  var id = "INQ-987654";
  document.addEventListener("DOMContentLoaded", function() {
    navigator.clipboard.writeText(id);
  });
})();
</script>
<div class="reason">ERROR: 連続投稿はできません。もう少し時間を空けてください。</div>
</body></html>`

	message, detail := classifyError(page)
	if !strings.Contains(message, "連投") {
		t.Errorf("message = %q, want 連投 reason", message)
	}
	if !strings.HasPrefix(detail, "ERROR:") {
		t.Errorf("detail should start at ERROR marker; got=%q", detail)
	}
	if !strings.Contains(detail, "連続投稿はできません。もう少し時間を空けてください。") {
		t.Errorf("detail missing error reason; got=%q", detail)
	}
	for _, banned := range []string{
		"copyInquiryId",
		"navigator.clipboard",
		"script-padding-line",
		"INQ-987654",
		"DOMContentLoaded",
		"定型の案内文です。",
		"padding: 16px",
		"<script",
		"<style",
	} {
		if strings.Contains(detail, banned) {
			t.Errorf("detail leaked %q; got=%q", banned, detail)
		}
	}
}

func TestClassifyErrorDetailFullwidthErrorAndNoBodyMarker(t *testing.T) {
	boilerplate := strings.Repeat("共通ヘッダ領域やで。", 45)
	page := `<html><head><title>ＥＲＲＯＲ</title></head><body>` +
		`<script>function copyRef(){return "REF-123";}</script>` +
		`<p>` + boilerplate + `</p>` +
		`<p>ＥＲＲＯＲ - どんぐりレベルが不足しています。警備員レベル Lv.3 以上が必要です。</p>` +
		`</body></html>`

	message, detail := classifyError(page)
	if !strings.Contains(message, "どんぐりレベルが足らん") {
		t.Errorf("message = %q, want どんぐりレベルが足らん", message)
	}
	if !strings.HasPrefix(detail, "ＥＲＲＯＲ -") {
		t.Errorf("detail should start at fullwidth ＥＲＲＯＲ marker; got=%q", detail)
	}
	if !strings.Contains(detail, "どんぐりレベルが不足しています") {
		t.Errorf("detail missing reason; got=%q", detail)
	}
	if strings.Contains(detail, "copyRef") || strings.Contains(detail, "共通ヘッダ領域やで。") {
		t.Errorf("detail leaked script or boilerplate; got=%q", detail)
	}

	// body 内に ERROR マーカーが無い場合でも、title ではなく body の本文から抜粋する。
	noMarkerBody := `<html><head><title>ＥＲＲＯＲ</title></head><body>` +
		`<script>var x = "ignored";</script>` +
		`<p>ただいま投稿できません。</p></body></html>`
	_, noMarkerDetail := classifyError(noMarkerBody)
	if noMarkerDetail != "ただいま投稿できません。" {
		t.Errorf("noMarkerDetail = %q, want %q", noMarkerDetail, "ただいま投稿できません。")
	}

	// body が空のときは full へフォールバックする。
	if got := errorDetailExcerpt("ＥＲＲＯＲ フォールバック", "", 300); got != "ＥＲＲＯＲ フォールバック" {
		t.Errorf("empty body fallback = %q", got)
	}

	// body 内に複数マーカーがあれば先頭側を選ぶ。
	if got := errorDetailExcerpt("", "前置き ＥＲＲＯＲ - 最初 / ERROR: 二番目", 300); !strings.HasPrefix(got, "ＥＲＲＯＲ - 最初") {
		t.Errorf("multiple markers = %q, want prefix %q", got, "ＥＲＲＯＲ - 最初")
	}

	// プレーンテキストの ERROR 応答（したらば形式）でもそのまま抜粋できる。
	if got := excerptText("ERROR: 投稿間隔をあけてください"); got != "ERROR: 投稿間隔をあけてください" {
		t.Errorf("plain ERROR excerptText = %q", got)
	}
}

func TestEncodeSJISWaveDash(t *testing.T) {
	encoded, err := EncodeSJIS("〜")
	if err != nil {
		t.Fatalf("EncodeSJIS: %v", err)
	}
	if got := fmt.Sprintf("% x", encoded); got != "81 60" {
		t.Fatalf("EncodeSJIS(〜) = %s, want the SJIS bytes 81 60 (not '?')", got)
	}
	if got := dat.DecodeSJIS(encoded); got != "〜" && got != "～" {
		t.Fatalf("wave dash round trip = %q", got)
	}
}

// staleTicketBBS は古い MonaTicket フェイルセーフ向けの bbs.cgi モックである。rejectStale がセットされている間は、bbs.cgi が期限切れチケットに応答するやり方で応答する（X-Chx-Error: E4000 ヘッダ、BAN cookie、拒否ページ）。その後は成功する。
type staleTicketBBS struct {
	mu          sync.Mutex
	requests    []capturedRequest
	rejectStale bool
}

func (m *staleTicketBBS) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	fields := decodePostedForm(raw)
	m.mu.Lock()
	m.requests = append(m.requests, capturedRequest{fields: fields, cookie: r.Header.Get("Cookie")})
	reject := m.rejectStale
	m.mu.Unlock()

	writeSJIS := func(page string) {
		encoded, err := EncodeSJIS(page)
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
		_, _ = w.Write(encoded)
	}
	if reject {
		w.Header().Set("X-Chx-Error", "E4000 Reject your post")
		w.Header().Set("Set-Cookie", "BAN=BOONBOONBOON; Path=/")
		writeSJIS(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - ただ今あなたの投稿を拒否しております。</body></html>`)
		return
	}
	writeSJIS(successPage())
}

func (m *staleTicketBBS) captured() []capturedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedRequest{}, m.requests...)
}

func (m *staleTicketBBS) setReject(v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rejectStale = v
}

// bbs.cgi が保存した MonaTicket を期限切れとして拒否した場合、設定される BAN cookie と古いチケットは両方とも永続 jar から除去する必要がある。そうでなければ、その後の投稿はすべてそれらを提示して [BANBANBAN] として拒否されてしまう。拒否された投稿自体はリトライせず、次の投稿はクリーンなセッションで送信されて成功する。
func TestPostStaleMonaTicketDiscarded(t *testing.T) {
	bbs := &staleTicketBBS{rejectStale: true}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	// 以前の bbs.cgi 応答が仕込んだのと同じ方法で、jar に古いチケットを仕込む。
	bbsURL, _ := url.Parse(bbsServer.URL + "/test/bbs.cgi")
	service.Jar.SetCookies(bbsURL, []*http.Cookie{{Name: "MonaTicket", Value: "stale-ticket", Path: "/"}})
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for the stale-ticket refusal", result.Kind)
	}
	if !strings.Contains(result.Message, "MonaTicket") {
		t.Errorf("message = %q, want the stale-session explanation", result.Message)
	}
	requests := bbs.captured()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want exactly 1 (the refused post is not retried)", len(requests))
	}
	if !strings.Contains(requests[0].cookie, "MonaTicket=stale-ticket") {
		t.Fatalf("first request cookie = %q, want the seeded stale ticket (test setup)", requests[0].cookie)
	}
	for _, cookie := range service.Jar.Cookies(bbsURL) {
		if cookie.Name == "BAN" || cookie.Name == "MonaTicket" {
			t.Errorf("jar still holds %s=%s after the rejection, want both discarded", cookie.Name, cookie.Value)
		}
	}

	bbs.setReject(false)
	result, err = service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post after discard: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success with the clean session", result.Kind)
	}
	requests = bbs.captured()
	if last := requests[len(requests)-1]; strings.Contains(last.cookie, "MonaTicket") || strings.Contains(last.cookie, "BAN") {
		t.Errorf("second request cookie = %q, want neither MonaTicket nor BAN", last.cookie)
	}
}

// ユーザー削除で無効化された jar は、削除前に始まった投稿が
// 参照を持ち続けていても書き戻しで復活しない。
func TestJarInvalidateStopsWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.json")
	jar, err := NewJar(path)
	if err != nil {
		t.Fatalf("NewJar: %v", err)
	}
	boardURL, _ := url.Parse("https://egg.5ch.io/test/bbs.cgi")
	jar.SetCookies(boardURL, []*http.Cookie{{Name: "sid", Value: "secret", Path: "/"}})

	// ユーザー削除相当: ファイルを消してから無効化する。
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove jar file: %v", err)
	}
	jar.Invalidate()

	// 実行中だった投稿の書き込みが来てもファイルは復活しない。
	jar.SetCookies(boardURL, []*http.Cookie{{Name: "MonaTicket", Value: "ticket", Path: "/"}})
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("jar file resurrected after invalidate (err=%v)", err)
	}
	if got := jar.Cookies(boardURL); len(got) != 0 {
		t.Errorf("invalidated jar still serves cookies: %v", got)
	}
	if jar.RemoveCookie(boardURL, "sid") {
		t.Errorf("invalidated jar RemoveCookie = true, want false")
	}
}

// Service.Invalidate は jar を止めて確認待ちも捨てる。
func TestServiceInvalidateClearsPendingAndJar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.json")
	svc, err := NewService(path)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.pending["tok"] = &pendingPost{}
	svc.Invalidate()
	if len(svc.pending) != 0 {
		t.Errorf("pending survived invalidate: %v", svc.pending)
	}
	boardURL, _ := url.Parse("https://egg.5ch.io/test/bbs.cgi")
	svc.Jar.SetCookies(boardURL, []*http.Cookie{{Name: "sid", Value: "secret", Path: "/"}})
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("jar file written after service invalidate (err=%v)", err)
	}
}
