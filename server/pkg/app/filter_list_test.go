package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestListFilterSearchMarkupAndHeaderUnchanged(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

	reqSeed := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://egg.5ch.io/test/read.cgi/software/1700000001/", Title: `Go <script> スレ`, Read: 1, Now: 1, Count: 5},
			{ID: "2", URL: "https://egg.5ch.io/test/read.cgi/game/1700000002/", Title: "RPG 雑談", Read: 5, Now: 5, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2"}}},
	}
	if _, _, err := st.ReplaceSnapshot(context.Background(), "user", reqSeed, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}

	checkNoHeaderSearch := func(name, body string) {
		t.Helper()
		start := strings.Index(body, `<header class="app-header">`)
		end := strings.Index(body, `</header>`)
		if start < 0 || end <= start {
			t.Fatalf("%s: app-header not found", name)
		}
		headerHTML := body[start:end]
		if strings.Contains(headerHTML, `type="search"`) || strings.Contains(headerHTML, `filter-input`) {
			t.Errorf("%s: app-header must not contain search input", name)
		}
	}

	// スレ一覧（/）と未読（/?unread=1）。
	for _, tc := range []struct {
		name string
		path string
	}{
		{"admin", "/"},
		{"unread", "/?unread=1"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleAdminPage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.name, rec.Code)
		}
		body := rec.Body.String()
		checkNoHeaderSearch(tc.name, body)
		for _, want := range []string{
			`<label class="filter-label" for="thread-list-filter-input">絞るで:</label>`,
			`id="thread-list-filter-input"`,
			`id="thread-list-filter-clear"`,
			`id="thread-list-filter-count"`,
			`id="threads-filter-empty"`,
			`.list-filter input[type="search"]::placeholder`,
			`color: var(--muted);`,
			`opacity: 1;`,
			`data-board="software"`,
			`isComposing`,
			`compositionend`,
			`filterInput.value !== ''`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", tc.name, want)
			}
		}
		if strings.Contains(body, `data-title="Go <script>`) {
			t.Errorf("%s: thread title attribute was not escaped", tc.name)
		}
	}

	// グローバルな ::placeholder ルールを themeStyleHTML に入れない（既存入力欄の見た目を維持する）。
	if strings.Contains(themeStyleHTML, "::placeholder") {
		t.Errorf("themeStyleHTML must not define a global ::placeholder rule")
	}

	// 板一覧（/boards）。
	breq := httptest.NewRequest(http.MethodGet, "/boards", nil)
	attachDefaultSession(t, srv, breq)
	brec := httptest.NewRecorder()
	srv.handleBoardsPage(brec, breq)
	if brec.Code != http.StatusOK {
		t.Fatalf("boards: status = %d, want 200", brec.Code)
	}
	bbody := brec.Body.String()
	checkNoHeaderSearch("boards", bbody)
	for _, want := range []string{
		`<label class="filter-label" for="boards-filter-input">絞るで:</label>`,
		`id="boards-filter-input"`,
		`id="boards-filter-clear"`,
		`id="boards-filter-empty"`,
		`.list-filter input[type="search"]::placeholder { color: var(--muted); opacity: 1; }`,
		`data-board="software"`,
		`data-titles="Go &lt;script&gt; スレ"`,
		`data-board="game"`,
		`isComposing`,
		`compositionend`,
	} {
		if !strings.Contains(bbody, want) {
			t.Errorf("boards missing %q", want)
		}
	}
	if strings.Contains(bbody, `data-titles="Go <script>`) {
		t.Errorf("boards: data-titles attribute was not escaped")
	}
}

func TestListFilterContrastAcrossThemes(t *testing.T) {
	mutedRe := regexp.MustCompile(`--muted:\s*(#[0-9a-fA-F]{6});`)
	inputBgRe := regexp.MustCompile(`--input-bg:\s*(#[0-9a-fA-F]{6}|#[0-9a-fA-F]{3});`)
	pageRe := regexp.MustCompile(`--page:\s*(#[0-9a-fA-F]{6});`)

	expandHex := func(hex string) string {
		if len(hex) == 4 {
			return "#" + string([]byte{hex[1], hex[1], hex[2], hex[2], hex[3], hex[3]})
		}
		return hex
	}

	themes := []struct {
		name   string
		marker string
	}{
		{"light", ":root {"},
		{"dark", `html[data-theme="dark"] {`},
		{"hai", `html[data-theme="hai"] {`},
	}

	for _, tc := range themes {
		var line string
		for _, ln := range topbarRuleLines() {
			if strings.Contains(ln, tc.marker) && strings.Contains(ln, "--muted:") {
				line = ln
				break
			}
		}
		if line == "" {
			t.Fatalf("theme %s palette line not found", tc.name)
		}
		mm := mutedRe.FindStringSubmatch(line)
		im := inputBgRe.FindStringSubmatch(line)
		pm := pageRe.FindStringSubmatch(line)
		if mm == nil || im == nil || pm == nil {
			t.Fatalf("theme %s missing variables in %q", tc.name, line)
		}
		muted, inputBg, page := mm[1], expandHex(im[1]), pm[1]
		if ratio := contrastRatio(t, muted, inputBg); ratio < 4.5 {
			t.Errorf("theme %s placeholder contrast (--muted %s on --input-bg %s) = %.2f:1, want >= 4.5:1", tc.name, muted, inputBg, ratio)
		}
		if ratio := contrastRatio(t, muted, page); ratio < 4.5 {
			t.Errorf("theme %s label contrast (--muted %s on --page %s) = %.2f:1, want >= 4.5:1", tc.name, muted, page, ratio)
		}
	}
}
