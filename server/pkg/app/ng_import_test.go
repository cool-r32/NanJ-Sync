package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func postNGImport(t *testing.T, srv *Server, sessionUser, defaultKind, lines string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{}
	if defaultKind != "" {
		form.Set("default_kind", defaultKind)
	}
	form.Set("lines", lines)
	req := httptest.NewRequest(http.MethodPost, "/settings/ng/import", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachSessionFor(t, srv, req, sessionUser)
	rec := httptest.NewRecorder()
	srv.handleNGImport(rec, req)
	return rec
}

func TestNGImportAppliesToViewerAndRoundTrips(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "admin", Password: "adminpass", DailyLimit: 30}, st)
	ctx := context.Background()

	// DB ユーザーにも取り込めること・マルチユーザー分離も合わせて確認。
	if err := st.CreateUser(ctx, "alice", "StrongPass!234", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}

	raw := strings.Join([]string{
		"# コメントは無視",
		"word:スパム宣伝",
		"ID:ngid9999",
		"ネーム：荒らしマン",
		"(ﾜｯﾁｮｲW 1234-abcd)",
		"https://spam.example/path",
		"#ハッシュタグ",
	}, "\n")
	rec := postNGImport(t, srv, "admin", "word", raw)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("clean import status = %d, want 303; body=%s", rec.Code, rec.Body.String())
	}
	loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
	if !strings.Contains(loc, "NGルールを 6 件取り込んだで") {
		t.Fatalf("unexpected flash Location: %q", loc)
	}

	// alice には影響しない。
	if aliceRules, err := st.ListNGRules(ctx, "alice"); err != nil || len(aliceRules) != 0 {
		t.Fatalf("alice rules = %+v, err=%v; want empty", aliceRules, err)
	}

	// スレ表示で実際に 4 種すべてあぼーんされる。
	srv.dat = stubDatFetcher{result: &dat.Result{
		Thread: &dat.Thread{Title: "ng import viewer", Posts: []dat.Post{
			{Number: 1, Name: "名無しさん", Date: "2027/01/01(金) 00:00:01 ID:okid0001", Body: "普通のレスやで"},
			{Number: 2, Name: "名無しさん", Date: "2027/01/01(金) 00:00:02 ID:okid0002", Body: "スパム宣伝や"},
			{Number: 3, Name: "名無しさん", Date: "2027/01/01(金) 00:00:03 ID:ngid9999", Body: "IDで隠れる"},
			{Number: 4, Name: "荒らしマン◆trip", Date: "2027/01/01(金) 00:00:04 ID:okid0004", Body: "ネームで隠れる"},
			{Number: 5, Name: "名無しさん", Date: "2027/01/01(金) 00:00:05 ﾜｯﾁｮｲW 1234-abcd", Body: "ワッチョイで隠れる"},
			{Number: 6, Name: "名無しさん", Date: "2027/01/01(金) 00:00:06 ID:okid0006", Body: "https://spam.example/path"},
			{Number: 7, Name: "名無しさん", Date: "2027/01/01(金) 00:00:07 ID:okid0007", Body: "#ハッシュタグ の話"},
		}},
		Source: dat.SourceDat,
	}}
	if _, err := st.AddThread(ctx, "admin", viewerThreadURL, "ng import viewer", "★", 7); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	vreq := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	attachSessionFor(t, srv, vreq, "admin")
	vrec := httptest.NewRecorder()
	srv.handleThreadView(vrec, vreq)
	if vrec.Code != http.StatusOK {
		t.Fatalf("viewer status = %d, want 200", vrec.Code)
	}
	if !strings.Contains(vrec.Body.String(), "6件あぼーんしたで") {
		t.Fatalf("expected 6 abooned posts in viewer")
	}

	// エクスポート応答ヘッダと別ユーザーへの完全往復一致。
	ereq := httptest.NewRequest(http.MethodGet, "/settings/ng/export", nil)
	attachSessionFor(t, srv, ereq, "admin")
	erec := httptest.NewRecorder()
	srv.handleNGExport(erec, ereq)
	if erec.Code != http.StatusOK {
		t.Fatalf("export status = %d, want 200", erec.Code)
	}
	if ct := erec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("export Content-Type = %q", ct)
	}
	if nosniff := erec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("export X-Content-Type-Options = %q", nosniff)
	}
	if cc := erec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("export Cache-Control = %q", cc)
	}
	if cd := erec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment;") {
		t.Errorf("export Content-Disposition = %q", cd)
	}

	// 往復再現（default_kind=id でも全行プレフィックス付きなので元通り入る）。
	exported := erec.Body.String()
	roundRec := postNGImport(t, srv, "alice", "id", exported)
	if roundRec.Code != http.StatusSeeOther {
		t.Fatalf("round-trip import status = %d, want 303", roundRec.Code)
	}
	adminRules, _ := st.ListNGRules(ctx, "admin")
	aliceRules, _ := st.ListNGRules(ctx, "alice")
	if store.FormatNGRulesText(aliceRules) != store.FormatNGRulesText(adminRules) {
		t.Fatalf("round-trip mismatch:\nalice:\n%s\nadmin:\n%s", store.FormatNGRulesText(aliceRules), store.FormatNGRulesText(adminRules))
	}
}

func TestNGImportPartialReportCapAndXSS(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "admin", Password: "adminpass", DailyLimit: 30}, st)
	ctx := context.Background()

	// 198 件事前登録。
	for i := 0; i < store.MaxNGRules-2; i++ {
		if err := st.AddNGRule(ctx, "admin", store.NGRuleKindWord, fmt.Sprintf("seed-%03d", i)); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	raw := strings.Join([]string{
		"seed-000",
		"new-<script>alert(1)</script>",
		"regex:bad.*",
		"id:ab cd",
		"name:名無しさん◆trip",
		"watchoi:あいう",
		"new-second",
		"new-over-limit",
	}, "\n")
	rec := postNGImport(t, srv, "admin", "word", raw)
	if rec.Code != http.StatusOK {
		t.Fatalf("partial import status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="ng-rules"`,
		`id="ng-bulk-box"`,
		` open>`,
		`id="ng-import-report"`,
		`追加 2 件 ／ 登録済み・重複 1 件 ／ 上限（200件）超過で未追加 1 件 ／ スキップ（不正行） 4 件`,
		`上限の 200 件に達したから`,
		`3行目`,
		`4行目`,
		`5行目`,
		`6行目`,
		`200 / 200 件`,
		`id="copy-ng-export"`,
		`id="ng-export-text"`,
		`href="/settings/ng/export"`,
		`選択したから長押しでコピーしてや`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("partial report missing %q", want)
		}
	}
	// XSS エスケープ: 生 <script> がそのまま HTML に出ない。
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Fatal("unescaped script tag leaked in settings HTML")
	}
	// 入力欄に残るのは未追加行のみ（正常追加済みの new-second は含まない）。
	taStart := strings.Index(body, `id="ng-import-lines"`)
	if taStart < 0 {
		t.Fatal("textarea ng-import-lines missing")
	}
	taEnd := strings.Index(body[taStart:], `</textarea>`)
	taChunk := body[taStart : taStart+taEnd]
	if strings.Contains(taChunk, "new-second") || strings.Contains(taChunk, "seed-000") {
		t.Errorf("already added/duplicate lines should not remain in textarea: %s", taChunk)
	}
	if !strings.Contains(taChunk, "new-over-limit") || !strings.Contains(taChunk, "regex:bad.*") {
		t.Errorf("unadded lines should remain in textarea: %s", taChunk)
	}
	// #ng-import-report は 8 秒自動消去 (#settings-message) の対象ではない。
	if strings.Contains(body, `getElementById('ng-import-report')`) {
		t.Error("ng-import-report must not auto-dismiss")
	}

	// 有効行 0 件・空入力・不正 default_kind・1001行超・64KiB超は 400。
	if r := postNGImport(t, srv, "admin", "word", "regex:only-bad"); r.Code != http.StatusBadRequest {
		t.Errorf("all invalid status = %d, want 400", r.Code)
	}
	if r := postNGImport(t, srv, "admin", "word", "   \n# comment\n"); r.Code != http.StatusBadRequest {
		t.Errorf("empty/comment only status = %d, want 400", r.Code)
	}
	if r := postNGImport(t, srv, "admin", "bogus", "ok"); r.Code != http.StatusBadRequest {
		t.Errorf("bad default_kind status = %d, want 400", r.Code)
	}
	if r := postNGImport(t, srv, "admin", "word", strings.Repeat("x\n", store.MaxNGImportLines)+"extra"); r.Code != http.StatusBadRequest {
		t.Errorf("1001 lines status = %d, want 400", r.Code)
	}
	// 不正行が 21 件以上の場合は 20 件で打ち切り、残件数「ほか M 件」を表示する。
	var manyBad []string
	for i := 0; i < 23; i++ {
		manyBad = append(manyBad, fmt.Sprintf("regex:bad-%d", i))
	}
	if r := postNGImport(t, srv, "admin", "word", strings.Join(manyBad, "\n")); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "ほか 3 件スキップしたで") {
		t.Errorf("23 invalid lines: code=%d want 400 + overflow note", r.Code)
	}
	// 上限到達後の既存重複のみの取り込みは 303 で重複報告。
	dupOnly := postNGImport(t, srv, "admin", "word", "seed-000\n")
	if dupOnly.Code != http.StatusSeeOther {
		t.Errorf("dup-only at cap status = %d, want 303", dupOnly.Code)
	}
	// 本番経路 (srv.handler() / csrfProtect 経由) でも >64 KiB が 400 で止まり、
	// クエリ文字列 ?lines= は無視される。
	h := srv.handler()
	bigForm := url.Values{"csrf": {"search-csrf"}, "default_kind": {"word"}, "lines": {strings.Repeat("a", 70<<10)}}
	bigReq := httptest.NewRequest(http.MethodPost, "/settings/ng/import", strings.NewReader(bigForm.Encode()))
	bigReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachSessionFor(t, srv, bigReq, "admin")
	bigRec := httptest.NewRecorder()
	h.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusBadRequest || !strings.Contains(bigRec.Body.String(), "64 KiB") {
		t.Errorf("handler >64KiB body status = %d, want 400 with 64 KiB notice", bigRec.Code)
	}
	qForm := url.Values{"csrf": {"search-csrf"}, "default_kind": {"word"}}
	qReq := httptest.NewRequest(http.MethodPost, "/settings/ng/import?lines=from-query", strings.NewReader(qForm.Encode()))
	qReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachSessionFor(t, srv, qReq, "admin")
	qRec := httptest.NewRecorder()
	h.ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusBadRequest {
		t.Errorf("query-only lines status = %d, want 400", qRec.Code)
	}
}

func TestNGImportCSRFAuthSnapshotsAndUserCleanup(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "admin", Password: "adminpass", DailyLimit: 30}, st)
	ctx := context.Background()

	if err := st.CreateUser(ctx, "bob", "StrongPass!234", false); err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}
	if err := st.SetUserEmail(ctx, "bob", "bob@example.com"); err != nil {
		t.Fatalf("SetUserEmail: %v", err)
	}

	// CSRF 無し POST はミドルウェア経由で 403。
	h := srv.handler()
	req := httptest.NewRequest(http.MethodPost, "/settings/ng/import", strings.NewReader("default_kind=word&lines=foo"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachSessionFor(t, srv, req, "bob")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, want 403", rec.Code)
	}

	// 未認証 GET export は 303 /login。
	ureq := httptest.NewRequest(http.MethodGet, "/settings/ng/export", nil)
	urec := httptest.NewRecorder()
	h.ServeHTTP(urec, ureq)
	if urec.Code != http.StatusSeeOther && urec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth export status = %d", urec.Code)
	}

	// メソッド不正。
	greq := httptest.NewRequest(http.MethodGet, "/settings/ng/import", nil)
	attachSessionFor(t, srv, greq, "bob")
	grec := httptest.NewRecorder()
	srv.handleNGImport(grec, greq)
	if grec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET import status = %d, want 405", grec.Code)
	}
	preq := httptest.NewRequest(http.MethodPost, "/settings/ng/export", nil)
	attachSessionFor(t, srv, preq, "bob")
	prec := httptest.NewRecorder()
	srv.handleNGExport(prec, preq)
	if prec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST export status = %d, want 405", prec.Code)
	}

	// 空状態の GET /settings/ng/export は 200 空ボディ。
	ereqEmpty := httptest.NewRequest(http.MethodGet, "/settings/ng/export", nil)
	attachSessionFor(t, srv, ereqEmpty, "bob")
	erecEmpty := httptest.NewRecorder()
	srv.handleNGExport(erecEmpty, ereqEmpty)
	if erecEmpty.Code != http.StatusOK || erecEmpty.Body.String() != "" {
		t.Fatalf("empty export = %d %q, want 200 empty", erecEmpty.Code, erecEmpty.Body.String())
	}

	// 同期スナップショット復元前後でインポート済み NG ルールは変化しない。
	if _, err := st.AddThread(ctx, "bob", viewerThreadURL, "t1", "★", 10); err != nil {
		t.Fatalf("AddThread bob: %v", err)
	}
	syncReq := syncxml.Request{
		SyncNumber: 1,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: viewerThreadURL, Title: "t1", Read: 1, Now: 1, Count: 20},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "bob", syncReq, 30); err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	if r := postNGImport(t, srv, "bob", "word", "keep-after-restore\nid:keepid"); r.Code != http.StatusSeeOther {
		t.Fatalf("bob import status = %d, want 303", r.Code)
	}
	snaps, err := st.ListSyncSnapshots(ctx, "bob")
	if err != nil || len(snaps) == 0 {
		t.Fatalf("ListSyncSnapshots = %+v, err=%v", snaps, err)
	}
	if _, err := st.RestoreSyncSnapshot(ctx, "bob", snaps[0].ID); err != nil {
		t.Fatalf("RestoreSyncSnapshot: %v", err)
	}
	afterRestore, _ := st.ListNGRules(ctx, "bob")
	if len(afterRestore) != 2 {
		t.Fatalf("NG rules reverted after snapshot restore: %+v", afterRestore)
	}

	// DeleteUser でインポート済み NG ルールが削除される。
	if err := st.DeleteUser(ctx, "bob"); err != nil {
		t.Fatalf("DeleteUser bob: %v", err)
	}
	if left, _ := st.ListNGRules(ctx, "bob"); len(left) != 0 {
		t.Fatalf("bob rules after DeleteUser = %+v, want empty", left)
	}

	// WithdrawUser でもインポート済み NG ルールが削除される。
	if err := st.CreateUser(ctx, "carol", "StrongPass!234", false); err != nil {
		t.Fatalf("CreateUser carol: %v", err)
	}
	if err := st.SetUserEmail(ctx, "carol", "carol@example.com"); err != nil {
		t.Fatalf("SetUserEmail carol: %v", err)
	}
	if r := postNGImport(t, srv, "carol", "word", "carol-ng"); r.Code != http.StatusSeeOther {
		t.Fatalf("carol import status = %d, want 303", r.Code)
	}
	_, tokID, err := st.IssueWithdrawToken(ctx, "carol", "carol@example.com")
	if err != nil {
		t.Fatalf("IssueWithdrawToken: %v", err)
	}
	if err := st.WithdrawUser(ctx, tokID, "carol"); err != nil {
		t.Fatalf("WithdrawUser: %v", err)
	}
	if left, _ := st.ListNGRules(ctx, "carol"); len(left) != 0 {
		t.Fatalf("carol rules after WithdrawUser = %+v, want empty", left)
	}
}
