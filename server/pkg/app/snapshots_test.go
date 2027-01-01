package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

type goldenExpect struct {
	step   string
	sha256 string
	body   string
}

func runSyncGoldenCase(t *testing.T, path string, expects []goldenExpect) {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{
		User:       "user",
		Password:   "pass",
		DailyLimit: 30,
	}, st)
	ctx := context.Background()

	check := func(idx int, body string) {
		t.Helper()
		exp := expects[idx]
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleSync(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s step %s: status = %d, want 200; body=%s", path, exp.step, rec.Code, rec.Body.String())
		}
		got := rec.Body.Bytes()
		sum := sha256.Sum256(got)
		gotSHA := hex.EncodeToString(sum[:])
		if !bytes.Equal(got, []byte(exp.body)) || gotSHA != exp.sha256 {
			t.Fatalf("%s step %s golden XML mismatch\ngot sha=%s want sha=%s\ngot:\n%s\nwant:\n%s",
				path, exp.step, gotSHA, exp.sha256, string(got), exp.body)
		}
	}

	check(0, `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="0" client_id="424242" sync_rl="post" client_name="2chMate" client_version="0.8.10.252" os="Android 15">
  <entities>
    <th id="1" url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="1" now="2" count="3" rt="1700000000" pt="0"/>
    <th id="2" url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6"/>
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★" id_list="1"/>
    <dir name="★★" id_list="2"/>
  </thread_group>
  <thread_group category="label" struct="default">
    <dir name="ラベル1" id_list="1"/>
  </thread_group>
</sync2ch_request>`)

	check(1, `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="1" client_id="424242" sync_rl="post" client_name="2chMate" client_version="0.8.10.252" os="Android 15">
  <entities/>
  <thread_group category="favorite" struct="default"/>
</sync2ch_request>`)

	check(2, `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="2" client_id="424242" sync_rl="post" client_name="2chMate" client_version="0.8.10.252" os="Android 15">
  <entities>
    <th id="1" url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="5" now="5" count="10"/>
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★" id_list="1"/>
  </thread_group>
</sync2ch_request>`)

	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}
	if _, err := st.SetThreadStar(ctx, "user", "https://example.com/test/read.cgi/board/200/", 3); err != nil {
		t.Fatalf("SetThreadStar: %v", err)
	}
	if _, err := st.AddThread(ctx, "user", "https://example.com/test/read.cgi/board/300/", "スレ300", "★", 12); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	check(3, `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="3" client_id="424242" sync_rl="post" client_name="2chMate" client_version="0.8.10.252" os="Android 15">
  <entities>
    <th id="1" url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6"/>
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★★" id_list="1"/>
  </thread_group>
</sync2ch_request>`)

	// 復元後の次回同期応答に余計な属性（snapshot_id 等）が混ざらないことも確認する。
	snaps, err := st.ListSyncSnapshots(ctx, "user")
	if err != nil || len(snaps) == 0 {
		t.Fatalf("ListSyncSnapshots: len=%d err=%v", len(snaps), err)
	}
	if _, err := st.RestoreSyncSnapshot(ctx, "user", snaps[len(snaps)-1].ID); err != nil {
		t.Fatalf("RestoreSyncSnapshot: %v", err)
	}
	postReq := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="6" client_id="424242" sync_rl="post" client_name="2chMate" client_version="0.8.10.252" os="Android 15">
  <entities/>
  <thread_group category="favorite" struct="default"/>
</sync2ch_request>`))
	postReq.Header.Set("Authorization", basicAuth("user", "pass"))
	postRec := httptest.NewRecorder()
	srv.handleSync(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("%s post-restore status = %d, want 200", path, postRec.Code)
	}
	postBody := postRec.Body.String()
	if strings.Contains(postBody, "snapshot") || strings.Contains(postBody, "server_added") {
		t.Fatalf("%s post-restore response leaked internal attribute:\n%s", path, postBody)
	}
	if !strings.Contains(postBody, "https://example.com/test/read.cgi/board/100/") ||
		!strings.Contains(postBody, "https://example.com/test/read.cgi/board/200/") {
		t.Fatalf("%s post-restore response missing restored threads:\n%s", path, postBody)
	}
}

// 実装前に記録した /api/sync・/api/sync3 の応答 XML とバイト単位で完全一致することを確認する。
func TestSyncGoldenXMLByteIdentical(t *testing.T) {
	syncExpects := []goldenExpect{
		{
			step:   "A",
			sha256: "70d958caa8ec5d44f09f0581e59572b93d9542034e12df0a417077e2100588ab",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response sync_number="1">
  <thread_group category="favorite">
    <dir name="★">
      <thread url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="1" now="2" count="3" s="a" />
    </dir>
    <dir name="★★">
      <thread url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="a" />
    </dir>
  </thread_group>
</sync2ch_response>`,
		},
		{
			step:   "B",
			sha256: "4c0932df29b61923cf066c0ed3b7b097fd1fd0529d8364cbf9a6ebd673299ab5",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response sync_number="2">
  <thread_group category="favorite">
    <dir name="★">
      <thread url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="1" now="2" count="3" s="a" />
    </dir>
    <dir name="★★">
      <thread url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="a" />
    </dir>
  </thread_group>
</sync2ch_response>`,
		},
		{
			step:   "C",
			sha256: "10732a9709856fe362d2203d055fc3231b20359da39e88724e483479f2cea31d",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response sync_number="3">
  <thread_group category="favorite">
    <dir name="★">
      <thread url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="5" now="5" count="10" s="a" />
    </dir>
    <dir name="★★">
      <thread url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="a" />
    </dir>
  </thread_group>
</sync2ch_response>`,
		},
		{
			step:   "D",
			sha256: "975ad30b32f78bff3a6f2f06a8c8e9eb0a38e17f34814cb774d1ae59e3a8efdd",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response sync_number="6">
  <thread_group category="favorite">
    <dir name="★">
      <thread url="https://example.com/test/read.cgi/board/300/" title="スレ300" read="0" now="0" count="12" s="a" />
    </dir>
    <dir name="★★★">
      <thread url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="u" />
    </dir>
  </thread_group>
</sync2ch_response>`,
		},
	}

	sync3Expects := []goldenExpect{
		{
			step:   "A",
			sha256: "da970f129ad7df113cbb13384df2ce4011bf5f6eaacc1b929259b43173ab0f62",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response result="ok" client_id="424242" sync_number="1" remain="29">
  <entities>
    <th id="0" url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="1" now="2" count="3" s="a" />
    <th id="1" url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="a" />
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★">
      <th id="0" />
    </dir>
    <dir name="★★">
      <th id="1" />
    </dir>
  </thread_group>
</sync2ch_response>`,
		},
		{
			step:   "B",
			sha256: "ca1568bdd9af3d8e3bec4b92adb1cb8945fec3faad1393ad92c3f7cc5ffafaaf",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response result="ok" client_id="424242" sync_number="2" remain="28">
  <entities>
    <th id="0" url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="1" now="2" count="3" s="a" />
    <th id="1" url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="a" />
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★">
      <th id="0" />
    </dir>
    <dir name="★★">
      <th id="1" />
    </dir>
  </thread_group>
</sync2ch_response>`,
		},
		{
			step:   "C",
			sha256: "53b62eded39782252cea11e7d6896355040b68915d9a5b922ef243cf7b3c6d4d",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response result="ok" client_id="424242" sync_number="3" remain="27">
  <entities>
    <th id="0" url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="5" now="5" count="10" s="a" />
    <th id="1" url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="a" />
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★">
      <th id="0" />
    </dir>
    <dir name="★★">
      <th id="1" />
    </dir>
  </thread_group>
</sync2ch_response>`,
		},
		{
			step:   "D",
			sha256: "a4316bd2fcb6c36fdc19f33dc4c20138c20340d53db70c4ba20a1a7e23fd3597",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response result="ok" client_id="424242" sync_number="6" remain="26">
  <entities>
    <th id="0" url="https://example.com/test/read.cgi/board/300/" title="スレ300" read="0" now="0" count="12" s="a" />
    <th id="1" url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="u" />
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★">
      <th id="0" />
    </dir>
    <dir name="★★★">
      <th id="1" />
    </dir>
  </thread_group>
</sync2ch_response>`,
		},
	}

	t.Run("/api/sync", func(t *testing.T) {
		runSyncGoldenCase(t, "/api/sync", syncExpects)
	})
	t.Run("/api/sync3", func(t *testing.T) {
		runSyncGoldenCase(t, "/api/sync3", sync3Expects)
	})
}

func TestSnapshotsPageAndRestoreFlow(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()
	ctx := context.Background()

	// 設定画面に導線が出る（管理者・一般ユーザーとも）。
	for _, cred := range [][2]string{{"bob", "bob-pass"}, {"alice", "alice-pass"}} {
		req := usersAuthedRequest(t, srv, http.MethodGet, "/settings", cred[0], cred[1], nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s GET /settings = %d, want 200", cred[0], rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `href="/settings/snapshots">スナップショットを見るで →</a>`) {
			t.Errorf("%s /settings missing snapshot link", cred[0])
		}
	}

	// 空表示。
	emptyReq := usersAuthedRequest(t, srv, http.MethodGet, "/settings/snapshots", "alice", "alice-pass", nil)
	emptyRec := httptest.NewRecorder()
	h.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusOK {
		t.Fatalf("GET /settings/snapshots = %d, want 200", emptyRec.Code)
	}
	if !strings.Contains(emptyRec.Body.String(), `<div class="empty">まだスナップショットはあらへんわ</div>`) {
		t.Fatalf("missing empty state message")
	}

	// alice に 2 回同期して 1 件スナップショット生成 → 3 回目で変更させる。
	syncPost := func(user, pass, xmlBody string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader(xmlBody))
		req.Header.Set("Authorization", basicAuth(user, pass))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("sync %s: status=%d body=%s", user, rec.Code, rec.Body.String())
		}
	}
	syncPost("alice", "alice-pass", `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="0" client_id="1" client_name="2chMate" client_version="0.8.10.252" os="Android 15">
  <entities>
    <th id="1" url="https://example.com/t/1/" title="元のスレ1" read="1" now="1" count="5"/>
  </entities>
  <thread_group category="favorite" struct="default"><dir name="★" id_list="1"/></thread_group>
</sync2ch_request>`)
	syncPost("alice", "alice-pass", `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="1" client_id="1" client_name="2chMate" client_version="0.8.10.252" os="Android 15">
  <entities>
    <th id="1" url="https://example.com/t/2/" title="新しいスレ2" read="2" now="2" count="9"/>
  </entities>
  <thread_group category="favorite" struct="default"><dir name="★★★" id_list="1"/></thread_group>
</sync2ch_request>`)

	snaps, err := srv.store.ListSyncSnapshots(ctx, "alice")
	if err != nil || len(snaps) != 1 {
		t.Fatalf("alice snaps = %d (err=%v)", len(snaps), err)
	}
	targetID := strconv.FormatInt(snaps[0].ID, 10)

	// 一覧画面にクライアント情報・件数・サイズ・確認チェックボックスが出る。
	listReq := usersAuthedRequest(t, srv, http.MethodGet, "/settings/snapshots", "alice", "alice-pass", nil)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	listBody := listRec.Body.String()
	for _, want := range []string{
		"同期スナップショットやで",
		"同期前",
		"同期 #2 の直前",
		"2chMate 0.8.10.252 (Android 15)",
		"1 スレ ／ ゴミ箱 0 件",
		`name="confirm" value="1" required`,
		"この時点の状態へ戻すで",
		"復元するで",
	} {
		if !strings.Contains(listBody, want) {
			t.Errorf("GET /settings/snapshots missing %q", want)
		}
	}

	// CSRF 無し POST → 403。
	noCSRF := httptest.NewRequest(http.MethodPost, "/settings/snapshots/restore", strings.NewReader(url.Values{"id": {targetID}, "confirm": {"1"}}.Encode()))
	noCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRF.AddCookie(loginSessionCookie(t, srv, "alice", "alice-pass"))
	noCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(noCSRFRec, noCSRF)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("restore without CSRF = %d, want 403", noCSRFRec.Code)
	}

	// 同意チェック無し POST → 400。
	csrfPost := func(user, pass string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		const tok = "test-csrf-token"
		form.Set("csrf", tok)
		req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/snapshots/restore", user, pass, form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: tok})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	noConfirmRec := csrfPost("alice", "alice-pass", url.Values{
		"id": {targetID},
	})
	if noConfirmRec.Code != http.StatusBadRequest {
		t.Fatalf("restore without confirm = %d, want 400", noConfirmRec.Code)
	}
	if !strings.Contains(noConfirmRec.Body.String(), "確認チェックを入れてや") {
		t.Errorf("missing confirm validation message")
	}

	// 他ユーザー (bob) のスナップショット復元試行 → 404。
	crossRec := csrfPost("bob", "bob-pass", url.Values{
		"id":      {targetID},
		"confirm": {"1"},
	})
	if crossRec.Code != http.StatusNotFound {
		t.Fatalf("cross-user restore = %d, want 404", crossRec.Code)
	}

	// 正常復元 → 303 + before_restore 生成。
	okRec := csrfPost("alice", "alice-pass", url.Values{
		"id":      {targetID},
		"confirm": {"1"},
	})
	if okRec.Code != http.StatusSeeOther {
		t.Fatalf("valid restore = %d, want 303; body=%s", okRec.Code, okRec.Body.String())
	}
	loc, _ := url.QueryUnescape(okRec.Header().Get("Location"))
	if !strings.Contains(loc, "/settings/snapshots?message=スナップショットから復元したで。") {
		t.Fatalf("unexpected redirect location: %q", loc)
	}

	threads, err := srv.store.ListThreads(ctx, "alice")
	if err != nil || len(threads) != 1 || threads[0].URL != "https://example.com/t/1/" {
		t.Fatalf("threads after restore = %+v (err=%v)", threads, err)
	}

	// 一覧画面に「復元前」バッジが並ぶこと。
	afterReq := usersAuthedRequest(t, srv, http.MethodGet, "/settings/snapshots", "alice", "alice-pass", nil)
	afterRec := httptest.NewRecorder()
	h.ServeHTTP(afterRec, afterReq)
	if !strings.Contains(afterRec.Body.String(), `<span class="badge">復元前</span>`) {
		t.Errorf("snapshots page missing 復元前 badge after restore")
	}
}
