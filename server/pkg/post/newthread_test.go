package post

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// mockNewThreadBoard は新規スレ立て (WishList 16) の板側の代役やで。
// 板ページ (新スレ用フォーム付き)、bbs.cgi、subject.txt を出すんや。
type mockNewThreadBoard struct {
	mu       sync.Mutex
	requests []capturedRequest
	// subjectTitle は subject.txt に載せるスレタイや。"" やと
	// 対象のスレは載せへん (見つからへんパス用) やで。
	subjectTitle string
}

const mockNewThreadKey = "1797517900"
const mockNewThreadBoardName = "pcqa"

func (m *mockNewThreadBoard) boardPage() string {
	return `<html><head><title>PC初心者</title></head><body>` +
		`<form method="POST" accept-charset="Shift_JIS" action="/test/bbs.cgi">` +
		`<input type="submit" name="submit" value="新規スレッド作成">` +
		`<input name="subject"><input name="FROM"><input name="mail">` +
		`<input type="hidden" name="site" value="top_pcqa">` +
		`<input type="hidden" name="bbs" value="pcqa">` +
		`<input type="hidden" name="time" value="1797517757">` +
		`<input type="hidden" name="cert" value="abc123cert">` +
		`<textarea name="MESSAGE" rows="5"></textarea>` +
		`</form></body></html>`
}

func (m *mockNewThreadBoard) successPage() string {
	return `<html><head><title>書きこみました。</title></head><body>書きこみました。<br><a href="/test/read.cgi/pcqa/` + mockNewThreadKey + `/">スレに戻る</a></body></html>`
}

func (m *mockNewThreadBoard) successPageNoLink() string {
	return `<html><head><title>書きこみました。</title></head><body>書きこみました。</body></html>`
}

func (m *mockNewThreadBoard) confirmPage(fields []formField) string {
	get := func(name string) string {
		value, _ := fieldValue(fields, name)
		return escapeHTML(value)
	}
	return `<html><head><title>書き込み確認</title></head><body>` +
		`書き込み確認<br>以下の内容で書き込みます。内容を確認してください。<br>` +
		`タイトル：` + get("subject") + `<br>本文：` + get("MESSAGE") + `<br>` +
		`<form method="POST" action="../test/bbs.cgi">` +
		`<input type="hidden" name="subject" value="` + get("subject") + `">` +
		`<input type="hidden" name="FROM" value="` + get("FROM") + `">` +
		`<input type="hidden" name="mail" value="` + get("mail") + `">` +
		`<input type="hidden" name="MESSAGE" value="` + get("MESSAGE") + `">` +
		`<input type="hidden" name="bbs" value="` + get("bbs") + `">` +
		`<input type="hidden" name="time" value="` + get("time") + `">` +
		`<input type="hidden" name="ticket" value="t-999">` +
		`<input type="submit" name="submit" value="書き込む">` +
		`</form></body></html>`
}

func (m *mockNewThreadBoard) handler(w http.ResponseWriter, r *http.Request) {
	writeSJIS := func(page string) {
		encoded, err := EncodeSJIS(page)
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
		_, _ = w.Write(encoded)
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/pcqa/":
		writeSJIS(m.boardPage())
	case r.Method == http.MethodGet && r.URL.Path == "/pcqa/subject.txt":
		subject := "1784567941.dat<>ワッチョイ・IP入りスレ立てテスト (25)\n"
		if m.subjectTitle != "" {
			subject += mockNewThreadKey + ".dat<>" + m.subjectTitle + " (1)\n"
		}
		writeSJIS(subject)
	case r.Method == http.MethodPost && r.URL.Path == "/test/bbs.cgi":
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
		subject, _ := fieldValue(fields, "subject")
		_, isConfirm := fieldValue(fields, "ticket")
		switch {
		case isConfirm:
			writeSJIS(m.successPage())
		case subject == "confirm-me":
			w.Header().Set("Set-Cookie", mockTicketCookie+"; Path=/; Expires=Wed, 01 Jan 2031 00:00:00 GMT")
			writeSJIS(m.confirmPage(fields))
		case subject == "uplift-shop":
			writeSJIS(`<html><head><title>UPLIFT Shop</title></head><body><h4>UPLIFT Shop</h4><p>まずはUPLIFTのサブスクリプション</p></body></html>`)
		case subject == "redirect-me":
			w.Header().Set("Location", "/test/read.cgi/pcqa/"+mockNewThreadKey+"/")
			w.WriteHeader(http.StatusFound)
		case subject == "no-link":
			writeSJIS(m.successPageNoLink())
		default:
			writeSJIS(m.successPage())
		}
	default:
		http.NotFound(w, r)
	}
}

func (m *mockNewThreadBoard) captured() []capturedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedRequest{}, m.requests...)
}

func newMockNewThreadService(t *testing.T, subjectTitle string) (*Service, *mockNewThreadBoard, string) {
	t.Helper()
	mock := &mockNewThreadBoard{subjectTitle: subjectTitle}
	server := httptest.NewServer(http.HandlerFunc(mock.handler))
	t.Cleanup(server.Close)
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service, mock, server.URL + "/pcqa/"
}

func TestCreateThreadSuccess(t *testing.T) {
	service, mock, boardURL := newMockNewThreadService(t, "テストスレ")

	result, err := service.CreateThread(context.Background(), boardURL, "テストスレ", "名無し", "sage", ">>1 です", PostOptions{})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (message %q detail %q)", result.Kind, result.Message, result.Detail)
	}
	wantURL := strings.TrimSuffix(boardURL, "/pcqa/") + "/test/read.cgi/pcqa/" + mockNewThreadKey + "/"
	if result.ThreadURL != wantURL {
		t.Fatalf("ThreadURL = %q, want %q", result.ThreadURL, wantURL)
	}
	if result.Subject != "テストスレ" {
		t.Fatalf("Subject = %q, want the thread title (for post history)", result.Subject)
	}

	requests := mock.captured()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	got := requests[0]
	// 欄の順序は板が配信したフォーム通りや (submit 先頭、MESSAGE 末尾)。
	wantOrder := []string{"submit", "subject", "FROM", "mail", "site", "bbs", "time", "cert", "MESSAGE"}
	if len(got.fields) != len(wantOrder) {
		t.Fatalf("fields = %v, want order %v", got.fields, wantOrder)
	}
	for i, name := range wantOrder {
		if got.fields[i].Name != name {
			t.Fatalf("field %d = %q, want %q (order matters)", i, got.fields[i].Name, name)
		}
	}
	wantValues := map[string]string{
		"submit":  "新規スレッド作成",
		"subject": "テストスレ",
		"FROM":    "名無し",
		"mail":    "sage",
		"site":    "top_pcqa",
		"bbs":     "pcqa",
		"time":    "1797517757",
		"cert":    "abc123cert",
		"MESSAGE": ">>1 です",
	}
	for _, field := range got.fields {
		if want, ok := wantValues[field.Name]; ok && field.Value != want {
			t.Fatalf("field %q = %q, want %q", field.Name, field.Value, want)
		}
	}
}

func TestCreateThreadRedirectSuccess(t *testing.T) {
	service, _, boardURL := newMockNewThreadService(t, "redirect-me")

	result, err := service.CreateThread(context.Background(), boardURL, "redirect-me", "", "", ">>1 です", PostOptions{})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (message %q detail %q)", result.Kind, result.Message, result.Detail)
	}
	wantURL := strings.TrimSuffix(boardURL, "/pcqa/") + "/test/read.cgi/pcqa/" + mockNewThreadKey + "/"
	if result.ThreadURL != wantURL {
		t.Fatalf("ThreadURL = %q, want %q (redirect Location)", result.ThreadURL, wantURL)
	}
}

func TestCreateThreadConfirmation(t *testing.T) {
	service, _, boardURL := newMockNewThreadService(t, "confirm-me")

	result, err := service.CreateThread(context.Background(), boardURL, "confirm-me", "名無し", "", ">>1 です", PostOptions{})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if result.Kind != KindConfirmation || result.Confirmation == nil {
		t.Fatalf("kind = %v, want confirmation (message %q)", result.Kind, result.Message)
	}
	if result.ThreadURL != boardURL {
		t.Fatalf("ThreadURL = %q, want board URL %q (not a thread yet)", result.ThreadURL, boardURL)
	}

	confirmed, err := service.Confirm(context.Background(), result.Confirmation.Token)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if confirmed.Kind != KindSuccess {
		t.Fatalf("confirm kind = %v, want success (message %q detail %q)", confirmed.Kind, confirmed.Message, confirmed.Detail)
	}
	wantURL := strings.TrimSuffix(boardURL, "/pcqa/") + "/test/read.cgi/pcqa/" + mockNewThreadKey + "/"
	if confirmed.ThreadURL != wantURL {
		t.Fatalf("confirm ThreadURL = %q, want %q", confirmed.ThreadURL, wantURL)
	}
	if confirmed.Subject != "confirm-me" {
		t.Fatalf("confirm Subject = %q, want the thread title (for post history)", confirmed.Subject)
	}
}

func TestCreateThreadUpliftShopIsError(t *testing.T) {
	service, _, boardURL := newMockNewThreadService(t, "uplift-shop")

	// 2026-12-17 のスパイク: 匿名でスレ立てを送ると bbs.cgi は
	// 結果の代わりに UPLIFT ショップのページを返すんや。成功や
	// 確認に化けたらあかん。
	result, err := service.CreateThread(context.Background(), boardURL, "uplift-shop", "", "", ">>1 です", PostOptions{})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error (message %q)", result.Kind, result.Message)
	}
	if !strings.Contains(result.Message, "UPLIFT") {
		t.Fatalf("message = %q, want it to mention UPLIFT", result.Message)
	}
}

func TestCreateThreadSubjectFallback(t *testing.T) {
	service, _, boardURL := newMockNewThreadService(t, "no-link")

	// 成功ページに新しいスレへのリンクが無くても、subject.txt
	// でタイトル一致の最新スレを探して URL を埋めるんや。
	result, err := service.CreateThread(context.Background(), boardURL, "no-link", "", "", ">>1 です", PostOptions{})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (message %q detail %q)", result.Kind, result.Message, result.Detail)
	}
	wantURL := strings.TrimSuffix(boardURL, "/pcqa/") + "/test/read.cgi/pcqa/" + mockNewThreadKey + "/"
	if result.ThreadURL != wantURL {
		t.Fatalf("ThreadURL = %q, want %q (subject.txt fallback)", result.ThreadURL, wantURL)
	}
}

func TestCreateThreadSubjectFallbackMiss(t *testing.T) {
	service, _, boardURL := newMockNewThreadService(t, "")

	// 成功ページにも subject.txt にも新しいスレが無かったら、
	// 黙って重複投稿せんと、板の一覧で確認してもらうエラーにするんや。
	result, err := service.CreateThread(context.Background(), boardURL, "no-link", "", "", ">>1 です", PostOptions{})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error (message %q)", result.Kind, result.Message)
	}
	if !strings.Contains(result.Message, "場所が分からへんかったわ") {
		t.Fatalf("message = %q, want the not-found wording", result.Message)
	}
}

func TestCreateThreadBadBoard(t *testing.T) {
	service, _, _ := newMockNewThreadService(t, "テストスレ")

	if _, err := service.CreateThread(context.Background(), "https://example.com/not-a-board", "テストスレ", "", "", ">>1 です", PostOptions{}); err == nil {
		t.Fatalf("CreateThread with a non-board URL: want error, got nil")
	}
	if _, err := service.CreateThread(context.Background(), "https://jbbs.shitaraba.net/bbs/read.cgi/computer/12345/1234567890/", "テストスレ", "", "", ">>1 です", PostOptions{}); err == nil {
		t.Fatalf("CreateThread with a Shitaraba URL: want error, got nil")
	}
	if _, err := service.CreateThread(context.Background(), "https://example.com/pcqa/", "", "", "", ">>1 です", PostOptions{}); err == nil {
		t.Fatalf("CreateThread with an empty subject: want error, got nil")
	}
	if _, err := service.CreateThread(context.Background(), "https://example.com/pcqa/", "テストスレ", "", "", "", PostOptions{}); err == nil {
		t.Fatalf("CreateThread with an empty message: want error, got nil")
	}
}

func TestExtractNewThreadLink(t *testing.T) {
	page := `<html><body>書きこみました。<br><a href="/test/read.cgi/pcqa/1797517900/">スレに戻る</a></body></html>`
	if got := extractNewThreadLink(page, "https://example.com/test/bbs.cgi", "pcqa"); got != "https://example.com/test/read.cgi/pcqa/1797517900/" {
		t.Fatalf("extractNewThreadLink = %q, want the new thread URL", got)
	}
	// 板が違うリンクは拾わへん。
	other := `<html><body>書きこみました。<br><a href="/test/read.cgi/software/1797517900/">スレに戻る</a></body></html>`
	if got := extractNewThreadLink(other, "https://example.com/test/bbs.cgi", "pcqa"); got != "" {
		t.Fatalf("extractNewThreadLink for another board = %q, want empty", got)
	}
	if got := extractNewThreadLink(`<html><body>書きこみました。</body></html>`, "https://example.com/test/bbs.cgi", "pcqa"); got != "" {
		t.Fatalf("extractNewThreadLink without a link = %q, want empty", got)
	}
}

func TestExtractNewThreadForm(t *testing.T) {
	// 現行の板ページ (subject 先頭、submit は後ろ、MESSAGE は
	// textarea) でも、欄の順序は配信通りになるんや。
	page := `<html><body><form method="POST" accept-charset="Shift_JIS" action="/test/bbs.cgi">` +
		`<input name="subject"><input name="FROM"><input name="mail">` +
		`<input type="hidden" name="site" value="top_pcqa">` +
		`<input type="hidden" name="bbs" value="pcqa">` +
		`<input type="hidden" name="time" value="1797518555">` +
		`<input type="hidden" name="cert" value="cert999">` +
		`<input type="submit" name="submit" value="新規スレッド作成">` +
		`<textarea name="MESSAGE" rows="5"></textarea></form></body></html>`
	action, fields, err := extractNewThreadForm(page, "https://example.com/pcqa/", "タイトル", "名無し", "sage", ">>1 です")
	if err != nil {
		t.Fatalf("extractNewThreadForm: %v", err)
	}
	if action != "https://example.com/test/bbs.cgi" {
		t.Fatalf("action = %q, want bbs.cgi", action)
	}
	wantOrder := []string{"subject", "FROM", "mail", "site", "bbs", "time", "cert", "submit", "MESSAGE"}
	if len(fields) != len(wantOrder) {
		t.Fatalf("fields = %v, want order %v", fields, wantOrder)
	}
	for i, name := range wantOrder {
		if fields[i].Name != name {
			t.Fatalf("field %d = %q, want %q", i, fields[i].Name, name)
		}
	}
	if fields[0].Value != "タイトル" || fields[8].Value != ">>1 です" {
		t.Fatalf("subject/MESSAGE not substituted: %v", fields)
	}

	if _, _, err := extractNewThreadForm(`<html><body>no form here</body></html>`, "https://example.com/pcqa/", "タイトル", "", "", ">>1 です"); err == nil {
		t.Fatalf("extractNewThreadForm without a form: want error, got nil")
	}
}
