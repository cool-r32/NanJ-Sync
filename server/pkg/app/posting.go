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

// 書き込みエンドポイントは WebUI から板 (5ch と したらば) への
// 唯一の書き込みパスや。プロトコルの仕事は全部 pkg/post に
// ある (bbs.cgi / write.cgi のフォーム、Shift_JIS / EUC-JP、
// クッキー、確認フロー); ここのハンドラは、対象が読み手自身の
// お気に入りの1つかを確認して、フォーム値を渡して、結果を
// 描くだけや。書き込みが出るのは書き込みモジュールが有効な
// ときだけや — 無い場合はこのエンドポイントだけが無効に
// なって、他には何も影響あらへんで。書き込みサービスは
// ユーザー別や (WishList 06): cookie jar も UPLIFT・どんぐり
// 資格もユーザーごとに分かれとるから、確認トークンも自分の
// サービスの中でしか通用せえへんのやで。

type postFormData struct {
	Title   string
	URL     string
	Name    string
	Mail    string
	Message string
	Notice  string
	Detail  string
	// ShowUplift は「UPLIFT で書き込むで」チェックボックスを
	// 出すかどうかや (WishList 08): 会員が設定済みの 5ch 対象
	// のときだけや。UseUplift はチェックボックスの状態で —
	// 既定はチェック済み、エラー再表示でも保持されるから、
	// リトライが送るのは読み手の選択通りになるで
	ShowUplift bool
	UseUplift  bool
	// ShowDonguri は「どんぐりで書き込むで」チェックボックスを
	// 出すかどうかや (WishList 12): 警備員●が設定済みの 5ch 対象
	// のときだけや。UseDonguri はチェックボックスの状態で —
	// 既定はチェック済み、エラー再表示でも保持されるで
	ShowDonguri bool
	UseDonguri  bool
	FontStyle   template.HTML
	CSRFToken   string
}

var postFormTmpl = template.Must(template.New("post-form").Parse(`<!DOCTYPE html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>書き込みやで — {{.Title}}</title>
  {{.FontStyle}}
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; font-family: "Yu Gothic UI", "Hiragino Sans", sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    h1 { font-size: 1.2rem; line-height: 1.4; margin: 8px 0 4px; }
    .meta { color: var(--muted); font-size: 0.85rem; word-break: break-all; }
    .notice { padding: 10px 14px; border-left: 4px solid var(--accent); background: rgba(15,118,110,0.08); border-radius: 10px; margin: 10px 0; font-size: 0.92rem; }
    .warn { border-left-color: #b42318; background: #fff1ef; }
    .detail { white-space: pre-wrap; word-break: break-word; font-size: 0.85rem; color: var(--muted); }
    nav.links { display: flex; gap: 14px; flex-wrap: wrap; margin: 10px 0; font-size: 0.95rem; }
    nav.links a { color: var(--accent); font-weight: 700; }
    form.post { background: rgba(255,255,255,0.8); border: 1px solid var(--line); border-radius: 12px; padding: 14px; }
    form.post label { display: block; font-size: 0.85rem; font-weight: 700; color: var(--muted); margin: 10px 0 4px; }
    form.post label:first-child { margin-top: 0; }
    form.post input[type="text"], form.post textarea { width: 100%; font: inherit; padding: 8px 10px; border: 1px solid var(--line); border-radius: 8px; background: #fff; color: var(--ink); }
    form.post textarea { line-height: 1.6; }
    form.post label.check { display: flex; align-items: center; gap: 8px; font-weight: 400; color: var(--ink); margin-top: 14px; }
    form.post label.check input { width: 1.1rem; height: 1.1rem; margin: 0; }
    form.post button { margin-top: 14px; border: 0; border-radius: 999px; padding: 10px 22px; background: var(--accent); color: #fff; font: inherit; font-weight: 700; cursor: pointer; }
    form.post button:hover { background: var(--accent-strong); }
  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/thread?url={{urlquery .URL}}">← スレに戻るで</a><a href="/">お気に入り一覧やで</a></nav>
    <h1>書き込みやで</h1>
    <div class="meta">{{.Title}}<br>{{.URL}}</div>
    {{if .Notice}}<div class="notice warn"><p><strong>{{.Notice}}</strong></p>{{if .Detail}}<p class="detail">{{.Detail}}</p>{{end}}</div>{{end}}
    <form class="post" method="post" action="/threads/post">
      <input type="hidden" name="csrf" value="{{.CSRFToken}}">
      <input type="hidden" name="url" value="{{.URL}}">
      <label for="f-name">名前やで</label>
      <input type="text" id="f-name" name="name" value="{{.Name}}" autocomplete="off">
      <label for="f-mail">メールやで（sage 等）</label>
      <input type="text" id="f-mail" name="mail" value="{{.Mail}}" autocomplete="off">
      <label for="f-message">本文やで</label>
      <textarea id="f-message" name="message" rows="8">{{.Message}}</textarea>
      {{if .ShowUplift}}<label class="check"><input type="checkbox" name="uplift" value="1"{{if .UseUplift}} checked{{end}}>UPLIFT で書き込むで</label>{{end}}
      {{if .ShowDonguri}}<label class="check"><input type="checkbox" name="donguri" value="1"{{if .UseDonguri}} checked{{end}}>どんぐりで書き込むで</label>{{end}}
      <button type="submit">書き込むで</button>
    </form>
    <p class="meta">送信はサーバー経由で掲示板に送られるで。掲示板側の確認画面が出たら、その内容がそのまま出るから、ボタンはこの画面から押す形になるで</p>
  </main>
</body>
</html>`))

type postConfirmData struct {
	Title       string
	URL         string
	Message     string
	BodyHTML    template.HTML
	Token       string
	SubmitLabel string
	FontStyle   template.HTML
	CSRFToken   string
}

var postConfirmTmpl = template.Must(template.New("post-confirm").Parse(`<!DOCTYPE html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>書き込み確認やで — {{.Title}}</title>
  {{.FontStyle}}
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; font-family: "Yu Gothic UI", "Hiragino Sans", sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    h1 { font-size: 1.2rem; line-height: 1.4; margin: 8px 0 4px; }
    .notice { padding: 10px 14px; border-left: 4px solid var(--accent); background: rgba(15,118,110,0.08); border-radius: 10px; margin: 10px 0; font-size: 0.92rem; }
    .relay { background: rgba(255,255,255,0.85); border: 1px solid var(--line); border-radius: 12px; padding: 14px; line-height: 1.65; word-break: break-word; overflow-wrap: anywhere; }
    nav.links { display: flex; gap: 14px; flex-wrap: wrap; margin: 10px 0; font-size: 0.95rem; }
    nav.links a { color: var(--accent); font-weight: 700; }
    form.confirm button { margin-top: 14px; border: 0; border-radius: 999px; padding: 10px 22px; background: var(--accent); color: #fff; font: inherit; font-weight: 700; cursor: pointer; }
    form.confirm button:hover { background: var(--accent-strong); }
  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/thread?url={{urlquery .URL}}">← スレに戻るで（まだ書き込まれてへんで）</a></nav>
    <h1>書き込み確認やで</h1>
    <p class="notice">{{.Message}}下の枠ん中は掲示板の確認画面の内容をそのまま出しとるで</p>
    <div class="relay">{{.BodyHTML}}</div>
    <form class="confirm" method="post" action="/threads/post/confirm">
      <input type="hidden" name="csrf" value="{{.CSRFToken}}">
      <input type="hidden" name="token" value="{{.Token}}">
      <button type="submit">{{.SubmitLabel}}</button>
    </form>
  </main>
</body>
</html>`))

type postResultData struct {
	URL       string // スレ URL や。不明なとき (トークン期限切れ) は "" や
	Message   string
	Detail    string
	FontStyle template.HTML
}

var postResultTmpl = template.Must(template.New("post-result").Parse(`<!DOCTYPE html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>書き込めんかったわ</title>
  {{.FontStyle}}
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; }
    * { box-sizing: border-box; }
    body { margin: 0; font-family: "Yu Gothic UI", "Hiragino Sans", sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    .warn { padding: 12px 16px; border-left: 4px solid #b42318; background: #fff1ef; border-radius: 10px; }
    .detail { white-space: pre-wrap; word-break: break-word; font-size: 0.85rem; color: var(--muted); }
    nav.links { display: flex; gap: 14px; flex-wrap: wrap; margin: 10px 0; font-size: 0.95rem; }
    nav.links a { color: var(--accent); font-weight: 700; }
  </style>
</head>
<body>
  <main class="shell">
    <nav class="links">{{if .URL}}<a href="/thread?url={{urlquery .URL}}">← スレに戻るで</a>{{end}}<a href="/">お気に入り一覧やで</a></nav>
    <div class="warn">
      <p><strong>{{.Message}}</strong></p>
      {{if .Detail}}<p class="detail">{{.Detail}}</p>{{end}}
    </div>
  </main>
</body>
</html>`))

// handlePost はお気に入りスレ1件の書き込みフォーム (GET) と
// 送信 (POST) を担当するやつや
func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handlePostForm(w, r)
	case http.MethodPost:
		s.handlePostSubmit(w, r)
	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePostForm(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	threadURL := strings.TrimSpace(r.URL.Query().Get("url"))
	title, ok := s.postTarget(w, r, username, threadURL)
	if !ok {
		return
	}
	s.renderPostForm(w, r, postFormData{Title: title, URL: threadURL, UseUplift: true, UseDonguri: true})
}

// upliftCheckboxOffered は、threadURL 用の書き込みフォームが
// レスごとの「UPLIFT で書き込むで」チェックボックスを出すか
// どうかを返すやつや (WishList 08): 会員が設定済みで、対象が
// 5ch スレやないとあかん — UPLIFT は 5ch の会員制度で、
// したらばの書き込みには絶対適用されへん。チェックボックスが
// 出んときは、フォームにその痕跡は一切あらへんし、書き込みの
// 振る舞いはその選択肢が存在する前とまったく同じやで
func (s *Server) upliftCheckboxOffered(username string, threadURL string) bool {
	poster := s.posterFor(username)
	if poster == nil || dat.IsShitarabaURL(threadURL) {
		return false
	}
	return poster.UpliftEnabled()
}

// donguriCheckboxOffered は、threadURL 用の書き込みフォームが
// レスごとの「どんぐりで書き込むで」チェックボックスを出すか
// どうかを返すやつや (WishList 12): 警備員●が設定済みで、対象が
// 5ch スレやないとあかん — どんぐりは 5ch のシステムで、
// したらばの書き込みには絶対適用されへん。チェックボックスが
// 出んときは、フォームにその痕跡は一切あらへんし、書き込みの
// 振る舞いはその選択肢が存在する前とまったく同じやで
func (s *Server) donguriCheckboxOffered(username string, threadURL string) bool {
	poster := s.posterFor(username)
	if poster == nil || dat.IsShitarabaURL(threadURL) {
		return false
	}
	return poster.DonguriEnabled()
}

func (s *Server) handlePostSubmit(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	threadURL := strings.TrimSpace(r.FormValue("url"))
	title, ok := s.postTarget(w, r, username, threadURL)
	if !ok {
		return
	}
	form := postFormData{
		Title:   title,
		URL:     threadURL,
		Name:    r.FormValue("name"),
		Mail:    r.FormValue("mail"),
		Message: r.FormValue("message"),
	}
	// UPLIFT チェックボックス (WishList 08) はフォームが出した
	// ときだけ存在する; 出したのに欄が無いのは、読み手が
	// チェックを外したということや。出されたことが無い場合は、
	// リクエストが何を持っとっても、送信は歴史的な振る舞いを
	// そのまま保つで
	useUplift := true
	if s.upliftCheckboxOffered(username, threadURL) {
		useUplift = r.FormValue("uplift") == "1"
	}
	form.UseUplift = useUplift
	// どんぐりチェックボックス (WishList 12) も同じ扱いや:
	// フォームが出したときだけ存在して、出したのに欄が無いのは
	// 読み手がチェックを外したということや
	useDonguri := true
	if s.donguriCheckboxOffered(username, threadURL) {
		useDonguri = r.FormValue("donguri") == "1"
	}
	form.UseDonguri = useDonguri
	if strings.TrimSpace(form.Message) == "" {
		form.Notice = "本文入れてや"
		s.renderPostForm(w, r, form)
		return
	}

	result, err := s.posterFor(username).PostWithOptions(r.Context(), threadURL, form.Name, form.Mail, form.Message,
		post.PostOptions{NoUplift: !useUplift, NoDonguri: !useDonguri})
	if err != nil {
		log.Printf("書き込み送信あかんかったわ %s: %v", threadURL, err)
		form.Notice = "投稿送れんかったわ（通信エラー等や）。時間おいてもう一回やってや"
		s.renderPostForm(w, r, form)
		return
	}
	s.renderPostOutcome(w, r, result, &form)
}

// handlePostConfirm は、読み手がボタンを押したときに中継
// された確認を送信するやつや。トークンは板が出した正確な
// 欄の代表で、書き込みモジュールがサーバー側に保持しとるで
func (s *Server) handlePostConfirm(w http.ResponseWriter, r *http.Request) {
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

	result, err := poster.Confirm(r.Context(), token)
	if err != nil {
		log.Printf("書き込み確認の送信あかんかったわ: %v", err)
		s.renderPostResult(w, r, postResultData{Message: "確認の送信に失敗したわ（通信エラー等や）"})
		return
	}
	s.renderPostOutcome(w, r, result, nil)
}

// renderPostOutcome は分類済みの書き込み結果を1つ描くやつや:
// 成功したらスレ画面に戻る (再取得するから新しいレスはそこに
// ある)、確認なら中継ページを描いて、エラーなら送信値がまだ
// 分かっとる間は (新規送信) その値で書き込みフォームを描き
// 直して、分からん場合は (確認の送信 — 欄は設計上サーバー側に
// 残っとる) 結果ページを描くで
func (s *Server) renderPostOutcome(w http.ResponseWriter, r *http.Request, result *post.Result, form *postFormData) {
	switch result.Kind {
	case post.KindSuccess:
		http.Redirect(w, r, "/thread?url="+url.QueryEscape(result.ThreadURL), http.StatusSeeOther)
	case post.KindConfirmation:
		title := result.ThreadURL
		if form != nil {
			title = form.Title
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		data := postConfirmData{
			Title:     title,
			URL:       result.ThreadURL,
			Message:   result.Message,
			FontStyle: s.fontStyle(r.Context()),
			CSRFToken: csrfTokenFromContext(r),
		}
		if result.Confirmation != nil {
			data.BodyHTML = template.HTML(result.Confirmation.BodyHTML)
			data.Token = result.Confirmation.Token
			data.SubmitLabel = result.Confirmation.SubmitLabel
		}
		if err := postConfirmTmpl.Execute(w, data); err != nil {
			log.Printf("書き込み確認画面描けんかったわ: %v", err)
		}
	default:
		if form != nil {
			form.Notice = result.Message
			form.Detail = result.Detail
			s.renderPostForm(w, r, *form)
			return
		}
		s.renderPostResult(w, r, postResultData{
			URL:     result.ThreadURL,
			Message: result.Message,
			Detail:  result.Detail,
		})
	}
}

// postTarget は書き込みリクエストの対象を検証するやつや:
// 書き込みが有効で、スレが読み手の保存済みお気に入りの1つ
// やないとあかん — viewer と同じガードやから、このエンド
// ポイントが任意スレへの書き込みプロキシにはならへん。
// 失敗は自分で描いて、進めてええかどうかを返すで
func (s *Server) postTarget(w http.ResponseWriter, r *http.Request, username, threadURL string) (title string, ok bool) {
	if s.posterFor(username) == nil {
		s.renderPostUnavailable(w, r)
		return "", false
	}
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return "", false
	}
	record, found, err := s.store.GetThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("書き込み: スレ取れんかったわ: %v", err)
		return "", false
	}
	if !found {
		http.NotFound(w, r)
		return "", false
	}
	if !post.PostableThreadURL(threadURL) {
		// URL の形が 5ch の書き込み形式でも したらばの形式でも
		// ない板のお気に入り: 導かれる bbs.cgi/write.cgi の
		// 対象と欄が黙って間違うことになるから、不正な書き込み
		// を送る代わりに、ここで理由付きで止めるで
		s.renderPostUnsupported(w, r)
		return "", false
	}
	if record.Title != "" {
		return record.Title, true
	}
	return threadURL, true
}

func (s *Server) renderPostForm(w http.ResponseWriter, r *http.Request, data postFormData) {
	// 呼び出し側やなくここで導くから、フォームのどの描画
	// (初回表示、エラー再表示、結果の再表示) でも UPLIFT・
	// どんぐりのチェックボックスは同じ条件で出るんや
	data.ShowUplift = s.upliftCheckboxOffered(usernameFromContext(r.Context()), data.URL)
	data.ShowDonguri = s.donguriCheckboxOffered(usernameFromContext(r.Context()), data.URL)
	data.FontStyle = s.fontStyle(r.Context())
	data.CSRFToken = csrfTokenFromContext(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := postFormTmpl.Execute(w, data); err != nil {
		log.Printf("書き込みフォーム描けんかったわ: %v", err)
	}
}

func (s *Server) renderPostResult(w http.ResponseWriter, r *http.Request, data postResultData) {
	data.FontStyle = s.fontStyle(r.Context())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := postResultTmpl.Execute(w, data); err != nil {
		log.Printf("書き込み結果画面描けんかったわ: %v", err)
	}
}

func (s *Server) renderPostUnsupported(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	if err := postResultTmpl.Execute(w, postResultData{
		Message:   "この掲示板の形式には書き込み対応しとらんのや",
		FontStyle: s.fontStyle(r.Context()),
	}); err != nil {
		log.Printf("書き込み非対応画面描けんかったわ: %v", err)
	}
}

func (s *Server) renderPostUnavailable(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	if err := postResultTmpl.Execute(w, postResultData{
		Message:   "書き込みはこのサーバーでは使えんのや",
		FontStyle: s.fontStyle(r.Context()),
	}); err != nil {
		log.Printf("書き込み無効画面描けんかったわ: %v", err)
	}
}
