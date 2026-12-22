package app

import (
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

func TestViewerAnchorPopupMarkupAndScript(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+postableThreadURL)
	for _, want := range []string{
		`id="anchor-popup"`,
		`id="anchor-popup-num"`,
		`id="anchor-popup-jump"`,
		`id="anchor-popup-close"`,
		`id="anchor-popup-body"`,
		`そのレスへ移動`,
		`removeAttribute('id')`,
		`removeAttribute('data-full')`,
		`.aboon-content`,
		`aria-disabled`,
		`event.key === 'Escape'`,
		`document.getElementById('reply-popup')`,
		`document.getElementById('anchor-popup')`,
		`closest('#anchor-popup-body')`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("viewer missing anchor popup marker %q", want)
		}
	}

	idx := strings.Index(body, ".anchor-popup {")
	if idx < 0 {
		t.Fatal("missing .anchor-popup CSS rule")
	}
	rule := body[idx:]
	rule = rule[:strings.Index(rule, "}")]
	for _, want := range []string{"max-width: calc(100vw - 16px)", "position: fixed", "border-radius: 0"} {
		if !strings.Contains(rule, want) {
			t.Errorf("anchor popup CSS rule missing %q: %s", want, rule)
		}
	}
}

func TestViewerAnchorPopupWorksInNormalAndTreeViews(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	for _, path := range []string{
		"/thread?url=" + postableThreadURL,
		"/thread?url=" + postableThreadURL + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		if !strings.Contains(body, `id="anchor-popup"`) {
			t.Errorf("%s: missing anchor popup", path)
		}
		if !strings.Contains(body, `<a href="#res1">&gt;&gt;1</a>`) {
			t.Errorf("%s: body anchor link should remain #resN for fallback", path)
		}
		if strings.Count(body, `id="res1"`) != 1 {
			t.Errorf("%s: id=\"res1\" must remain unique, got %d", path, strings.Count(body, `id="res1"`))
		}
	}
}

func TestViewerAnchorPopupHaiThemeNoTeal(t *testing.T) {
	for _, want := range []string{
		`html[data-theme="hai"] .anchor-popup-bar a { color: #000000; background: #888888; }`,
		`html[data-theme="hai"] .anchor-popup-bar a:active { background: #888888; }`,
		`.anchor-popup-bar a { border-radius: 0; }`,
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("themeStyleHTML missing %q", want)
		}
	}
}
