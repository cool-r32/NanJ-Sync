package dat

// WishList 10：設定済み BBS メニューの複数対応。実効
// リストは改行で繋がれた bbsmenu_urls 設定から来る；
// 解決はメニューをスロット順に検索し、メニューブラウザは
// メニューごとに1セクション受け取り、1つのメニューの失敗が
// 他を壊すことは絶対にない。

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestConfiguredMenuURLs(t *testing.T) {
	cases := []struct {
		raw  string
		want []string
	}{
		{"", nil},
		{"   \n \n", nil},
		{"https://a.example/menu.html", []string{"https://a.example/menu.html"}},
		{
			"  https://a.example/menu.html  \n\nhttps://b.example/menu.html\n",
			[]string{"https://a.example/menu.html", "https://b.example/menu.html"},
		},
		{
			// 使えないエントリは落とされ、使えるものは順番を保つ。
			"not a url\nhttps://a.example/menu.html\nftp://x.example/m\nhttps://b.example/menu.html",
			[]string{"https://a.example/menu.html", "https://b.example/menu.html"},
		},
		{
			// 重複は最初の出現に潰れる。
			"https://a.example/menu.html\nhttps://b.example/menu.html\nhttps://a.example/menu.html",
			[]string{"https://a.example/menu.html", "https://b.example/menu.html"},
		},
		{
			// MaxMenuURLs で切られる。
			"https://1.example/m\nhttps://2.example/m\nhttps://3.example/m\nhttps://4.example/m\nhttps://5.example/m\nhttps://6.example/m",
			[]string{"https://1.example/m", "https://2.example/m", "https://3.example/m", "https://4.example/m", "https://5.example/m"},
		},
	}
	for _, tc := range cases {
		got := ConfiguredMenuURLs(tc.raw)
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("ConfiguredMenuURLs(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// twoMenuService はフィクスチャメニュー2件分の設定値 (改行区切り)
// とサービスを返す。WishList 06 でメニューの場所は
// ユーザーごとの設定になり、FetchMenus へ引数で渡す形に
// なった。
func twoMenuService(cache *Cache, menuURLs ...string) (*Service, string) {
	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	return svc, strings.Join(menuURLs, "\n")
}

// WishList 06：板移転の解決はデフォルトメニュー固定で、
// ユーザーのメニュー設定は使わない。ユーザーメニューが
// 板の新しいホームを載せていても、デフォルトメニューに
// 載っていなかったら解決はそちらへ行かない。
func TestFetchRelocationIgnoresUserMenus(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	// デフォルトメニューはその板を載せていない；ユーザーメニューは載せている。
	defaultMenu, _ := menuServer(t, [2]string{"otherboard", "https://example.com"})
	userMenu, _ := menuServer(t, [2]string{"board", newSrv.URL})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = defaultMenu.URL

	// ユーザーメニューの閲覧はできる (板ブラウザ用)。
	sections := svc.FetchMenus(context.Background(), userMenu.URL)
	if len(sections) != 1 || sections[0].Failed {
		t.Fatalf("sections = %+v, want the user menu loaded", sections)
	}
	// ただし移転解決はユーザーメニューを見ないため、取得は失敗する。
	if _, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/"); err == nil {
		t.Fatalf("Fetch resolved via the user menu, want failure (relocation uses the default menu only)")
	}
}

// FetchMenus は設定済みメニューごとに1セクションを順番に
// 報告する；死んだメニューは失敗したセクションであって、
// 失敗した呼び出しではない。
func TestFetchMenusSectionsAndFailure(t *testing.T) {
	cache := openTestCache(t)
	deadMenu, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	})
	menu2, _ := menuServer(t,
		[2]string{"board", "https://egg.5ch.io"},
		[2]string{"board2", "https://mao.5ch.io"},
	)

	svc, configured := twoMenuService(cache, deadMenu.URL, menu2.URL)
	sections := svc.FetchMenus(context.Background(), configured)
	if len(sections) != 2 {
		t.Fatalf("sections = %+v, want 2", sections)
	}
	if sections[0].URL != deadMenu.URL || !sections[0].Failed || sections[0].Categories != nil {
		t.Fatalf("section 0 = %+v, want the dead menu as failed with no categories", sections[0])
	}
	if sections[1].URL != menu2.URL || sections[1].Failed {
		t.Fatalf("section 1 = %+v, want the live menu loaded", sections[1])
	}
	if len(sections[1].Categories) != 1 || len(sections[1].Categories[0].Boards) != 2 {
		t.Fatalf("section 1 categories = %+v, want the fixture category with 2 boards", sections[1].Categories)
	}
}

// 設定済みメニューが全部失敗したら、全セクションが失敗となる —
// 呼び出し側（メニューページ）はそれを全面失敗パスに変える。
// 単一メニュー版がエラーになったのとまったく同じである。
func TestFetchMenusAllFail(t *testing.T) {
	cache := openTestCache(t)
	dead1, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	})
	dead2, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusServiceUnavailable)
	})

	svc, configured := twoMenuService(cache, dead1.URL, dead2.URL)
	sections := svc.FetchMenus(context.Background(), configured)
	if len(sections) != 2 || !sections[0].Failed || !sections[1].Failed {
		t.Fatalf("sections = %+v, want both failed", sections)
	}

	// 解決も同じくメニューの中に何も見つけられず、板トップ
	// 追跡だけにフォールバックする（ここでは 404 になる）。
	// そのため取得はホームをでっち上げず失敗する。
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	if _, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/"); err == nil {
		t.Fatalf("Fetch with all menus dead = nil error, want failure")
	}
}

// WishList 06 二周目レビュー指摘4: デフォルトメニューの取得が
// 失敗しているときでも、直近に閲覧されたユーザーメニューの
// 結果で移転解決してはならない。フェッチャは全ユーザー
// 共有であるため、他人の閲覧が解決先を左右してしまうからである。
func TestFetchRelocationDefaultMenuDeadIgnoresUserMenu(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	// デフォルトメニューは死んでいる；ユーザーメニューは板の
	// 新しいホームを載せている。
	deadMenu, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	})
	userMenu, _ := menuServer(t, [2]string{"board", newSrv.URL})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = deadMenu.URL

	// 先にユーザーメニューを閲覧してキャッシュに載せる。
	sections := svc.FetchMenus(context.Background(), userMenu.URL)
	if len(sections) != 1 || sections[0].Failed {
		t.Fatalf("sections = %+v, want the user menu loaded", sections)
	}
	// デフォルト障害時でもユーザーメニューでは解決されない。
	if _, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/"); err == nil {
		t.Fatalf("Fetch resolved via the user menu while the default menu was dead, want failure")
	}
}
