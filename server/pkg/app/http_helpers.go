package app

import (
	"encoding/json"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// stripMessageQueryJS は表示直後に URL クエリから message だけを取り除く
// 共通スクリプト。他のクエリ（unread・from・boardurl・url・view・error 等）と
// ハッシュ（#resN）はそのまま残し、再読み込み時に一時メッセージが再表示されるのを防ぐ。
const stripMessageQueryJS = `(() => {
          if (!window.history || !window.history.replaceState) { return; }
          try {
            const u = new URL(window.location.href);
            if (!u.searchParams.has('message')) { return; }
            u.searchParams.delete('message');
            const qs = u.searchParams.toString();
            window.history.replaceState(window.history.state, '', u.pathname + (qs ? '?' + qs : '') + u.hash);
          } catch (e) {}
        })();`

// autoDismissNoticeJS は一時的なお知らせ要素を 8 秒後にフェードアウトさせて
// DOM から取り除く共通インラインスクリプトを組み立てる。
func autoDismissNoticeJS(ids ...string) string {
	var b strings.Builder
	b.WriteString("(() => {\n      ")
	b.WriteString(stripMessageQueryJS)
	b.WriteString(`
      const dismiss = (el) => {
        if (!el) { return; }
        if (el._dismissTimer) { clearTimeout(el._dismissTimer); }
        if (el._removeTimer) { clearTimeout(el._removeTimer); }
        el._dismissTimer = setTimeout(() => {
          el.style.transition = 'opacity 0.5s';
          el.style.opacity = '0';
          el._removeTimer = setTimeout(() => el.remove(), 500);
        }, 8000);
      };`)
	for _, id := range ids {
		b.WriteString("\n      dismiss(document.getElementById('")
		b.WriteString(id)
		b.WriteString("'));")
	}
	b.WriteString("\n    })();")
	return b.String()
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func renderHTML(w http.ResponseWriter, status int, noStore bool, tmpl *template.Template, data any, errLabel string) {
	if noStore {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status != 0 && status != http.StatusOK {
		w.WriteHeader(status)
	}
	if err := tmpl.Execute(w, data); err != nil {
		log.Printf("%s: %v", errLabel, err)
	}
}

func redirectWithFlash(w http.ResponseWriter, r *http.Request, basePath, key, message string) {
	sep := "?"
	if strings.Contains(basePath, "?") {
		sep = "&"
	}
	target := basePath + sep + key + "=" + url.QueryEscape(message)
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// forbiddenHostPrefix は取得拒否（403）メッセージ先頭に付ける主語を返す。
// URL または fallbackHost からホスト名を取得できれば小文字化して「<host> に」を返し、
// 取得できない場合は「サーバー側に」を返す。
func forbiddenHostPrefix(rawURL, fallbackHost string) string {
	host := ""
	if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
		if parsed, err := url.Parse(trimmed); err == nil {
			host = strings.TrimSpace(parsed.Hostname())
		}
	}
	if host == "" {
		fb := strings.TrimSpace(fallbackHost)
		if h, _, err := net.SplitHostPort(fb); err == nil && h != "" {
			host = strings.TrimSpace(h)
		} else {
			host = fb
		}
	}
	if host == "" {
		return "サーバー側に"
	}
	return strings.ToLower(host) + " に"
}
