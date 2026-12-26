package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
)

type stubMenuBoardProvider struct {
	boards map[string]bool
}

func (s stubMenuBoardProvider) FetchMenus(_ context.Context, _ string) []dat.MenuSource {
	return nil
}

func (s stubMenuBoardProvider) MenuBoardSet(_ context.Context, _ string) map[string]bool {
	return s.boards
}

// 案件 1: 検索バーと AI 要約バーの上部固定帯、動的 --toolbar-height、
// scroll-margin-top、ツリー表示の IntersectionObserver rootMargin 差し引きを検証するで。
func TestViewerStickyToolbarAndTreeObserverMargin(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	srv.llm = &stubSummarizer{}
	seedViewerThreadRead(t, srv, 2, 5)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")

	// 固定帯の CSS と構造（検索バーと要約バーを包み、要約パネルは外にある）
	for _, want := range []string{
		`.thread-toolbar { position: sticky; top: var(--app-header-height, calc(1.0625rem + 23px));`,
		`.thread-toolbar-title {`,
		`text-overflow: ellipsis`,
		`background: var(--bar-bg`,
		`scroll-margin-top: calc(var(--app-header-height, 40px) + var(--toolbar-height, 0px) + 8px);`,
		`<div class="thread-toolbar" id="thread-toolbar">`,
		`<div class="thread-toolbar-title" id="thread-toolbar-title">viewer thread</div>`,
		`document.documentElement.style.setProperty('--app-header-height', headerH + 'px');`,
		`document.documentElement.style.setProperty('--toolbar-height', h + 'px');`,
		`readCSSPx('--app-header-height') + readCSSPx('--toolbar-height')`,
		`nanjsync:toolbar-resize`,
		`rootMargin: (-topMargin) + 'px 0px 0px 0px'`,
		`rect.bottom > topOffset && rect.top < window.innerHeight`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("viewer HTML missing %q", want)
		}
	}

	toolbarIdx := strings.Index(body, `<div class="thread-toolbar" id="thread-toolbar">`)
	titleIdx := strings.Index(body, `<div class="thread-toolbar-title" id="thread-toolbar-title">viewer thread</div>`)
	searchIdx := strings.Index(body, `<div class="search-bar">`)
	sumBarIdx := strings.Index(body, `<div class="summarize-bar">`)
	panelIdx := strings.Index(body, `<section id="summarize-panel"`)
	if !(toolbarIdx > 0 && toolbarIdx < titleIdx && titleIdx < searchIdx && searchIdx < sumBarIdx && sumBarIdx < panelIdx) {
		t.Fatalf("unexpected element order: toolbar=%d title=%d search=%d sumBar=%d panel=%d", toolbarIdx, titleIdx, searchIdx, sumBarIdx, panelIdx)
	}
	if strings.Contains(body[titleIdx:searchIdx], "<a ") {
		t.Errorf("toolbar thread title must be plain text, not a link")
	}

	// AI 要約が無効でも固定帯のスレタイは常に出ること。
	srv.llm = nil
	noLLMBody := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if !strings.Contains(noLLMBody, `<div class="thread-toolbar-title" id="thread-toolbar-title">viewer thread</div>`) {
		t.Errorf("toolbar thread title should render even when LLM summarize is disabled")
	}
	// 要約パネルは固定帯ラッパの外に置かれていること（toolbar 開始〜panel 開始の間で div が全て閉じている）
	between := body[toolbarIdx:panelIdx]
	if opens, closes := strings.Count(between, "<div"), strings.Count(between, "</div>"); opens == 0 || opens != closes {
		t.Errorf("summarize-panel must sit outside .thread-toolbar (div opens=%d closes=%d)", opens, closes)
	}
}

// 案件 4: レス本文中のリンク変換と、未登録スレのリンク経由表示（署名＋許可ホスト＋遷移種別境界）を検証するで。
func TestViewerInternalLinksAndUnregisteredThreadView(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	otherThread := "https://egg.5ch.io/test/read.cgi/software/1740000001/"
	customThread := "https://bbs.example.org/test/read.cgi/customboard/1700000001/"
	unknownHostThread := "https://unknown.example.net/test/read.cgi/board/999/"
	boardURL := "https://egg.5ch.io/software/"
	extURL := "https://example.org/releases/latest"

	res := &dat.Result{
		Thread: &dat.Thread{
			Title: "現行スレ",
			Posts: []dat.Post{
				{
					Number: 1,
					Name:   "名無しさん",
					Date:   "2026/12/22(火) 12:00:00 ID:abc12345",
					Body:   "前スレ " + otherThread + "<br>板 " + boardURL + "<br>配布 " + extURL,
				},
			},
		},
		Source: dat.SourceDat,
	}

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: res}
	srv.menu = stubMenuBoardProvider{
		boards: map[string]bool{
			dat.BoardKey("bbs.example.org", "customboard"): true,
		},
	}
	srv.llm = &stubSummarizer{}
	srv.setPosterForTest(&stubPoster{})
	seedViewerThread(t, srv)

	// (1) お気に入りスレ内で 5ch 前スレ（署名付き）・板 URL が内部リンク化され、外部 URL は外部のまま
	favBody := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	validSig := srv.signThreadLink("user", otherThread)
	wantThreadHref := `/thread?url=` + url.QueryEscape(otherThread) + `&amp;sig=` + validSig
	if !strings.Contains(favBody, `href="`+wantThreadHref+`"`) {
		t.Errorf("other 5ch thread should render as signed internal /thread link, want %q", wantThreadHref)
	}
	if !strings.Contains(favBody, `href="/board?boardurl=`+url.QueryEscape(boardURL)+`"`) {
		t.Errorf("5ch board URL should render as internal /board link")
	}
	if !strings.Contains(favBody, `href="`+extURL+`" rel="noopener noreferrer" target="_blank"`) {
		t.Errorf("external URL must stay external with target=_blank")
	}

	// (2) レス内リンク経由（正当な sig + same-origin + 5ch ホスト）なら未登録スレを表示でき、
	//     お気に入りには自動追加されず、書き込み・要約・ツリー既読追跡も出えへんで。
	//     また、表示モード切替と抽出リンクに sig が引き継がれるで。
	req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(otherThread)+"&sig="+url.QueryEscape(validSig)+"&view=tree", nil)
	attachDefaultSession(t, srv, req)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed unregistered 5ch thread status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	unregBody := rec.Body.String()
	if !strings.Contains(unregBody, "現行スレ") {
		t.Errorf("unregistered thread body missing title")
	}
	if !strings.Contains(unregBody, `&view=normal&sig=`+validSig) {
		t.Errorf("unregistered thread floatbar view-switch link should preserve sig without percent-encoding &: %s", floatbarSection(t, unregBody))
	}
	if strings.Contains(unregBody, `%26sig%3d`) || strings.Contains(unregBody, `%26sig%3D`) {
		t.Errorf("unregistered thread links must not percent-encode &sig=")
	}
	for _, forbidden := range []string{
		`id="summarize-btn"`,
		`id="summarize-all-btn"`,
		`/threads/post?url=`,
		`/threads/new?board=`,
		`/threads/viewed`,
		`class="post new"`,
	} {
		if strings.Contains(unregBody, forbidden) {
			t.Errorf("unregistered thread view must not contain %q", forbidden)
		}
	}
	if _, found, err := srv.store.GetThread(context.Background(), "user", otherThread); err != nil || found {
		t.Fatalf("viewing unregistered thread must not add to favorites: found=%v err=%v", found, err)
	}

	// (2b) 設定済み BBS MENU に含まれるカスタム板の未登録スレも正当な sig + same-origin なら表示できるで。
	customSig := srv.signThreadLink("user", customThread)
	creq := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(customThread)+"&sig="+url.QueryEscape(customSig), nil)
	attachDefaultSession(t, srv, creq)
	creq.Header.Set("Sec-Fetch-Site", "same-origin")
	crec := httptest.NewRecorder()
	srv.handleThreadView(crec, creq)
	if crec.Code != http.StatusOK {
		t.Fatalf("signed unregistered custom menu thread status = %d, want 200", crec.Code)
	}

	// (3) 厳格な許可境界：直打ち・署名なし・改ざん署名・他ユーザー署名・対象外ホスト・
	//     cross-site・prefetch・非 read.cgi・未登録したらばはすべて 404 で拒否
	blockedCases := []struct {
		name    string
		target  string
		sig     string
		headers map[string]string
	}{
		{
			name:    "direct URL without sig (Sec-Fetch-Site none)",
			target:  otherThread,
			sig:     "",
			headers: map[string]string{"Sec-Fetch-Site": "none"},
		},
		{
			name:    "direct URL without sig (Sec-Fetch-Site same-origin)",
			target:  otherThread,
			sig:     "",
			headers: map[string]string{"Sec-Fetch-Site": "same-origin"},
		},
		{
			name:    "signed URL pasted in address bar (Sec-Fetch-Site none)",
			target:  otherThread,
			sig:     validSig,
			headers: map[string]string{"Sec-Fetch-Site": "none"},
		},
		{
			name:    "tampered sig",
			target:  otherThread,
			sig:     "deadbeefdeadbeefdeadbeefdeadbeef",
			headers: map[string]string{"Sec-Fetch-Site": "same-origin"},
		},
		{
			name:    "other user's sig",
			target:  otherThread,
			sig:     srv.signThreadLink("other-user", otherThread),
			headers: map[string]string{"Sec-Fetch-Site": "same-origin"},
		},
		{
			name:    "non-5ch non-menu host even with valid sig",
			target:  unknownHostThread,
			sig:     srv.signThreadLink("user", unknownHostThread),
			headers: map[string]string{"Sec-Fetch-Site": "same-origin"},
		},
		{
			name:    "cross-site unregistered",
			target:  otherThread,
			sig:     validSig,
			headers: map[string]string{"Sec-Fetch-Site": "cross-site"},
		},
		{
			name:    "prefetch unregistered via Sec-Purpose",
			target:  otherThread,
			sig:     validSig,
			headers: map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Purpose": "prefetch"},
		},
		{
			name:    "prefetch unregistered via Sec-Fetch-Mode",
			target:  otherThread,
			sig:     validSig,
			headers: map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "prefetch"},
		},
		{
			name:    "arbitrary non-readcgi URL",
			target:  "https://example.com/secret.txt",
			sig:     srv.signThreadLink("user", "https://example.com/secret.txt"),
			headers: map[string]string{"Sec-Fetch-Site": "same-origin"},
		},
		{
			name:    "unregistered shitaraba URL",
			target:  "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/",
			sig:     srv.signThreadLink("user", "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"),
			headers: map[string]string{"Sec-Fetch-Site": "same-origin"},
		},
	}
	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			path := "/thread?url=" + url.QueryEscape(tc.target)
			if tc.sig != "" {
				path += "&sig=" + url.QueryEscape(tc.sig)
			}
			breq := httptest.NewRequest(http.MethodGet, path, nil)
			attachDefaultSession(t, srv, breq)
			for k, v := range tc.headers {
				breq.Header.Set(k, v)
			}
			brec := httptest.NewRecorder()
			srv.handleThreadView(brec, breq)
			if brec.Code != http.StatusNotFound {
				t.Errorf("%s: status = %d, want 404", tc.name, brec.Code)
			}
		})
	}
}
