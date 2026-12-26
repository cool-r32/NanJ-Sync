package app

import (
	"context"
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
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
	AppHeader   template.HTML
	FontStyle   template.HTML
	Theme       string
	CSRFToken   string
}

//go:embed templates/post_form.html
var rawPostFormTmpl string

var postFormTmpl = template.Must(template.New("post-form").Parse(buildPostFormTemplate()))

func buildPostFormTemplate() string {
	tmpl := normalizeLF(rawPostFormTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	return replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
}

type postConfirmData struct {
	Title       string
	URL         string
	Message     string
	BodyHTML    template.HTML
	Token       string
	SubmitLabel string
	AppHeader   template.HTML
	FontStyle   template.HTML
	Theme       string
	CSRFToken   string
}

//go:embed templates/post_confirm.html
var rawPostConfirmTmpl string

var postConfirmTmpl = template.Must(template.New("post-confirm").Parse(buildPostConfirmTemplate()))

func buildPostConfirmTemplate() string {
	tmpl := normalizeLF(rawPostConfirmTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	return replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
}

type postResultData struct {
	URL       string // スレ URL や。不明なとき (トークン期限切れ) は "" や
	Message   string
	Detail    string
	AppHeader template.HTML
	FontStyle template.HTML
	Theme     string
}

//go:embed templates/post_result.html
var rawPostResultTmpl string

var postResultTmpl = template.Must(template.New("post-result").Parse(buildPostResultTemplate()))

func buildPostResultTemplate() string {
	tmpl := normalizeLF(rawPostResultTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	return replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
}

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
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	threadURL := strings.TrimSpace(r.URL.Query().Get("url"))
	title, _, ok := s.postTarget(w, r, username, threadURL)
	if !ok {
		return
	}
	form := postFormData{Title: title, URL: threadURL, UseUplift: true, UseDonguri: true}
	// 返信 (WishList 14): ?reply=N で本文欄に >>N を、&quote=1
	// なら参照レスの本文を "> " 付きで足して開く。N が範囲外や
	// DAT が取れへんときは replyPrefill がエラーを描いて、
	// フォームは出さへん。
	if replyParam := strings.TrimSpace(r.URL.Query().Get("reply")); replyParam != "" {
		message, ok := s.replyPrefill(w, r, threadURL, replyParam, r.URL.Query().Get("quote") == "1")
		if !ok {
			return
		}
		form.Message = message
	}
	s.renderPostForm(w, r, form)
}

// replyPrefill は返信プリフィルの本文を作るやつや (WishList 14):
// >>N だけか、quote なら >>N + 参照レスの本文を "> " 付きで。
// 参照レスの本文は DAT から取る (viewer と同じ Fetch 経路や)。
// N が数字やない・1 未満・スレに無い番号のときは 400、DAT が
// 取れへんときは 502、DAT 自体が無効なサーバーでは 503 を描いて
// false を返すで。UPLIFT・どんぐりのチェックボックスや確認
// フローには触らへん (プリフィルは本文の初期値だけや)。
func (s *Server) replyPrefill(w http.ResponseWriter, r *http.Request, threadURL, replyParam string, quote bool) (string, bool) {
	n, err := strconv.Atoi(replyParam)
	if err != nil || n < 1 {
		http.Error(w, "返信先のレス番号がおかしいで", http.StatusBadRequest)
		return "", false
	}
	if s.dat == nil {
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return "", false
	}
	result, err := s.dat.Fetch(r.Context(), threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		log.Printf("返信プリフィル: DAT 取れんかったわ %s: %v", threadURL, err)
		return "", false
	}
	var target *dat.Post
	for i := range result.Thread.Posts {
		if result.Thread.Posts[i].Number == n {
			target = &result.Thread.Posts[i]
			break
		}
	}
	if target == nil {
		http.Error(w, "その番号のレスはあらへんで", http.StatusBadRequest)
		return "", false
	}
	message := ">>" + strconv.Itoa(n) + "\n"
	if quote {
		if plain := dat.PlainBodyText(target.Body); plain != "" {
			for _, line := range strings.Split(plain, "\n") {
				message += "> " + line + "\n"
			}
		}
	}
	return message, true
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
	if poster == nil || dat.IsShitarabaURL(threadURL) || dat.IsShitarabaHost(threadURL) {
		return false
	}
	return poster.UpliftEnabled()
}

func (s *Server) donguriCheckboxOffered(username string, threadURL string) bool {
	poster := s.posterFor(username)
	if poster == nil || dat.IsShitarabaURL(threadURL) || dat.IsShitarabaHost(threadURL) {
		return false
	}
	return poster.DonguriEnabled()
}

const confirmPageCSP = "default-src 'self'; script-src 'none'; style-src 'unsafe-inline'; img-src 'self'; object-src 'none'; base-uri 'none'"

type postConfirmer interface {
	ConfirmPost(ctx context.Context, token string) (*post.Result, error)
}

type newThreadConfirmer interface {
	ConfirmNewThread(ctx context.Context, token string) (*post.Result, error)
}

func (s *Server) resolvePostOptions(r *http.Request, username, targetURL string) (useUplift, useDonguri bool) {
	useUplift = true
	if s.upliftCheckboxOffered(username, targetURL) {
		useUplift = r.FormValue("uplift") == "1"
	}
	useDonguri = true
	if s.donguriCheckboxOffered(username, targetURL) {
		useDonguri = r.FormValue("donguri") == "1"
	}
	return useUplift, useDonguri
}

func (s *Server) handlePostSubmit(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	threadURL := strings.TrimSpace(r.FormValue("url"))
	title, poster, ok := s.postTarget(w, r, username, threadURL)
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
	useUplift, useDonguri := s.resolvePostOptions(r, username, threadURL)
	form.UseUplift = useUplift
	// どんぐりチェックボックス (WishList 12) も同じ扱いや:
	// フォームが出したときだけ存在して、出したのに欄が無いのは
	// 読み手がチェックを外したということや
	form.UseDonguri = useDonguri
	if strings.TrimSpace(form.Message) == "" {
		form.Notice = "本文入れてや"
		s.renderPostForm(w, r, form)
		return
	}

	result, err := poster.PostWithOptions(r.Context(), threadURL, form.Name, form.Mail, form.Message,
		post.PostOptions{NoUplift: !useUplift, NoDonguri: !useDonguri})
	if err != nil {
		log.Printf("書き込み送信あかんかったわ %s: %v", threadURL, err)
		form.Notice = "投稿送れんかったわ（通信エラー等や）。時間おいてもう一回やってや"
		s.renderPostForm(w, r, form)
		return
	}
	s.renderPostOutcome(w, r, username, result, &form)
}

// handlePostConfirm は、読み手がボタンを押したときに中継
// された確認を送信するやつや。トークンは板が出した正確な
// 欄の代表で、書き込みモジュールがサーバー側に保持しとるで
func (s *Server) handlePostConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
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
	if pc, ok := poster.(postConfirmer); ok {
		result, err = pc.ConfirmPost(r.Context(), token)
	} else {
		result, err = poster.Confirm(r.Context(), token)
	}
	if err != nil {
		log.Printf("書き込み確認の送信あかんかったわ: %v", err)
		s.renderPostResult(w, r, postResultData{Message: "確認の送信に失敗したわ（通信エラー等や）"})
		return
	}
	s.renderPostOutcome(w, r, username, result, nil)
}

// renderPostOutcome は分類済みの書き込み結果を1つ描くやつや:
// 成功したらスレ画面に戻る (再取得するから新しいレスはそこに
// ある)、確認なら中継ページを描いて、エラーなら送信値がまだ
// 分かっとる間は (新規送信) その値で書き込みフォームを描き
// 直して、分からん場合は (確認の送信 — 欄は設計上サーバー側に
// 残っとる) 結果ページを描くで
func (s *Server) renderPostOutcome(w http.ResponseWriter, r *http.Request, username string, result *post.Result, form *postFormData) {
	switch result.Kind {
	case post.KindSuccess:
		s.recordPostHistory(r.Context(), username, result, form)
		http.Redirect(w, r, "/thread?url="+url.QueryEscape(result.ThreadURL), http.StatusSeeOther)
	case post.KindConfirmation:
		title := result.ThreadURL
		if form != nil {
			title = form.Title
		}
		w.Header().Set("Content-Security-Policy", confirmPageCSP)
		data := postConfirmData{
			Title:     title,
			URL:       result.ThreadURL,
			Message:   result.Message,
			AppHeader: s.appHeader(r),
			FontStyle: s.fontStyle(r.Context()),
			Theme:     s.themeName(r.Context()),
			CSRFToken: csrfTokenFromContext(r),
		}
		if result.Confirmation != nil {
			data.BodyHTML = template.HTML(result.Confirmation.BodyHTML)
			data.Token = result.Confirmation.Token
			data.SubmitLabel = result.Confirmation.SubmitLabel
		}
		renderHTML(w, http.StatusOK, false, postConfirmTmpl, data, "書き込み確認画面描けんかったわ")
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

// recordPostHistory は書き込み成功を書き込み履歴へ残すやつや
// (WishList 18)。タイトルはフォームが持っとったらそっち、
// 確認経由 (form が nil) は保存済みスレから取る。抜粋は送った
// 本文の先頭 100 文字だけや。履歴の失敗で書き込み自体を
// 壊したらあかんから、エラーはログだけや
func (s *Server) recordPostHistory(ctx context.Context, username string, result *post.Result, form *postFormData) {
	title := ""
	if form != nil {
		title = form.Title
	}
	if title == "" {
		if record, found, err := s.store.GetThread(ctx, username, result.ThreadURL); err == nil && found {
			title = record.Title
		}
	}
	if err := s.store.RecordPost(ctx, username, result.ThreadURL, title, excerptOf(result.PostedBody)); err != nil {
		log.Printf("書き込み履歴残せんかったわ %s: %v", result.ThreadURL, err)
	}
}

// postTarget は書き込みリクエストの対象を検証するやつや:
// 書き込みが有効で、スレが読み手の保存済みお気に入りの1つ
// やないとあかん — viewer と同じガードやから、このエンド
// ポイントが任意スレへの書き込みプロキシにはならへん。
// 失敗は自分で描いて、進めてええかどうかを返すで
func (s *Server) postTarget(w http.ResponseWriter, r *http.Request, username, threadURL string) (title string, poster threadPoster, ok bool) {
	poster = s.posterFor(username)
	if poster == nil {
		s.renderPostUnavailable(w, r)
		return "", nil, false
	}
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return "", nil, false
	}
	record, found, err := s.store.GetThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("書き込み: スレ取れんかったわ: %v", err)
		return "", nil, false
	}
	if !found {
		http.NotFound(w, r)
		return "", nil, false
	}
	if !post.PostableThreadURL(threadURL) {
		s.renderPostUnsupported(w, r)
		return "", nil, false
	}
	if record.Title != "" {
		return record.Title, poster, true
	}
	return threadURL, poster, true
}

func (s *Server) renderPostForm(w http.ResponseWriter, r *http.Request, data postFormData) {
	// 呼び出し側やなくここで導くから、フォームのどの描画
	// (初回表示、エラー再表示、結果の再表示) でも UPLIFT・
	// どんぐりのチェックボックスは同じ条件で出るんや
	data.ShowUplift = s.upliftCheckboxOffered(usernameFromContext(r.Context()), data.URL)
	data.ShowDonguri = s.donguriCheckboxOffered(usernameFromContext(r.Context()), data.URL)
	data.AppHeader = s.appHeader(r)
	data.FontStyle = s.fontStyle(r.Context())
	data.Theme = s.themeName(r.Context())
	data.CSRFToken = csrfTokenFromContext(r)
	renderHTML(w, http.StatusOK, false, postFormTmpl, data, "書き込みフォーム描けんかったわ")
}

func (s *Server) renderPostResult(w http.ResponseWriter, r *http.Request, data postResultData) {
	data.AppHeader = s.appHeader(r)
	data.FontStyle = s.fontStyle(r.Context())
	data.Theme = s.themeName(r.Context())
	renderHTML(w, http.StatusOK, false, postResultTmpl, data, "書き込み結果画面描けんかったわ")
}

func (s *Server) renderPostUnsupported(w http.ResponseWriter, r *http.Request) {
	renderHTML(w, http.StatusBadRequest, false, postResultTmpl, postResultData{
		Message:   "この掲示板の形式には書き込み対応しとらんのや",
		AppHeader: s.appHeader(r),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}, "書き込み非対応画面描けんかったわ")
}

func (s *Server) renderPostUnavailable(w http.ResponseWriter, r *http.Request) {
	renderHTML(w, http.StatusServiceUnavailable, false, postResultTmpl, postResultData{
		Message:   "書き込みはこのサーバーでは使えんのや",
		AppHeader: s.appHeader(r),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}, "書き込み無効画面描けんかったわ")
}
