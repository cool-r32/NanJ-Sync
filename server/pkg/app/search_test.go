package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/store"
	"golang.org/x/text/encoding/japanese"
)

type forbidHTTPTransport struct {
	t     *testing.T
	allow bool
}

func (f *forbidHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if f.allow {
		return nil, fmt.Errorf("test stubbed HTTP request: %s", req.URL.String())
	}
	f.t.Fatalf("unexpected external HTTP request during search: %s %s", req.Method, req.URL.String())
	return nil, fmt.Errorf("forbidden HTTP request: %s", req.URL.String())
}

func encodeTestSJIS(t *testing.T, s string) []byte {
	t.Helper()
	b, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode sjis: %v", err)
	}
	return b
}

func encodeTestEUCJP(t *testing.T, s string) []byte {
	t.Helper()
	b, err := japanese.EUCJP.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode euc-jp: %v", err)
	}
	return b
}

func newSearchTestServer(t *testing.T, cacheKey []byte) (*Server, *dat.Cache, string, *forbidHTTPTransport) {
	t.Helper()
	dir := t.TempDir()
	stPath := filepath.Join(dir, "monasync.db")
	st, err := store.Open(stPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cachePath := filepath.Join(dir, "dat_cache.db")
	cache, err := dat.OpenCacheWithKey(cachePath, cacheKey)
	if err != nil {
		t.Fatalf("dat.OpenCacheWithKey: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	transport := &forbidHTTPTransport{t: t}
	svc := dat.NewService(cache)
	svc.Fetcher.Client = &http.Client{Transport: transport}

	cfg := config.Config{
		User:       "alice",
		Password:   "pass",
		DailyLimit: 30,
	}
	srv := NewWithDat(cfg, st, svc)
	if err := st.CreateUser(context.Background(), "bob", "bob-pass-1234A!", false); err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}
	return srv, cache, dir, transport
}

func readCacheLastUsedAt(t *testing.T, cachePath string, cacheKey []byte) map[string]string {
	t.Helper()
	db, err := dbopen.Open(cachePath, dbopen.Options{Key: cacheKey, CacheMode: true})
	if err != nil {
		t.Fatalf("dbopen cache: %v", err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT url, last_used_at FROM dat_cache`)
	if err != nil {
		t.Fatalf("query last_used_at: %v", err)
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var u, ts string
		if err := rows.Scan(&u, &ts); err != nil {
			t.Fatalf("scan last_used_at: %v", err)
		}
		out[u] = ts
	}
	return out
}

func setCacheLastUsedAt(t *testing.T, cachePath string, cacheKey []byte, ts string) {
	t.Helper()
	db, err := dbopen.Open(cachePath, dbopen.Options{Key: cacheKey, CacheMode: true})
	if err != nil {
		t.Fatalf("dbopen cache: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE dat_cache SET last_used_at = ?`, ts); err != nil {
		t.Fatalf("update last_used_at: %v", err)
	}
}

func getSearchAs(t *testing.T, srv *Server, username, rawPath string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://example.local"+rawPath, nil)
	attachSessionFor(t, srv, req, username)
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	return rec
}

var searchTestSessionSeq int

func attachSessionFor(t *testing.T, srv *Server, req *http.Request, username string) {
	t.Helper()
	searchTestSessionSeq++
	tok := fmt.Sprintf("search-sess-%s-%d", username, searchTestSessionSeq)
	if err := srv.store.CreateSession(context.Background(), tok, username, 24*time.Hour); err != nil {
		t.Fatalf("CreateSession(%s): %v", username, err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: tok})
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "search-csrf"})
}

func TestSearchPureReadOnlyZeroSideEffects(t *testing.T) {
	srv, cache, dir, _ := newSearchTestServer(t, nil)
	ctx := context.Background()
	cachePath := filepath.Join(dir, "dat_cache.db")

	u := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000101/"
	if _, err := srv.store.AddThread(ctx, "alice", u, "純粋読み取りテストスレ", "★", 5); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	if _, err := srv.store.UpdateThread(ctx, "alice", u, 1, 1, 5); err != nil {
		t.Fatalf("UpdateThread: %v", err)
	}
	if err := srv.store.RecordRead(ctx, "alice", u, "純粋読み取りテストスレ"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}
	raw := "名無し<>sage<>2026/12/31(木) 10:00:00 ID:aa11<> サイドエフェクト検証ｶﾞﾁ本文 <>純粋読み取りテストスレ\n"
	if err := cache.Put(ctx, u, encodeTestSJIS(t, raw), "", dat.SourceDat); err != nil {
		t.Fatalf("cache.Put: %v", err)
	}
	const oldTS = "2026-01-01T00:00:00.000000000Z"
	setCacheLastUsedAt(t, cachePath, nil, oldTS)

	// セッションは GET /search の前に 1 回だけ発行し、検索実行中は CreateSession も呼ばない。
	req := httptest.NewRequest(http.MethodGet, "http://example.local/search?q="+url.QueryEscape("ガチ本文"), nil)
	attachSessionFor(t, srv, req, "alice")

	beforeThread, found, err := srv.store.GetThread(ctx, "alice", u)
	if err != nil || !found {
		t.Fatalf("GetThread before: found=%v err=%v", found, err)
	}
	beforeHist, err := srv.store.ListReadHistory(ctx, "alice", 50, 0)
	if err != nil {
		t.Fatalf("ListReadHistory before: %v", err)
	}
	beforeLRU := readCacheLastUsedAt(t, cachePath, nil)

	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /search = %d, body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<mark>ｶﾞﾁ本文</mark>") {
		t.Fatalf("expected highlight in search result, got %s", body)
	}

	// 1) last_used_at が 1 文字も変わっていないこと。
	afterLRU := readCacheLastUsedAt(t, cachePath, nil)
	if afterLRU[u] != oldTS || beforeLRU[u] != afterLRU[u] {
		t.Fatalf("last_used_at mutated: before=%q after=%q", beforeLRU[u], afterLRU[u])
	}

	// 2) threads の既読位置・UpdatedAt が変わっていないこと。
	afterThread, found, err := srv.store.GetThread(ctx, "alice", u)
	if err != nil || !found {
		t.Fatalf("GetThread after: found=%v err=%v", found, err)
	}
	if afterThread.Read != beforeThread.Read || afterThread.Now != beforeThread.Now ||
		afterThread.Count != beforeThread.Count || afterThread.UpdatedAt != beforeThread.UpdatedAt {
		t.Fatalf("thread record mutated: before=%+v after=%+v", beforeThread, afterThread)
	}

	// 3) read_history の件数・内容が変わっていないこと。
	afterHist, err := srv.store.ListReadHistory(ctx, "alice", 50, 0)
	if err != nil {
		t.Fatalf("ListReadHistory after: %v", err)
	}
	if len(afterHist) != len(beforeHist) || afterHist[0].At != beforeHist[0].At {
		t.Fatalf("read_history mutated: before=%+v after=%+v", beforeHist, afterHist)
	}

	// 4) 日次書き込み DB が新規作成されていないこと。
	if entries, err := os.ReadDir(filepath.Join(dir, "monasync_post")); err == nil && len(entries) > 0 {
		t.Fatalf("unexpected post DB created during search: %v", entries)
	}
}

func TestSearchMultiUserIsolationAndSignedLinks(t *testing.T) {
	srv, cache, _, transport := newSearchTestServer(t, nil)
	ctx := context.Background()

	aliceSecretURL := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000201/"
	bobFavURL := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000202/"
	bobTrash5ch := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000203/"
	bobHist5ch := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000204/"
	bobTrashShita := "https://jbbs.shitaraba.net/bbs/read.cgi/sports/12345/1700000205/"
	bobFavShita := "https://jbbs.shitaraba.net/bbs/read.cgi/sports/12345/1700000206/"

	_, _ = srv.store.AddThread(ctx, "alice", aliceSecretURL, "Alice Secret", "★", 1)
	_, _ = srv.store.AddThread(ctx, "bob", bobFavURL, "Bob Fav", "★", 1)
	_, _ = srv.store.AddThread(ctx, "bob", bobTrash5ch, "Bob Trash", "★", 1)
	_, _ = srv.store.DeleteThread(ctx, "bob", bobTrash5ch)
	_ = srv.store.RecordRead(ctx, "bob", bobHist5ch, "Bob Hist")
	_, _ = srv.store.AddThread(ctx, "bob", bobTrashShita, "Bob Trash Shita", "★", 1)
	_, _ = srv.store.DeleteThread(ctx, "bob", bobTrashShita)
	_, _ = srv.store.AddThread(ctx, "bob", bobFavShita, "Bob Fav Shita", "★", 1)

	_ = cache.Put(ctx, aliceSecretURL, encodeTestSJIS(t, "名<>sage<>2026/12/31 12:00:00 ID:a<> アリス専用秘密トークン <>Alice Secret\n"), "", dat.SourceDat)
	_ = cache.Put(ctx, bobFavURL, encodeTestSJIS(t, "名<>sage<>2026/12/31 12:00:00 ID:b<> 共通キーワードやで <>Bob Fav\n"), "", dat.SourceDat)
	_ = cache.Put(ctx, bobTrash5ch, encodeTestSJIS(t, "名<>sage<>2026/12/31 12:00:00 ID:c<> 共通キーワードやで <>Bob Trash\n"), "", dat.SourceDat)
	_ = cache.Put(ctx, bobHist5ch, encodeTestSJIS(t, "名<>sage<>2026/12/31 12:00:00 ID:d<> 共通キーワードやで <>Bob Hist\n"), "", dat.SourceDat)
	_ = cache.Put(ctx, bobTrashShita, encodeTestEUCJP(t, "1<>名<>sage<>2026/12/31 12:00:00<> 共通キーワードやで <>Bob Trash Shita<>ID:e\n"), "", dat.SourceRawmode)
	_ = cache.Put(ctx, bobFavShita, encodeTestEUCJP(t, "1<>名<>sage<>2026/12/31 12:00:00<> 共通キーワードやで <>Bob Fav Shita<>ID:f\n"), "", dat.SourceRawmode)

	// bob が alice 固有語を検索しても 0 件・走査スレ数にも alice のスレは含まれない（4 スレ）。
	secRec := getSearchAs(t, srv, "bob", "/search?q="+url.QueryEscape("アリス専用秘密トークン"))
	if secRec.Code != http.StatusOK {
		t.Fatalf("bob secret search status = %d", secRec.Code)
	}
	secBody := secRec.Body.String()
	if strings.Contains(secBody, "Alice Secret") || !strings.Contains(secBody, "キャッシュ済み 4 スレ中") {
		t.Fatalf("isolation leak in bob search: %s", secBody)
	}

	// bob の共通検索: お気に入り 2 件（5ch+したらば）＋ゴミ箱 5ch＋履歴 5ch（ゴミ箱したらば除外）。
	rec := getSearchAs(t, srv, "bob", "/search?q="+url.QueryEscape("共通キーワード"))
	if rec.Code != http.StatusOK {
		t.Fatalf("bob common search status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "4 スレ（4 件）") {
		t.Fatalf("expected 4 matched threads (excluding trashed shitaraba), got %s", body)
	}
	if strings.Contains(body, "Bob Trash Shita") {
		t.Fatalf("trashed shitaraba thread must be excluded")
	}
	if !strings.Contains(body, `<span class="state-badge">ゴミ箱</span>`) || !strings.Contains(body, `<span class="state-badge">履歴</span>`) {
		t.Fatalf("expected trash and history badges, got %s", body)
	}

	// ゴミ箱 5ch の署名付きリンクが viewer で 200 OK で開き、お気に入りに復活しないこと。
	// viewer 描画時の内部リンク用 BBS MENU 取得は search 外の既存挙動のため許可する。
	transport.allow = true
	bobSig := srv.signThreadLink("bob", bobTrash5ch)
	if !strings.Contains(body, "&amp;sig="+bobSig) {
		t.Fatalf("expected signed link for trashed 5ch thread in %s", body)
	}
	vreq := httptest.NewRequest(http.MethodGet, "http://example.local/thread?url="+url.QueryEscape(bobTrash5ch)+"&sig="+bobSig, nil)
	attachSessionFor(t, srv, vreq, "bob")
	vreq.Header.Set("Sec-Fetch-Site", "same-origin")
	vreq.Header.Set("Sec-Fetch-Mode", "navigate")
	vrec := httptest.NewRecorder()
	srv.handler().ServeHTTP(vrec, vreq)
	if vrec.Code != http.StatusOK {
		t.Fatalf("viewer signed link status = %d, body=%s", vrec.Code, vrec.Body.String())
	}
	if _, fav, _ := srv.store.GetThread(ctx, "bob", bobTrash5ch); fav {
		t.Fatalf("opening signed search result must not re-add trashed thread to favorites")
	}

	// alice 用の署名を bob が使っても 404 で弾かれること。
	aliceSig := srv.signThreadLink("alice", bobTrash5ch)
	badReq := httptest.NewRequest(http.MethodGet, "http://example.local/thread?url="+url.QueryEscape(bobTrash5ch)+"&sig="+aliceSig, nil)
	attachSessionFor(t, srv, badReq, "bob")
	badReq.Header.Set("Sec-Fetch-Site", "same-origin")
	badReq.Header.Set("Sec-Fetch-Mode", "navigate")
	badRec := httptest.NewRecorder()
	srv.handler().ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusNotFound {
		t.Fatalf("cross-user sig status = %d, want 404", badRec.Code)
	}
}

func TestSearchNGFilteringExcerptsAndValidation(t *testing.T) {
	srv, cache, _, _ := newSearchTestServer(t, nil)
	ctx := context.Background()

	u := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000301/"
	_, _ = srv.store.AddThread(ctx, "alice", u, "NGテストスレ", "★", 10)
	_ = srv.store.AddNGRule(ctx, "alice", store.NGRuleKindWord, "伏字ワード")
	_ = srv.store.AddNGRule(ctx, "alice", store.NGRuleKindID, "ngid1111")
	_ = srv.store.AddNGRule(ctx, "alice", store.NGRuleKindName, "あぼーんマン")
	_ = srv.store.AddNGRule(ctx, "alice", store.NGRuleKindWatchoi, "0123-abcd")
	_ = srv.store.SetNGIDCountThreshold(ctx, "alice", 2)
	_ = srv.store.SetNGChainAboon(ctx, "alice", true)

	raw := strings.Join([]string{
		"良スレ主<>sage<>2026/12/31 12:00:00 ID:ok0001<> ターゲット1 <>NGテストスレ",
		"名<>sage<>2026/12/31 12:01:00 ID:ok0002<> ターゲット2 伏字ワード <>",
		"名<>sage<>2026/12/31 12:02:00 ID:ngid1111<> ターゲット3 <>",
		"あぼーんマン<>sage<>2026/12/31 12:03:00 ID:ok0003<> ターゲット4 <>",
		"名<>sage<>2026/12/31 12:04:00 ﾜｯﾁｮｲ 0123-abcd ID:ok0004<> ターゲット5 <>",
		"名<>sage<>2026/12/31 12:05:00 ID:spam99<> ターゲット6 <>",
		"名<>sage<>2026/12/31 12:06:00 ID:spam99<> ターゲット7 <>",
		"名<>sage<>2026/12/31 12:07:00 ID:chain01<> &gt;&gt;3 ターゲット8 連鎖 <>",
		"名<>sage<>2026/12/31 12:08:00 ID:ok0005<> ターゲット9 <>",
		"名<>sage<>2026/12/31 12:09:00 ID:ok0006<> ターゲット10 <>",
		"名<>sage<>2026/12/31 12:10:00 ID:ok0007<> ターゲット11 <>",
	}, "\n") + "\n"
	_ = cache.Put(ctx, u, encodeTestSJIS(t, raw), "", dat.SourceDat)

	// 生存レスは 1, 9, 10, 11 の 4 件 → 抜粋 3 件＋「ほか 1 件」。
	rec := getSearchAs(t, srv, "alice", "/search?q="+url.QueryEscape("ターゲット"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"1 スレ（4 件）",
		`4 件ヒット`,
		"&gt;&gt;1</a>",
		"&gt;&gt;9</a>",
		"&gt;&gt;10</a>",
		"ほか 1 件このスレでヒットしとるで",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in body:\n%s", want, body)
		}
	}
	for _, forbid := range []string{"ターゲット2", "ターゲット3", "ターゲット4", "ターゲット5", "ターゲット6", "ターゲット7", "ターゲット8", "&gt;&gt;11</a>"} {
		if strings.Contains(body, forbid) {
			t.Errorf("unexpected %q in body", forbid)
		}
	}

	// クエリバリデーション（201 文字 / 9 語）。
	rLong := getSearchAs(t, srv, "alice", "/search?q="+url.QueryEscape(strings.Repeat("あ", 201)))
	if rLong.Code != http.StatusBadRequest || !strings.Contains(rLong.Body.String(), "検索語が長すぎるで（200 文字までにしてや）") {
		t.Fatalf("long query = %d, %s", rLong.Code, rLong.Body.String())
	}
	rMany := getSearchAs(t, srv, "alice", "/search?q="+url.QueryEscape("a b c d e f g h i"))
	if rMany.Code != http.StatusBadRequest || !strings.Contains(rMany.Body.String(), "キーワードが多すぎるで（8 個までにしてや）") {
		t.Fatalf("many terms = %d, %s", rMany.Code, rMany.Body.String())
	}

	// XSS 確認: クエリに <script> を入れてもそのまま描画されないこと。
	rXSS := getSearchAs(t, srv, "alice", "/search?q="+url.QueryEscape(`<script>alert(1)</script>`))
	if rXSS.Code != http.StatusOK || strings.Contains(rXSS.Body.String(), `<script>alert(1)</script>`) {
		t.Fatalf("XSS leaked in search response")
	}
}

func TestSearchPaginationTruncationEncryptedAndDisabled(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(0xA0 + i)
	}
	srv, cache, _, _ := newSearchTestServer(t, key)
	ctx := context.Background()

	// 205 スレを投入して上限 200 スレ打ち切り＋10 ページを確認する。
	for i := 1; i <= 205; i++ {
		u := fmt.Sprintf("https://eagle.5ch.io/test/read.cgi/livejupiter/%d/", 1700010000+i)
		title := fmt.Sprintf("ページングスレ %03d", i)
		if _, err := srv.store.AddThread(ctx, "alice", u, title, "★", 1); err != nil {
			t.Fatalf("AddThread %d: %v", i, err)
		}
		raw := fmt.Sprintf("名<>sage<>2026/12/31 12:00:00 ID:p%d<> 一括検索ヒットワード <>%s\n", i, title)
		if err := cache.Put(ctx, u, encodeTestSJIS(t, raw), "", dat.SourceDat); err != nil {
			t.Fatalf("Put %d: %v", i, err)
		}
	}

	p1 := getSearchAs(t, srv, "alice", "/search?q="+url.QueryEscape("一括検索ヒットワード"))
	if p1.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d", p1.Code)
	}
	b1 := p1.Body.String()
	for _, want := range []string{
		"200 スレ以上ヒットしたから、お気に入り優先・新しい順に 200 スレまで出しとるで。言葉を足して絞ってや",
		"1 ページ目 / 全 10 ページ（200 スレ）",
		`href="/search?q=%E4%B8%80%E6%8B%AC%E6%A4%9C%E7%B4%A2%E3%83%92%E3%83%83%E3%83%88%E3%83%AF%E3%83%BC%E3%83%89&amp;page=2">次へ</a>`,
	} {
		if !strings.Contains(b1, want) {
			t.Errorf("page 1 missing %q", want)
		}
	}

	p10 := getSearchAs(t, srv, "alice", "/search?q="+url.QueryEscape("一括検索ヒットワード")+"&page=99")
	if p10.Code != http.StatusOK || !strings.Contains(p10.Body.String(), "10 ページ目 / 全 10 ページ（200 スレ）") {
		t.Fatalf("page clamp failed: %d", p10.Code)
	}

	// DAT キャッシュ有効時は / と /history に導線が出る。
	home := getSearchAs(t, srv, "alice", "/")
	if !strings.Contains(home.Body.String(), `href="/search">保存ログ検索やで</a>`) {
		t.Errorf("home page missing search link")
	}
	hist := getSearchAs(t, srv, "alice", "/history")
	if !strings.Contains(hist.Body.String(), `href="/search">保存ログ検索やん</a>`) {
		t.Errorf("history page missing search link")
	}

	// s.dat == nil 時は 503 でエラー表示＋導線非表示。
	srv.dat = nil
	dis := getSearchAs(t, srv, "alice", "/search")
	if dis.Code != http.StatusServiceUnavailable || !strings.Contains(dis.Body.String(), "このサーバーでは DAT キャッシュが無効やから検索できへんで") {
		t.Fatalf("disabled search = %d, %s", dis.Code, dis.Body.String())
	}
	homeOff := getSearchAs(t, srv, "alice", "/")
	if strings.Contains(homeOff.Body.String(), `href="/search"`) {
		t.Errorf("home page must hide search link when DAT cache is disabled")
	}
	histOff := getSearchAs(t, srv, "alice", "/history")
	if strings.Contains(histOff.Body.String(), `href="/search"`) {
		t.Errorf("history page must hide search link when DAT cache is disabled")
	}
}

func TestSearchCachedMenuBoardSetAllowsNon5chWithoutNetwork(t *testing.T) {
	srv, cache, _, _ := newSearchTestServer(t, nil)
	ctx := context.Background()

	non5chHist := "https://mercury.bbspink.com/test/read.cgi/erocg/1700000401/"
	_ = srv.store.RecordRead(ctx, "alice", non5chHist, "BBSPINK Hist")
	_ = cache.Put(ctx, non5chHist, encodeTestSJIS(t, "名<>sage<>2026/12/31 12:00:00 ID:z<> ピンク検証 <>BBSPINK Hist\n"), "", dat.SourceDat)

	rec := getSearchAs(t, srv, "alice", "/search?q="+url.QueryEscape("ピンク検証"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "BBSPINK Hist") {
		t.Fatalf("expected bbspink (5ch family) history thread to match, got %d %s", rec.Code, rec.Body.String())
	}

	// 非 5ch（未キャッシュメニュー）は外部 HTTP 取得せず除外される。
	otherHist := "https://example.bbs/test/read.cgi/board/1700000402/"
	_ = srv.store.RecordRead(ctx, "alice", otherHist, "Other BBS")
	_ = cache.Put(ctx, otherHist, encodeTestSJIS(t, "名<>sage<>2026/12/31 12:00:00 ID:z<> 外部検証 <>Other BBS\n"), "", dat.SourceDat)

	rec2 := getSearchAs(t, srv, "alice", "/search?q="+url.QueryEscape("外部検証"))
	if rec2.Code != http.StatusOK || strings.Contains(rec2.Body.String(), "Other BBS") {
		t.Fatalf("expected uncached non-5ch history thread excluded with zero HTTP, got %d %s", rec2.Code, rec2.Body.String())
	}
}
