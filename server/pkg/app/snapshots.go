package app

import (
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/store"
)

type snapshotRowView struct {
	ID          int64
	CreatedAt   string
	ReasonLabel string
	SyncLabel   string
	ClientLabel string
	Summary     string
}

type snapshotsPageData struct {
	Message    string
	Error      string
	Rows       []snapshotRowView
	TabBar     template.HTML
	AppHeader  template.HTML
	FontStyle  template.HTML
	ForkCredit template.HTML
	Theme      string
	CSRFToken  string
}

//go:embed templates/snapshots.html
var rawSnapshotsPageTmpl string

var snapshotsPageTmpl = template.Must(template.New("snapshots-page").Parse(buildSnapshotsPageTemplate()))

func buildSnapshotsPageTemplate() string {
	tmpl := normalizeLF(rawSnapshotsPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
	return replaceOnceOrPanic(tmpl, "/*__NOTICE_JS__*/", autoDismissNoticeJS("snapshots-message"))
}

func formatSnapshotBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	}
	return fmt.Sprintf("%.2f MB", float64(n)/(1<<20))
}

func formatSnapshotClient(name, version, osName string) string {
	parts := make([]string, 0, 2)
	if n := strings.TrimSpace(name); n != "" {
		parts = append(parts, n)
	}
	if v := strings.TrimSpace(version); v != "" {
		parts = append(parts, v)
	}
	label := strings.Join(parts, " ")
	if o := strings.TrimSpace(osName); o != "" {
		if label != "" {
			label += " (" + o + ")"
		} else {
			label = o
		}
	}
	return label
}

func toSnapshotRowView(m store.SyncSnapshotMeta) snapshotRowView {
	created := time.Unix(0, m.CreatedNs).In(time.Local).Format("2006/01/02 15:04:05")
	reasonLabel := "同期前"
	syncLabel := fmt.Sprintf("同期 #%d の直前", m.SyncNumber)
	if m.Reason == store.SnapshotReasonBeforeRestore {
		reasonLabel = "復元前"
		syncLabel = fmt.Sprintf("復元前（同期 #%d）", m.SyncNumber)
	}
	summary := fmt.Sprintf("%d スレ ／ ゴミ箱 %d 件 ／ %s", m.ThreadCount, m.DeletedCount, formatSnapshotBytes(m.PayloadBytes))
	return snapshotRowView{
		ID:          m.ID,
		CreatedAt:   created,
		ReasonLabel: reasonLabel,
		SyncLabel:   syncLabel,
		ClientLabel: formatSnapshotClient(m.ClientName, m.ClientVersion, m.OS),
		Summary:     summary,
	}
}

func (s *Server) renderSnapshotsPage(w http.ResponseWriter, r *http.Request, status int, username, msg, errMsg string) {
	snaps, err := s.store.ListSyncSnapshots(r.Context(), username)
	if err != nil {
		log.Printf("スナップショット一覧取れんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	rows := make([]snapshotRowView, 0, len(snaps))
	for _, m := range snaps {
		rows = append(rows, toSnapshotRowView(m))
	}
	token := csrfTokenFromContext(r)
	if token == "" {
		var terr error
		token, terr = ensureCSRFToken(w, r)
		if terr != nil {
			log.Printf("CSRF トークン作れんかったわ: %v", terr)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
	}
	ctx := r.Context()
	renderHTML(w, status, true, snapshotsPageTmpl, snapshotsPageData{
		Message:    msg,
		Error:      errMsg,
		Rows:       rows,
		TabBar:     tabBarHTML(tabSettings, s.unreadTotal(ctx, username)),
		AppHeader:  s.appHeader(r),
		FontStyle:  s.fontStyle(ctx),
		ForkCredit: s.forkCredit(),
		Theme:      s.themeName(ctx),
		CSRFToken:  token,
	}, "スナップショット画面描けんかったわ")
}

// handleSnapshotsPage は同期・復元直前のお気に入り状態スナップショット一覧を描く (GET /settings/snapshots)。
func (s *Server) handleSnapshotsPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	s.renderSnapshotsPage(w, r, http.StatusOK, username, r.URL.Query().Get("message"), r.URL.Query().Get("error"))
}

// handleSnapshotRestore は同意チェック付きでスナップショットからお気に入り状態を復元する (POST /settings/snapshots/restore)。
func (s *Server) handleSnapshotRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderSnapshotsPage(w, r, http.StatusBadRequest, username, "", "スナップショットの復元に失敗したわ")
		return
	}
	if r.FormValue("confirm") != "1" {
		s.renderSnapshotsPage(w, r, http.StatusBadRequest, username, "", "確認チェックを入れてや")
		return
	}
	snapshotID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || snapshotID <= 0 {
		s.renderSnapshotsPage(w, r, http.StatusBadRequest, username, "", "そのスナップショットはあらへんで")
		return
	}

	if _, err := s.store.RestoreSyncSnapshot(r.Context(), username, snapshotID); err != nil {
		if errors.Is(err, store.ErrSnapshotNotFound) {
			s.renderSnapshotsPage(w, r, http.StatusNotFound, username, "", "そのスナップショットはあらへんで")
			return
		}
		log.Printf("スナップショット復元エラーや (ユーザー %s, id=%d): %v", username, snapshotID, err)
		s.renderSnapshotsPage(w, r, http.StatusInternalServerError, username, "", "スナップショットの復元に失敗したわ")
		return
	}

	redirectWithFlash(w, r, "/settings/snapshots", "message", "スナップショットから復元したで。次の同期で端末にも反映されるで")
}
