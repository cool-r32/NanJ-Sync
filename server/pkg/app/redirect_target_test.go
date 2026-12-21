package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// フォーム送信のあとの行き先 (return_to) のテストや。
// 未読表示から送ったら未読表示に留まり、変な行き先は "/" に落ちるで。

func TestRedirectTarget(t *testing.T) {
	cases := []struct {
		name     string
		returnTo string
		message  string
		want     string
	}{
		{"no return_to", "", "", "/"},
		{"list", "/", "", "/"},
		{"unread mode", "/?unread=1", "", "/?unread=1"},
		{"evil absolute", "https://evil.example.com/", "", "/"},
		{"evil protocol-relative", "//evil.example.com/", "", "/"},
		{"other page", "/settings", "", "/"},
		{"message on list", "/", "移したで", "/?message=" + url.QueryEscape("移したで")},
		{"message on unread", "/?unread=1", "移したで", "/?unread=1&message=" + url.QueryEscape("移したで")},
	}
	for _, tc := range cases {
		form := url.Values{}
		if tc.returnTo != "" {
			form.Set("return_to", tc.returnTo)
		}
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if got := redirectTarget(req, tc.message); got != tc.want {
			t.Errorf("%s: redirectTarget = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// 4つのハンドラ（DAT落ち表示の切り替え、フォルダ移動、
// フォルダ削除、新着チェックの開始）は、return_to を受け取って
// 未読表示へ戻るで。
func TestHandlersReturnToUnreadMode(t *testing.T) {
	srv := newTabBarTestServer(t)
	post := func(handler func(http.ResponseWriter, *http.Request), target, form string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}
	check := func(name string, rec *httptest.ResponseRecorder, want string) {
		t.Helper()
		if rec.Code != http.StatusSeeOther {
			t.Errorf("%s: status = %d, want 303", name, rec.Code)
		}
		if got := rec.Header().Get("Location"); got != want {
			t.Errorf("%s: Location = %q, want %q", name, got, want)
		}
	}

	// DAT落ち表示の切り替え：未読表示へ戻る。変な行き先は "/" へ落ちる。
	rec := post(srv.handleShowArchived, "/threads/show-archived", "show_archived=0&return_to=%2F%3Funread%3D1")
	check("show-archived to unread", rec, "/?unread=1")
	rec = post(srv.handleShowArchived, "/threads/show-archived", "show_archived=1&return_to=https%3A%2F%2Fevil.example.com%2F")
	check("show-archived with evil return_to", rec, "/")

	// フォルダ移動：Beta スレを未分類のまま移動して、未読表示へ戻る。
	beta := "https://example.com/test/read.cgi/software/200/"
	form := "url=" + url.QueryEscape(beta) + "&folder=&return_to=%2F%3Funread%3D1"
	rec = post(srv.handleFolderMove, "/threads/folder/move", form)
	check("folder move to unread", rec, "/?unread=1&message="+url.QueryEscape("未分類に戻したで"))

	// フォルダ削除：Beta をフォルダ「あとで読む」へ移してから消す。
	// 移動は未読表示へ、削除も未読表示へ戻るで。
	form = "url=" + url.QueryEscape(beta) + "&new_folder=" + url.QueryEscape("あとで読む") + "&return_to=%2F%3Funread%3D1"
	rec = post(srv.handleFolderMove, "/threads/folder/move", form)
	check("folder move to named folder", rec, "/?unread=1&message="+url.QueryEscape("フォルダ「あとで読む」へ移したで"))
	rec = post(srv.handleFolderDelete, "/threads/folder/delete", "folder="+url.QueryEscape("あとで読む")+"&return_to=%2F%3Funread%3D1")
	if rec.Code != http.StatusSeeOther {
		t.Errorf("folder delete: status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/?unread=1&message=") {
		t.Errorf("folder delete: Location = %q, want /?unread=1&message=...", got)
	}

	// 新着チェックの開始：テストサーバーは dat が無いから
	// 「使えんのや」のメッセージで未読表示へ戻るで。
	rec = post(srv.handleFreshCheckStart, "/threads/check-fresh", "return_to=%2F%3Funread%3D1")
	if rec.Code != http.StatusSeeOther {
		t.Errorf("fresh check start: status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/?unread=1&message="+url.QueryEscape("新着チェックはこのサーバーでは使えんのや") {
		t.Errorf("fresh check start: Location = %q, want the unread mode with the message", got)
	}

	// return_to が無いときは今まで通りスレ一覧へ戻るで。
	rec = post(srv.handleShowArchived, "/threads/show-archived", "show_archived=1")
	check("show-archived without return_to", rec, "/")
}
