package app

import (
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
)

// boardLinkInfo は、お気に入りリストがスレ行からそのスレの
// 板ページへリンクを描くのに要るもんや
type boardLinkInfo struct {
	From  string // スレ自身の URL や。板ページの ?from= として運ばれるで
	Board string
	Host  string
}

// boardLink は保存済みスレ URL の板リンクを導くやつや。URL が
// read.cgi の形をしとらんかったら nil や (板を導けんから、その
// 行にはリンクを描かへん)。したらばのスレも自分の板へリンク
// するで; その板ラベルはカテゴリと板 id の組や。JBBS の板が
// 指されるのはそのレベルやで
func boardLink(threadURL string) *boardLinkInfo {
	if loc, ok := dat.ParseShitarabaURL(threadURL); ok {
		return &boardLinkInfo{From: threadURL, Board: loc.Category + "/" + loc.Board, Host: loc.Host}
	}
	loc, ok := dat.ParseThreadURL(threadURL)
	if !ok {
		return nil
	}
	return &boardLinkInfo{From: threadURL, Board: loc.Board, Host: loc.Host}
}

// knownThreadForm は、URL が板機能の扱えるスレ形式のどれかを
// 返すやつや: 5ch の read.cgi の形か、したらばのずれた形や
func knownThreadForm(threadURL string) bool {
	if _, ok := dat.ParseThreadURL(threadURL); ok {
		return true
	}
	_, ok := dat.ParseShitarabaURL(threadURL)
	return ok
}

type boardThreadRow struct {
	URL        string // 板スレの正規 read.cgi URL や
	Title      string
	Count      int64
	Created    string // スレ開始時刻や。キーがタイムスタンプやないときは "" や
	Momentum   string // 1日あたりのレス数や。不明なときは "" や
	Registered bool   // もうお気に入りに入っとるかどうかや
}

type boardPageData struct {
	Board    string
	Host     string
	From     string // ページに到達した元のスレ URL や
	BoardURL string // メニューブラウザから来たときの板トップ URL や (WishList 05)
	// NewThreadURL は新規スレ立てフォームへの板トップ URL や
	// (WishList 16)。5ch 板で書き込みが有効なときだけ入る;
	// したらばや書き込み無効やと "" で、リンクは出えへんで
	NewThreadURL string
	Message      string
	Threads      []boardThreadRow
	TabBar       template.HTML
	FontStyle    template.HTML
	Theme        string
	CSRFToken    string
}

var boardPageTmpl = template.Must(template.New("board-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Board}} 板のスレ一覧やで</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; padding-bottom: 88px; font-family: "Yu Gothic UI", "Hiragino Sans", sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    h1 { font-size: 1.25rem; line-height: 1.4; margin: 8px 0 4px; }
    .meta { color: var(--muted); font-size: 0.85rem; }
    .notice { padding: 10px 14px; border-left: 4px solid var(--accent); background: rgba(15,118,110,0.08); border-radius: 10px; margin: 10px 0; font-size: 0.92rem; }
    nav.links { display: flex; gap: 14px; flex-wrap: wrap; margin: 10px 0; font-size: 0.95rem; }
    nav.links a { color: var(--accent); font-weight: 700; }
    table { width: 100%; border-collapse: collapse; background: rgba(255,255,255,0.8); border: 1px solid var(--line); border-radius: 12px; overflow: hidden; }
    th, td { padding: 9px 12px; text-align: left; border-bottom: 1px solid var(--line); vertical-align: top; font-size: 0.92rem; }
    th { color: var(--muted); font-size: 0.8rem; background: rgba(255,250,244,0.9); }
    tr:last-child td { border-bottom: 0; }
    td.num, th.num { text-align: right; font-feature-settings: "tnum" 1; white-space: nowrap; }
    .badge { display: inline-block; padding: 1px 8px; border-radius: 999px; background: rgba(15,118,110,0.12); color: var(--accent-strong); font-size: 0.78rem; font-weight: 700; white-space: nowrap; }
    form.add { margin: 0; }
    button.add { border: 0; border-radius: 999px; padding: 6px 14px; background: var(--accent); color: #fff; font: inherit; font-size: 0.85rem; font-weight: 700; cursor: pointer; white-space: nowrap; }
    button.add:hover { background: var(--accent-strong); }
    .thread-title a { color: var(--accent-strong); font-weight: 700; }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/">← お気に入り一覧やで</a>{{if .NewThreadURL}}<a href="/threads/new?board={{urlquery .NewThreadURL}}">新規スレを立てるで</a>{{end}}</nav>
    <h1>{{.Board}} 板のスレ一覧やで</h1>
    <div class="meta">{{.Host}} ／ {{len .Threads}} スレやで（subject.txt の順や）</div>
    {{if .Message}}<p class="notice">{{.Message}}</p>{{end}}
    <table>
      <thead>
        <tr><th>スレ</th><th class="num">レス数</th><th class="num">勢い</th><th>スレ立て</th><th></th></tr>
      </thead>
      <tbody>
        {{range .Threads}}
        <tr>
          <td class="thread-title">{{if .Registered}}<a href="/thread?url={{urlquery .URL}}">{{.Title}}</a>{{else}}{{.Title}}{{end}}</td>
          <td class="num">{{.Count}}</td>
          <td class="num">{{if .Momentum}}{{.Momentum}}/日{{end}}</td>
          <td>{{.Created}}</td>
          <td>{{if .Registered}}<span class="badge">登録済みやで</span>{{else}}<form class="add" method="post" action="/threads/add">
            <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
            <input type="hidden" name="url" value="{{.URL}}">
            <input type="hidden" name="title" value="{{.Title}}">
            <input type="hidden" name="count" value="{{.Count}}">
            <input type="hidden" name="from" value="{{$.From}}">
            <input type="hidden" name="boardurl" value="{{$.BoardURL}}">
            <button class="add" type="submit">追加するで</button>
          </form>{{end}}</td>
        </tr>
        {{end}}
      </tbody>
    </table>
    <nav class="links"><a href="/">← お気に入り一覧やで</a></nav>
  </main>
  {{.TabBar}}
</body>
</html>`))

var boardErrorTmpl = template.Must(template.New("board-error").Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>板出せんかったわ</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    body { margin: 0; font-family: "Yu Gothic UI", "Hiragino Sans", sans-serif; background: #fbf6ee; color: #1d1a17; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 24px auto; }
    .warn { padding: 12px 16px; border-left: 4px solid #b42318; background: #fff1ef; border-radius: 10px; }
    a { color: #0f766e; font-weight: 700; }
  </style>
</head>
<body>
  <main class="shell">
    <p><a href="/">← お気に入り一覧やで</a></p>
    <div class="warn"><p><strong>{{.Message}}</strong></p></div>
  </main>
</body>
</html>`))

// handleBoardPage は板のライブなスレ一覧 (subject.txt から、
// 要求のたびに取得) を見せるやつや。まだお気に入りやない
// スレを登録できるようにや。板の特定は2通りある: ?from= は
// その板の保存済みスレどれかの URL で — スキーム、ホスト、
// プレフィックス、板名は全部その実 URL から来る — もう1つは
// ?boardurl= で、BBS メニューがリンクする板トップ URL や
// (WishList 05 のメニューブラウザ)。まだお気に入りの無い
// 板用やで
func (s *Server) handleBoardPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	from := strings.TrimSpace(r.URL.Query().Get("from"))
	boardURL := strings.TrimSpace(r.URL.Query().Get("boardurl"))
	boardName, boardHost := "", ""
	shitaraba := false
	var boardLoc dat.Location // メニューモードでの板の位置や
	if sloc, ok := dat.ParseShitarabaURL(from); ok {
		boardName, boardHost, shitaraba = sloc.Category+"/"+sloc.Board, sloc.Host, true
	} else if loc, ok := dat.ParseThreadURL(from); ok {
		boardName, boardHost = loc.Board, loc.Host
	} else if loc, ok := dat.ParseBoardURL(boardURL); ok {
		// メニューモード: 元スレがあらへんから、追加フォームの
		// 戻り先は from= やなくこの板 URL になるで
		boardName, boardHost, boardLoc = loc.Board, loc.Host, loc
		from = ""
	}
	if boardName == "" {
		s.renderBoardError(w, r, http.StatusBadRequest, "その URL やと板が分からんわ。お気に入り一覧の板リンクか、メニューから開いてや")
		return
	}

	if s.subject == nil {
		s.renderBoardError(w, r, http.StatusServiceUnavailable, "板の表示はこのサーバーでは使えんのや")
		return
	}

	var subjects []dat.SubjectThread
	var err error
	if from != "" {
		subjects, err = s.subject.FetchSubject(r.Context(), from)
	} else {
		subjects, err = s.subject.FetchSubjectForBoard(r.Context(), boardLoc)
	}
	if err != nil {
		message := "板のスレ一覧取れんかったわ…"
		if errors.Is(err, dat.ErrForbidden) {
			message = "5ch 側に取得を拒否されたわ（403）。この板からは追加できんで"
		} else if errors.Is(err, dat.ErrNotFound) {
			message = "板のスレ一覧（subject.txt）があらへんかったわ"
		}
		log.Printf("板の subject 取れんかったわ (%s): %v", from, err)
		s.renderBoardError(w, r, http.StatusBadGateway, message)
		return
	}

	stored, err := s.store.ListThreads(r.Context(), username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("板画面: スレ一覧取れんかったわ: %v", err)
		return
	}
	registered := make(map[string]bool, len(stored))
	for _, record := range stored {
		registered[record.URL] = true
	}

	now := time.Now()
	rows := make([]boardThreadRow, 0, len(subjects))
	for _, subject := range subjects {
		var threadURL string
		var ok bool
		switch {
		case shitaraba:
			threadURL, ok = dat.ShitarabaThreadURL(from, subject.Key)
		case from != "":
			threadURL, ok = dat.ThreadURL(from, subject.Key)
		default:
			// メニューモード: 正規の read.cgi URL は板の
			// 位置情報そのものから組み立てるで
			threadURL, ok = boardLoc.ThreadURL(subject.Key), subject.Key != ""
		}
		if !ok {
			continue
		}
		row := boardThreadRow{
			URL:        threadURL,
			Title:      subject.Title,
			Count:      subject.Count,
			Registered: registered[threadURL],
		}
		if created, ok := subject.CreatedAt(); ok {
			row.Created = created.Local().Format("2006/01/02 15:04")
		}
		if momentum, ok := subject.Momentum(now); ok {
			row.Momentum = strconv.FormatFloat(momentum, 'f', 1, 64)
		}
		rows = append(rows, row)
	}

	// 新規スレ立て (WishList 16) へのリンク: 5ch 板で書き込みが
	// 有効なときだけや。メニューモードは板 URL そのもの、
	// from モードは元スレから板トップ URL を組み立てるんや
	newThreadURL := ""
	if !shitaraba && s.posterFor(username) != nil {
		if boardURL != "" {
			newThreadURL = boardURL
		} else if from != "" {
			if loc, ok := dat.ParseThreadURL(from); ok {
				newThreadURL = loc.BoardURL()
			}
		}
	}

	// 他のリスト系ページと同じで no-store や: 読んでから戻る
	// ボタンでここへ戻ると再リクエストが走るから、タブバーの
	// 未読合計は今の数字になるで
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := boardPageTmpl.Execute(w, boardPageData{
		Board:        boardName,
		Host:         boardHost,
		From:         from,
		BoardURL:     boardURL,
		NewThreadURL: newThreadURL,
		Message:      r.URL.Query().Get("message"),
		Threads:      rows,
		TabBar:       tabBarHTML(tabBoards, totalUnread(stored)),
		FontStyle:    s.fontStyle(r.Context()),
		Theme:        s.themeName(r.Context()),
		CSRFToken:    csrfTokenFromContext(r),
	}); err != nil {
		log.Printf("板画面描けんかったわ: %v", err)
	}
}

// handleAddThread は板のスレ1件を新しいお気に入りとして登録
// するやつや (POST /threads/add)。登録は store がサーバー
// 追加保護フラグ付きでやる; このハンドラはフォームを検証
// して、結果を板ページに戻して知らせるで
func (s *Server) handleAddThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	threadURL := strings.TrimSpace(r.FormValue("url"))
	title := strings.TrimSpace(r.FormValue("title"))
	from := strings.TrimSpace(r.FormValue("from"))
	boardURL := strings.TrimSpace(r.FormValue("boardurl"))

	redirectWith := func(message string) {
		if from != "" && knownThreadForm(from) {
			http.Redirect(w, r, "/board?from="+url.QueryEscape(from)+"&message="+url.QueryEscape(message), http.StatusSeeOther)
			return
		}
		if _, ok := dat.ParseBoardURL(boardURL); ok {
			// 板ページへはメニューブラウザから来た: 板トップ
			// URL でそこへ戻るで
			http.Redirect(w, r, "/board?boardurl="+url.QueryEscape(boardURL)+"&message="+url.QueryEscape(message), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/?message="+url.QueryEscape(message), http.StatusSeeOther)
	}

	if threadURL == "" || title == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if !knownThreadForm(threadURL) {
		redirectWith("その URL は追加できんわ")
		return
	}

	count := int64(0)
	if raw := strings.TrimSpace(r.FormValue("count")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			http.Error(w, "count の値が変やで", http.StatusBadRequest)
			return
		}
		count = parsed
	}

	added, err := s.store.AddThread(r.Context(), username, threadURL, title, "★", count)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ追加できんかったわ: %v", err)
		return
	}

	if added {
		redirectWith("お気に入りに追加したで。次の同期で端末に届くで")
	} else {
		redirectWith("そのスレはもう登録されとるで")
	}
}

type boardErrorData struct {
	Message   string
	FontStyle template.HTML
	Theme     string
}

func (s *Server) renderBoardError(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := boardErrorTmpl.Execute(w, boardErrorData{Message: message, FontStyle: s.fontStyle(r.Context()), Theme: s.themeName(r.Context())}); err != nil {
		log.Printf("板エラー画面描けんかったわ: %v", err)
	}
}
