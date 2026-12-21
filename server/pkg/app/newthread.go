package app

import (
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
)

// 新規スレ立て (WishList 16) の WebUI や。書き込みフォーム
// (posting.go) の板版で、対象がお気に入りスレやなく板トップ
// URL になる。返信と同じく、UPLIFT・どんぐりのチェック
// ボックス (既定はチェック済み) と確認フローがあるんや。
// スレ立ての送信そのものは pkg/post の CreateThread がやるで。

type newThreadFormData struct {
	BoardURL string
	Board    string
	Host     string
	Subject  string
	Name     string
	Mail     string
	Message  string
	Notice   string
	Detail   string
	// ShowUplift は「UPLIFT で書き込むで」チェックボックスを
	// 出すかどうかや (WishList 08 と同じ条件): 会員が設定済みの
	// 5ch 板のときだけや。UseUplift はチェックボックスの状態で —
	// 既定はチェック済み、エラー再表示でも保持されるで
	ShowUplift bool
	UseUplift  bool
	// ShowDonguri は「どんぐりで書き込むで」チェックボックスを
	// 出すかどうかや (WishList 12): 警備員●が設定済みの 5ch 板
	// のときだけや。UseDonguri はチェックボックスの状態で —
	// 既定はチェック済み、エラー再表示でも保持されるで
	ShowDonguri bool
	UseDonguri  bool
	FontStyle   template.HTML
	Theme       string
	CSRFToken   string
}

var newThreadFormTmpl = template.Must(template.New("new-thread-form").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>新規スレを立てるで — {{.Board}}</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    /* h1・.warn の直書き色・nav.links のページ規則は削除した
       （§2.6.2）：ベース（theme.go）が同じ項目を決めており、
       ページ側は負けていた／重なっていたためや。.notice の
       font-size（0.92rem）は統一性レビュー F16 で削除した：
       メッセージの文字サイズは全ページ本文サイズに統一する
       （viewer.go・board.go・posting.go・users.go の同規則と
       確認画面側の同規則も同時に外した）。form.post は角・背景を
       削除し、罫・padding だけ残す（背景・角はベースの
       form.post 規則が決める）。form.post button は背景・
       文字色・角・padding を削除し、ベースの B 規則に移した
       （hover もベースの B hover が決める）。 */
    .meta { color: var(--muted); font-size: 0.85rem; word-break: break-all; }
    .detail { white-space: pre-wrap; word-break: break-word; font-size: 0.85rem; color: var(--muted); }
    form.post { border: 1px solid var(--line); padding: 14px; }
    form.post label { display: block; font-size: 0.85rem; font-weight: 700; color: var(--muted); margin: 10px 0 4px; }
    form.post label:first-child { margin-top: 0; }
    form.post input[type="text"], form.post textarea { width: 100%; font: inherit; padding: 8px 10px; border: 1px solid var(--line); border-radius: 0; background: #fff; color: var(--ink); }
    form.post textarea { line-height: 1.6; }
    form.post label.check { display: flex; align-items: center; gap: 8px; font-weight: 400; color: var(--ink); margin-top: 14px; }
    form.post label.check input { width: 1.1rem; height: 1.1rem; margin: 0; }
    form.post button { margin-top: 14px; border: 0; font: inherit; font-weight: 700; cursor: pointer; }
  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/board?boardurl={{urlquery .BoardURL}}">← 板に戻るで</a><a href="/">お気に入り一覧やで</a></nav>
    <h1>新規スレを立てるで</h1>
    <div class="meta">{{.Host}} ／ {{.Board}}<br>{{.BoardURL}}</div>
    {{if .Notice}}<div class="notice warn"><p><strong>{{.Notice}}</strong></p>{{if .Detail}}<p class="detail">{{.Detail}}</p>{{end}}</div>{{end}}
    <form class="post" method="post" action="/threads/new">
      <input type="hidden" name="csrf" value="{{.CSRFToken}}">
      <input type="hidden" name="board" value="{{.BoardURL}}">
      <label for="f-subject">タイトルやで</label>
      <input type="text" id="f-subject" name="subject" value="{{.Subject}}" autocomplete="off">
      <label for="f-name">名前やで</label>
      <input type="text" id="f-name" name="name" value="{{.Name}}" autocomplete="off">
      <label for="f-mail">メールやで（sage 等）</label>
      <input type="text" id="f-mail" name="mail" value="{{.Mail}}" autocomplete="off">
      <label for="f-message">本文やで（>>1）</label>
      <textarea id="f-message" name="message" rows="8">{{.Message}}</textarea>
      {{if .ShowUplift}}<label class="check"><input type="checkbox" name="uplift" value="1"{{if .UseUplift}} checked{{end}}>UPLIFT で書き込むで</label>{{end}}
      {{if .ShowDonguri}}<label class="check"><input type="checkbox" name="donguri" value="1"{{if .UseDonguri}} checked{{end}}>どんぐりで書き込むで</label>{{end}}
      <button type="submit">スレを立てるで</button>
    </form>
    <p class="meta">送信はサーバー経由で掲示板に送られるで。掲示板側の確認画面が出たら、その内容がそのまま出るから、ボタンはこの画面から押す形になるで。立てたスレは消せへんから、タイトルと本文はよう確認してや</p>
  </main>
</body>
</html>`))

type newThreadConfirmData struct {
	Subject     string
	BoardURL    string
	Message     string
	BodyHTML    template.HTML
	Token       string
	SubmitLabel string
	FontStyle   template.HTML
	Theme       string
	CSRFToken   string
}

var newThreadConfirmTmpl = template.Must(template.New("new-thread-confirm").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>スレ立て確認やで — {{.Subject}}</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    /* h1・nav.links のページ規則は削除した（§2.6.2）：
       フォーム画面と同じ扱いや。.notice の font-size
       （0.92rem）は統一性レビュー F16 で削除した（フォーム
       画面側と同じ）。relay は角・背景を削除し
       （ベースの .relay 規則が決める）、罫・padding 等だけ
       残す。form.confirm button は背景・文字色・角・padding
       を削除し、ベースの B 規則に移した（hover も同じ）。 */
    .relay { border: 1px solid var(--line); padding: 14px; line-height: 1.65; word-break: break-word; overflow-wrap: anywhere; }
    form.confirm button { margin-top: 14px; border: 0; font: inherit; font-weight: 700; cursor: pointer; }
  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/board?boardurl={{urlquery .BoardURL}}">← 板に戻るで（まだ立ててへんで）</a></nav>
    <h1>スレ立て確認やで</h1>
    <p class="notice notice-state">{{.Message}}下の枠ん中は掲示板の確認画面の内容をそのまま出しとるで</p>
    <div class="relay">{{.BodyHTML}}</div>
    <form class="confirm" method="post" action="/threads/new/confirm">
      <input type="hidden" name="csrf" value="{{.CSRFToken}}">
      <input type="hidden" name="token" value="{{.Token}}">
      <button type="submit">{{.SubmitLabel}}</button>
    </form>
  </main>
</body>
</html>`))

// handleNewThread は板の新規スレ立てフォーム (GET) と送信 (POST)
// を担当するやつや
func (s *Server) handleNewThread(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleNewThreadForm(w, r)
	case http.MethodPost:
		s.handleNewThreadSubmit(w, r)
	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleNewThreadForm(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	boardURL := strings.TrimSpace(r.URL.Query().Get("board"))
	nextURL := strings.TrimSpace(r.URL.Query().Get("next"))
	// 次スレ (WishList 17) のときは板が無かったら元スレから導くで。
	// したらば URL は ParseThreadURL で誤パースせんよう先に弾くんや。
	if boardURL == "" && nextURL != "" {
		if dat.IsShitarabaURL(nextURL) || dat.IsShitarabaHost(nextURL) {
			s.renderPostUnsupported(w, r)
			return
		}
		if loc, ok := dat.ParseThreadURL(nextURL); ok {
			boardURL = loc.BoardURL()
		}
	}
	loc, _, ok := s.newThreadTarget(w, r, username, boardURL)
	if !ok {
		return
	}
	form := newThreadFormData{
		BoardURL: boardURL, Board: loc.Board, Host: loc.Host,
		UseUplift: true, UseDonguri: true,
	}
	// 次スレのときは元スレから下書きを入れるで (タイトルを 1 つ
	// 進めて、>>1 をコピーして、末尾に元スレのタイトルと URL)。
	if nextURL != "" {
		form.Subject, form.Message, form.Notice = s.nextThreadPrefill(r.Context(), username, nextURL)
	}
	s.renderNewThreadForm(w, r, form)
}

func (s *Server) handleNewThreadSubmit(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	boardURL := strings.TrimSpace(r.FormValue("board"))
	loc, poster, ok := s.newThreadTarget(w, r, username, boardURL)
	if !ok {
		return
	}
	form := newThreadFormData{
		BoardURL: boardURL, Board: loc.Board, Host: loc.Host,
		Subject: r.FormValue("subject"),
		Name:    r.FormValue("name"),
		Mail:    r.FormValue("mail"),
		Message: r.FormValue("message"),
	}
	// UPLIFT チェックボックスはフォームが出したときだけ存在する;
	// 出したのに欄が無いのは、読み手がチェックを外したということや。
	// 出されたことが無い場合は、リクエストが何を持っとっても、
	// 送信は歴史的な振る舞いをそのまま保つで
	useUplift := true
	if s.upliftCheckboxOffered(username, boardURL) {
		useUplift = r.FormValue("uplift") == "1"
	}
	form.UseUplift = useUplift
	// どんぐりチェックボックスも同じ扱いや
	useDonguri := true
	if s.donguriCheckboxOffered(username, boardURL) {
		useDonguri = r.FormValue("donguri") == "1"
	}
	form.UseDonguri = useDonguri
	if strings.TrimSpace(form.Subject) == "" {
		form.Notice = "タイトル入れてや"
		s.renderNewThreadForm(w, r, form)
		return
	}
	if strings.TrimSpace(form.Message) == "" {
		form.Notice = "本文入れてや"
		s.renderNewThreadForm(w, r, form)
		return
	}

	result, err := poster.CreateThread(r.Context(), boardURL, form.Subject, form.Name, form.Mail, form.Message,
		post.PostOptions{NoUplift: !useUplift, NoDonguri: !useDonguri})
	if err != nil {
		log.Printf("スレ立て送信あかんかったわ %s: %v", boardURL, err)
		form.Notice = "スレ立て送れんかったわ（通信エラー等や）。時間おいてもう一回やってや"
		s.renderNewThreadForm(w, r, form)
		return
	}
	s.renderNewThreadOutcome(w, r, username, boardURL, result, &form)
}

// handleNewThreadConfirm は、読み手がボタンを押したときに中継
// されたスレ立て確認を送信するやつや
func (s *Server) handleNewThreadConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	poster := s.posterFor(username)
	if poster == nil {
		s.renderPostUnavailable(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	token := strings.TrimSpace(r.FormValue("token"))
	if token == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	var result *post.Result
	var err error
	if nc, ok := poster.(newThreadConfirmer); ok {
		result, err = nc.ConfirmNewThread(r.Context(), token)
	} else {
		result, err = poster.Confirm(r.Context(), token)
	}
	if err != nil {
		log.Printf("スレ立て確認の送信あかんかったわ: %v", err)
		s.renderPostResult(w, r, postResultData{Message: "確認の送信に失敗したわ（通信エラー等や）"})
		return
	}
	s.renderNewThreadOutcome(w, r, username, result.ThreadURL, result, nil)
}

// renderNewThreadOutcome は分類済みのスレ立て結果を1つ描くやつや:
// 成功したら新しいスレ画面に飛ぶ、確認なら中継ページを描いて、
// エラーなら送信値がまだ分かっとる間は (新規送信) その値で
// フォームを描き直して、分からん場合は (確認の送信) 結果ページを
// 描くで。renderPostOutcome のスレ立て版や — 戻り先が板やから
// テンプレートが別やで
func (s *Server) renderNewThreadOutcome(w http.ResponseWriter, r *http.Request, username, boardURL string, result *post.Result, form *newThreadFormData) {
	switch result.Kind {
	case post.KindSuccess:
		// 書き込み履歴へ残すんや。確認経由 (form が nil) のときは
		// 保存済みスレがあらへんから、Result.Subject (スレタイ) を
		// 使うんや — 返信の確認経由は保存済みスレから取るけど、
		// 新規スレにはそれが無いからな
		title := result.Subject
		if form != nil {
			title = form.Subject
		}
		s.recordPostHistory(r.Context(), username, result, &postFormData{Title: title})
		// 立てたスレはお気に入りに無かったら viewer が 404 を返す
		// から、成功したらその場でお気に入りに登録するんや
		// (板ページの追加と同じ AddThread、★組、立てたてで 1 レス)。
		// 登録できんでもリダイレクトはする (板ページから追加できる)
		// — ログだけ残すで。
		if _, err := s.store.AddThread(r.Context(), username, result.ThreadURL, title, "★", 1); err != nil {
			log.Printf("立てたスレのお気に入り登録できんかったわ %s: %v", result.ThreadURL, err)
		}
		http.Redirect(w, r, "/thread?url="+url.QueryEscape(result.ThreadURL), http.StatusSeeOther)
	case post.KindConfirmation:
		subject := result.Subject
		if form != nil {
			subject = form.Subject
		}
		w.Header().Set("Content-Security-Policy", confirmPageCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		data := newThreadConfirmData{
			Subject:   subject,
			BoardURL:  boardURL,
			Message:   result.Message,
			FontStyle: s.fontStyle(r.Context()),
			Theme:     s.themeName(r.Context()),
			CSRFToken: csrfTokenFromContext(r),
		}
		if result.Confirmation != nil {
			data.BodyHTML = template.HTML(result.Confirmation.BodyHTML)
			data.Token = result.Confirmation.Token
			data.SubmitLabel = result.Confirmation.SubmitLabel
		}
		if err := newThreadConfirmTmpl.Execute(w, data); err != nil {
			log.Printf("スレ立て確認画面描けんかったわ: %v", err)
		}
	default:
		if form != nil {
			form.Notice = result.Message
			form.Detail = result.Detail
			s.renderNewThreadForm(w, r, *form)
			return
		}
		s.renderPostResult(w, r, postResultData{
			Message: result.Message,
			Detail:  result.Detail,
		})
	}
}

// newThreadTarget はスレ立てリクエストの対象を検証するやつや:
// 書き込みが有効で、板が 5ch の板トップ URL の形やないとあかん。
// 返信の postTarget と違って、お気に入りスレの存在は要らへん —
// 板そのものはお気に入り登録の対象やないからな。失敗は自分で
// 描いて、進めてええかどうかを返すで
func (s *Server) newThreadTarget(w http.ResponseWriter, r *http.Request, username, boardURL string) (dat.Location, threadPoster, bool) {
	poster := s.posterFor(username)
	if poster == nil {
		s.renderPostUnavailable(w, r)
		return dat.Location{}, nil, false
	}
	if boardURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return dat.Location{}, nil, false
	}
	loc, ok := dat.ParseBoardURL(boardURL)
	if !ok || dat.IsShitarabaURL(boardURL) || dat.IsShitarabaHost(boardURL) {
		s.renderPostUnsupported(w, r)
		return dat.Location{}, nil, false
	}
	return loc, poster, true
}

func (s *Server) renderNewThreadForm(w http.ResponseWriter, r *http.Request, data newThreadFormData) {
	// 呼び出し側やなくここで導くから、フォームのどの描画
	// (初回表示、エラー再表示、結果の再表示) でも UPLIFT・
	// どんぐりのチェックボックスは同じ条件で出るんや
	data.ShowUplift = s.upliftCheckboxOffered(usernameFromContext(r.Context()), data.BoardURL)
	data.ShowDonguri = s.donguriCheckboxOffered(usernameFromContext(r.Context()), data.BoardURL)
	data.FontStyle = s.fontStyle(r.Context())
	data.Theme = s.themeName(r.Context())
	data.CSRFToken = csrfTokenFromContext(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := newThreadFormTmpl.Execute(w, data); err != nil {
		log.Printf("スレ立てフォーム描けんかったわ: %v", err)
	}
}
