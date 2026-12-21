package app

import (
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
)

// 上部ボタン・メッセージ統一（§4.1・§2.3）: 状態バナー（D）は
// notice notice-state、一時的なお知らせ（E）は notice のまま、
// という D／E の区別をページごとに確かめる。
// 後続ステップで他ページ分を足す前提で、ページごとの
// サブテストに分ける。

func TestNoticeStateVsTransient(t *testing.T) {
	// スレ画面（viewer.go）分。§2.3 のスレ画面の行：
	// Archived・Full・Filter・NG 件数は D（notice notice-state）、
	// Message は E（notice のまま #thread-message）、
	// Stale は D の中でも .warn のまま変えない。
	t.Run("viewer", func(t *testing.T) {
		newViewerServer := func(t *testing.T, result *dat.Result) *Server {
			t.Helper()
			st := openAppTestStore(t)
			t.Cleanup(func() { _ = st.Close() })
			srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
			srv.dat = stubDatFetcher{result: result}
			seedViewerThread(t, srv)
			return srv
		}

		// Archived・Full: oyster 取得かつ 1000 件なら両バナーが出る。
		// どちらも D やから notice notice-state になる。
		t.Run("archived_and_full", func(t *testing.T) {
			result := datResultWithPosts(1000)
			result.Source = dat.SourceOyster
			srv := newViewerServer(t, result)
			body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
			if !strings.Contains(body, `<p class="notice notice-state">このスレは DAT落ちしとるから、過去ログ倉庫から持ってきたで</p>`) {
				t.Errorf("archived banner should be notice notice-state (D)")
			}
			if !strings.Contains(body, `<p class="notice notice-state">このスレは1000件いったで。もう書き込めへんわ</p>`) {
				t.Errorf("full banner should be notice notice-state (D)")
			}
		})

		// Stale: .notice.warn のまま（§2.3）。notice-state の
		// バナーはこのページには出ない（themeStyleHTML の CSS
		// 規則自体は断片に含まれるため、クラス属性の形で見る）。
		t.Run("stale", func(t *testing.T) {
			result := sampleDatResult()
			result.Stale = true
			srv := newViewerServer(t, result)
			body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
			if !strings.Contains(body, `<p class="notice warn">新しいの取れんかったから、キャッシュ出しとるで</p>`) {
				t.Errorf("stale banner should stay notice warn")
			}
			if strings.Contains(body, `class="notice notice-state"`) {
				t.Errorf("stale-only view should not contain a notice-state banner")
			}
		})

		// Message: E やから notice のまま、id="thread-message" を保つ。
		t.Run("message", func(t *testing.T) {
			srv := newViewerServer(t, sampleDatResult())
			body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&message="+neturl.QueryEscape("NGルールを追加できへんかったわ"))
			if !strings.Contains(body, `<p class="notice" id="thread-message">NGルールを追加できへんかったわ</p>`) {
				t.Errorf("message banner should stay plain notice with id=thread-message (E)")
			}
			if strings.Contains(body, `notice-state" id="thread-message"`) {
				t.Errorf("message banner must not become notice-state")
			}
		})

		// Filter・NG 件数: どちらも D やから notice notice-state。
		// 抽出＋NG の組み合わせ（viewer_ng_test.go と同じ形）で
		// 両バナーを同時に出す。
		t.Run("filter_and_ng", func(t *testing.T) {
			srv := ngViewerServer(t, false)
			req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL+"&filter=name&fv="+neturl.QueryEscape("名無しさん"), nil)
			req.Header.Set("Authorization", basicAuth("user", "pass"))
			rec := httptest.NewRecorder()
			srv.handleThreadView(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, `<p class="notice notice-state">名前: 名無しさん のレスだけ出してるで`) {
				t.Errorf("filter banner should be notice notice-state (D)")
			}
			if !strings.Contains(body, `<p class="notice notice-state">1件あぼーんしたで</p>`) {
				t.Errorf("NG count banner should be notice notice-state (D)")
			}
		})
	})

	// ゴミ箱（trash.go）分。§2.3 のゴミ箱の行：
	// 成功文言は E（?message=、id trash-message 付き .notice＋
	// 8 秒消去スクリプト）、失敗文言は D（?error= で受けて
	// .notice-state で描き、消去スクリプトの対象にしない）。
	t.Run("trash", func(t *testing.T) {
		t.Run("success_is_transient", func(t *testing.T) {
			srv := newTabBarTestServer(t)
			code, _, body := doGet(t, srv, "/trash?message="+neturl.QueryEscape("戻したで。次の同期で端末にも戻るで"), srv.handleTrashPage)
			if code != http.StatusOK {
				t.Fatalf("status = %d, want 200", code)
			}
			if !strings.Contains(body, `<p class="notice" id="trash-message">戻したで。次の同期で端末にも戻るで</p>`) {
				t.Errorf("trash success message should be plain notice with id=trash-message (E)")
			}
			if !strings.Contains(body, `getElementById('trash-message')`) || !strings.Contains(body, `}, 8000);`) {
				t.Errorf("trash page should carry the 8000ms dismiss script for trash-message")
			}
		})
		t.Run("error_is_state", func(t *testing.T) {
			srv := newTabBarTestServer(t)
			code, _, body := doGet(t, srv, "/trash?error="+neturl.QueryEscape("戻せんかったわ"), srv.handleTrashPage)
			if code != http.StatusOK {
				t.Fatalf("status = %d, want 200", code)
			}
			if !strings.Contains(body, `<p class="notice notice-state">戻せんかったわ</p>`) {
				t.Errorf("trash error should be notice notice-state (D) from ?error=")
			}
			// 失敗文言の要素は消去スクリプトの対象（id 付き要素）に
			// なっていないこと。スクリプト自体は要素が無ければ
			// 何もしないガード付きで常駐する（admin.go と同じ形）。
			if strings.Contains(body, `id="trash-message"`) {
				t.Errorf("trash error must not be rendered as the dismiss target #trash-message")
			}
		})
	})

	// 板ページ（board.go）分。§2.3 の板ページの行：
	// 成功文言は E（id board-message）、失敗文言
	// （「その URL は追加できんわ」）は D（?error=／.notice-state）。
	// 描画は board_test.go のパターン（newBoardTestServer＋
	// handleBoardPage への直接リクエスト）に従う。
	t.Run("board", func(t *testing.T) {
		getBoard := func(t *testing.T, query string) string {
			t.Helper()
			srv := newBoardTestServer(t)
			req := httptest.NewRequest(http.MethodGet, "/board?from="+neturl.QueryEscape(viewerThreadURL)+query, nil)
			req.Header.Set("Authorization", basicAuth("user", "pass"))
			rec := httptest.NewRecorder()
			srv.handleBoardPage(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			return rec.Body.String()
		}
		t.Run("success_is_transient", func(t *testing.T) {
			body := getBoard(t, "&message="+neturl.QueryEscape("お気に入りに追加したで。次の同期で端末に届くで"))
			if !strings.Contains(body, `<p class="notice" id="board-message">お気に入りに追加したで。次の同期で端末に届くで</p>`) {
				t.Errorf("board success message should be plain notice with id=board-message (E)")
			}
			if !strings.Contains(body, `getElementById('board-message')`) || !strings.Contains(body, `}, 8000);`) {
				t.Errorf("board page should carry the 8000ms dismiss script for board-message")
			}
		})
		t.Run("error_is_state", func(t *testing.T) {
			body := getBoard(t, "&error="+neturl.QueryEscape("その URL は追加できんわ"))
			if !strings.Contains(body, `<p class="notice notice-state">その URL は追加できんわ</p>`) {
				t.Errorf("board error should be notice notice-state (D) from ?error=")
			}
			if strings.Contains(body, `id="board-message"`) {
				t.Errorf("board error must not be rendered as the dismiss target #board-message")
			}
		})
	})

	// ユーザー管理（users.go）分。§2.3 のユーザー管理の行：
	// 成功文言は E（タグは <p>、id users-message）、失敗文言は
	// D（?error=／.notice-state）。描画は users_test.go の
	// TestUsersPageAdminOnly のパターンで管理者（bob）として要求する。
	t.Run("users", func(t *testing.T) {
		getUsers := func(t *testing.T, target string) string {
			t.Helper()
			srv := multiUserServer(t)
			req := usersAuthedRequest(http.MethodGet, target, "bob", "bob-pass", nil)
			rec := httptest.NewRecorder()
			srv.handleUsers(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			return rec.Body.String()
		}
		t.Run("success_is_transient", func(t *testing.T) {
			body := getUsers(t, "/settings/users?message="+neturl.QueryEscape("ユーザー「carol」追加したで"))
			if !strings.Contains(body, `<p class="notice" id="users-message">ユーザー「carol」追加したで</p>`) {
				t.Errorf("users success message should be a <p> plain notice with id=users-message (E)")
			}
			if !strings.Contains(body, `getElementById('users-message')`) || !strings.Contains(body, `}, 8000);`) {
				t.Errorf("users page should carry the 8000ms dismiss script for users-message")
			}
		})
		t.Run("error_is_state", func(t *testing.T) {
			body := getUsers(t, "/settings/users?error="+neturl.QueryEscape("そのユーザーおらへんで"))
			if !strings.Contains(body, `<p class="notice notice-state">そのユーザーおらへんで</p>`) {
				t.Errorf("users error should be notice notice-state (D) from ?error=")
			}
			if strings.Contains(body, `id="users-message"`) {
				t.Errorf("users error must not be rendered as the dismiss target #users-message")
			}
		})
	})

	// メニュー（menu.go）分。§2.3 のメニューの行：
	// 取得失敗表示は D やから、別クラス .menu-failed をやめて
	// notice notice-state にする（消去スクリプトは付けない）。
	// 取得失敗の起こし方は menu_test.go の
	// TestHandleMenuPageOneMenuFailed のパターンに従う
	// （失敗 1 件＋成功 1 件の stubMenuFetcher）。
	t.Run("menu", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
			{URL: "https://dead.example/bbsmenu.html", Failed: true},
			{URL: "https://menu2.example/bbsmenu.html", Categories: []dat.MenuCategory{
				{Name: "コンピュータ", Boards: []dat.MenuBoard{
					{Name: "ソフトウェア", Location: dat.Location{Scheme: "https", Host: "egg.5ch.io", Board: "software"}},
				}},
			}},
		}}
		req := httptest.NewRequest(http.MethodGet, "/boards/menu", nil)
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleMenuPage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, `<div class="notice notice-state">このメニュー取れんかったわ…</div>`) {
			t.Errorf("menu failure note should be notice notice-state (D)")
		}
		if strings.Contains(body, `class="menu-failed"`) {
			t.Errorf("menu failure note should not keep the .menu-failed class")
		}
	})

	// スレ立て（newthread.go）分。§2.3 のスレ立ての行：
	// 確認画面の説明は D やから notice notice-state にする。
	// エラー再表示（.notice.warn）は D の中でも変えない
	// （フォームの再表示とセットで残るべきため）。
	// 描画は newthread_test.go のパターンに従う
	// （確認は確認結果を持つ stubPoster で確認フローを通す、
	// エラー再表示はバリデーションでフォームを描き直す）。
	t.Run("newthread", func(t *testing.T) {
		t.Run("confirm_is_state", func(t *testing.T) {
			poster := &stubPoster{
				confirmResult: &post.Result{
					Kind:      post.KindConfirmation,
					ThreadURL: newThreadBoardURL,
					Message:   "5ch の書き込み確認画面が出たで。",
					Confirmation: &post.Confirmation{
						BodyHTML:    "confirm body",
						Token:       "tok-1",
						SubmitLabel: "スレを立てるで",
					},
				},
			}
			srv, _ := newPostingServer(t, poster)
			rec := httptest.NewRecorder()
			srv.handleNewThreadConfirm(rec, authedRequest(http.MethodPost, "/threads/new/confirm", neturl.Values{"token": {"tok-1"}}))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, `<p class="notice notice-state">5ch の書き込み確認画面が出たで。下の枠ん中は掲示板の確認画面の内容をそのまま出しとるで</p>`) {
				t.Errorf("newthread confirm description should be notice notice-state (D)")
			}
		})
		t.Run("error_stays_warn", func(t *testing.T) {
			srv, _ := newPostingServer(t, &stubPoster{})
			form := neturl.Values{"board": {newThreadBoardURL}, "subject": {""}, "message": {"hello"}}
			rec := httptest.NewRecorder()
			srv.handleNewThread(rec, authedRequest(http.MethodPost, "/threads/new", form))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, `<div class="notice warn"><p><strong>タイトル入れてや</strong></p>`) {
				t.Errorf("newthread error redisplay should stay notice warn")
			}
			if strings.Contains(body, `class="notice notice-state"`) {
				t.Errorf("newthread error redisplay must not become notice-state")
			}
		})
	})

	// 書き込み（posting.go）分。§2.3 の書き込みの行：
	// スレ立てと同じく、確認画面の説明は D（notice notice-state）、
	// エラー再表示（.notice.warn）は変えない。
	// 描画は posting_test.go のパターンに従う
	// （確認は KindConfirmation の postResult で送信フローを通す、
	// エラー再表示は KindError の postResult でフォームを描き直す）。
	t.Run("posting", func(t *testing.T) {
		t.Run("confirm_is_state", func(t *testing.T) {
			poster := &stubPoster{
				postResult: &post.Result{
					Kind:      post.KindConfirmation,
					ThreadURL: postableThreadURL,
					Message:   "5ch の書き込み確認画面が表示されました。",
					Confirmation: &post.Confirmation{
						Token:       "token-abc",
						BodyHTML:    "書き込み確認<br>本文：テストです",
						SubmitLabel: "書き込む",
					},
				},
			}
			srv, _ := newPostingServer(t, poster)
			form := neturl.Values{"url": {postableThreadURL}, "message": {"テストです"}}
			rec := httptest.NewRecorder()
			srv.handlePost(rec, authedRequest(http.MethodPost, "/threads/post", form))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, `<p class="notice notice-state">5ch の書き込み確認画面が表示されました。下の枠ん中は掲示板の確認画面の内容をそのまま出しとるで</p>`) {
				t.Errorf("posting confirm description should be notice notice-state (D)")
			}
		})
		t.Run("error_stays_warn", func(t *testing.T) {
			poster := &stubPoster{postResult: &post.Result{
				Kind:      post.KindError,
				ThreadURL: postableThreadURL,
				Message:   "連投規制のため書き込めませんでした。時間をおいてお試しください。",
				Detail:    "ＥＲＲＯＲ - 連続投稿はできません。",
			}}
			srv, _ := newPostingServer(t, poster)
			form := neturl.Values{"url": {postableThreadURL}, "name": {"n"}, "mail": {""}, "message": {"本文そのまま"}}
			rec := httptest.NewRecorder()
			srv.handlePost(rec, authedRequest(http.MethodPost, "/threads/post", form))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, `<div class="notice warn"><p><strong>連投規制のため書き込めませんでした。時間をおいてお試しください。</strong></p>`) {
				t.Errorf("posting error redisplay should stay notice warn")
			}
			if strings.Contains(body, `class="notice notice-state"`) {
				t.Errorf("posting error redisplay must not become notice-state")
			}
		})
	})
}

// TestFailureRedirectsUseErrorParam（§2.3・セルフレビュー m-2 の対処）:
// 失敗文言が実際にハンドラから ?error= でリダイレクトされることを
// 確かめる。描画側（?error= を .notice-state で描く）だけやなく、
// POST ハンドラの振り分け自体を検証する。成功側が ?message= の
// ままであることもあわせて確かめる。
func TestFailureRedirectsUseErrorParam(t *testing.T) {
	post := func(t *testing.T, srv *Server, path, username, password string, form neturl.Values) *httptest.ResponseRecorder {
		t.Helper()
		form.Set("csrf", "test-token")
		req := usersAuthedRequest(http.MethodPost, path, username, password, form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "test-token"})
		rec := httptest.NewRecorder()
		srv.handler().ServeHTTP(rec, req)
		return rec
	}
	checkErrorRedirect := func(t *testing.T, rec *httptest.ResponseRecorder, wantPrefix, wantText string) {
		t.Helper()
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", rec.Code, rec.Body.String())
		}
		location := rec.Header().Get("Location")
		decoded, err := neturl.QueryUnescape(location)
		if err != nil {
			t.Fatalf("unescape Location: %v", err)
		}
		if !strings.HasPrefix(location, wantPrefix) || !strings.Contains(location, "error=") {
			t.Errorf("Location = %q, want prefix %q with error=", location, wantPrefix)
		}
		if strings.Contains(location, "message=") {
			t.Errorf("failure redirect should not use message=: %q", location)
		}
		if !strings.Contains(decoded, wantText) {
			t.Errorf("Location text = %q, want it to contain %q", decoded, wantText)
		}
	}

	t.Run("trash restore failure", func(t *testing.T) {
		srv := multiUserServer(t)
		rec := post(t, srv, "/threads/restore", "user", "pass", neturl.Values{
			"url": {"https://example.com/test/read.cgi/board/404/"},
		})
		checkErrorRedirect(t, rec, "/trash?error=", "戻せんかったわ")
	})

	t.Run("trash purge failure", func(t *testing.T) {
		srv := multiUserServer(t)
		rec := post(t, srv, "/threads/purge", "user", "pass", neturl.Values{
			"url": {"https://example.com/test/read.cgi/board/404/"},
		})
		checkErrorRedirect(t, rec, "/trash?error=", "ゴミ箱にあらへんかったわ")
	})

	t.Run("board add failure", func(t *testing.T) {
		srv := multiUserServer(t)
		rec := post(t, srv, "/threads/add", "user", "pass", neturl.Values{
			"url":      {"https://example.com/not-a-thread"},
			"title":    {"bogus"},
			"count":    {"1"},
			"boardurl": {"https://egg.5ch.io/software/"},
		})
		checkErrorRedirect(t, rec, "/board?boardurl=", "その URL は追加できんわ")
	})

	t.Run("users delete failure", func(t *testing.T) {
		srv := multiUserServer(t)
		rec := post(t, srv, "/settings/users", "bob", "bob-pass", neturl.Values{
			"action":   {"delete"},
			"username": {"nobody"},
		})
		checkErrorRedirect(t, rec, "/settings/users?error=", "")
	})
}
