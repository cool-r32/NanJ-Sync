package app

import (
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
)

// 新規スレ立ての WebUI。書き込みフォーム (posting.go) の板版で、
// 対象がお気に入りスレではなく板トップ URL になる。返信と同じく、
// UPLIFT・どんぐりのチェックボックス（初回既定 OFF、ユーザーごとの
// 前回選択を復元）と確認フローがある。
// スレ立ての送信そのものは pkg/post の CreateThread が担う。

type newThreadFormData struct {
	BoardURL string
	Board    string
	Host     string
	Subject  string
	Name                string
	Mail                string
	Message             string
	DefaultAction       string
	AppliedDefaultScope string
	HasBoardDefault     bool
	Notice              string
	Detail   string
	// ShowUplift は「UPLIFT で書き込むで」チェックボックスを
	// 出すかどうか: 会員が設定済みの 5ch 板のときだけ。
	// UseUplift はチェックボックスの状態 — 初回既定は OFF で、
	// GET 時はユーザーごとの前回選択を復元し、エラー再表示では
	// その回の送信値を保持する。
	ShowUplift bool
	UseUplift  bool
	// ShowDonguri は「どんぐりで書き込むで」チェックボックスを
	// 出すかどうか: 警備員●が設定済みの 5ch 板のときだけ。
	// UseDonguri はチェックボックスの状態 — 初回既定は OFF で、
	// GET 時はユーザーごとの前回選択を復元し、エラー再表示では
	// その回の送信値を保持する。
	ShowDonguri        bool
	UseDonguri         bool
	BrowserCredentials bool
	DailyPostLimit     int
	DailyPostCount     int
	DailyRemain        int
	DailyLimitReached  bool
	AppHeader          template.HTML
	FontStyle          template.HTML
	Theme              string
	CSRFToken          string
}

//go:embed templates/newthread_form.html
var rawNewThreadFormTmpl string

var newThreadFormTmpl = template.Must(template.New("new-thread-form").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(buildNewThreadFormTemplate()))

func buildNewThreadFormTemplate() string {
	tmpl := normalizeLF(rawNewThreadFormTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	return replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
}

type newThreadConfirmData struct {
	Subject     string
	BoardURL    string
	Message     string
	BodyHTML    template.HTML
	Token       string
	SubmitLabel string
	AppHeader   template.HTML
	FontStyle   template.HTML
	Theme       string
	CSRFToken   string
}

//go:embed templates/newthread_confirm.html
var rawNewThreadConfirmTmpl string

var newThreadConfirmTmpl = template.Must(template.New("new-thread-confirm").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(buildNewThreadConfirmTemplate()))

func buildNewThreadConfirmTemplate() string {
	tmpl := normalizeLF(rawNewThreadConfirmTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	return replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
}

// handleNewThread は板の新規スレ立てフォーム (GET) と送信 (POST)
// を担当する。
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
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	isEnv, ok := s.checkPostAccessOrRender(w, r, username)
	if !ok {
		return
	}
	boardURL := strings.TrimSpace(r.URL.Query().Get("board"))
	nextURL := strings.TrimSpace(r.URL.Query().Get("next"))
	// 次スレ (WishList 17) のときは板が無ければ元スレから導く。
	// したらば URL は ParseThreadURL で誤パースしないよう先に弾く。
	if boardURL == "" && nextURL != "" {
		if dat.IsShitarabaURL(nextURL) || dat.IsShitarabaHost(nextURL) {
			s.renderPostUnsupported(w, r)
			return
		}
		if loc, ok := dat.ParseThreadURL(nextURL); ok {
			boardURL = loc.BoardURL()
		}
	}
	loc, _, ok := s.newThreadTarget(w, r, isEnv, username, boardURL)
	if !ok {
		return
	}
	useUplift, useDonguri := s.loadPostToggleDefaults(r.Context(), isEnv, username, boardURL)
	form := newThreadFormData{
		BoardURL: boardURL, Board: loc.Board, Host: loc.Host,
		UseUplift: useUplift, UseDonguri: useDonguri,
		DefaultAction: postDefaultActionKeep,
	}
	if resolved, err := s.store.ResolvePostDefaultForNewThread(r.Context(), username, boardURL, nextURL); err == nil {
		form.Name = resolved.Name
		form.Mail = resolved.Mail
		form.AppliedDefaultScope = string(resolved.AppliedScope)
		form.HasBoardDefault = resolved.HasBoardDefault
	} else {
		log.Printf("スレ立て: 名前・メール既定値取れんかったわ %s: %v", boardURL, err)
	}
	// 次スレのときは元スレから下書きを入れる (タイトルを 1 つ
	// 進めて、>>1 をコピーし、末尾に元スレのタイトルと URL)。
	if nextURL != "" {
		form.Subject, form.Message, form.Notice = s.nextThreadPrefill(r.Context(), username, nextURL)
	}
	s.renderNewThreadForm(w, r, http.StatusOK, isEnv, form)
}

func (s *Server) handleNewThreadSubmit(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	isEnv, ok := s.checkPostAccessOrRender(w, r, username)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if !isEnv {
		unlock := s.lockUserPost(username)
		defer unlock()
		if !s.checkDailyPostLimit(w, r, username) {
			return
		}
	}
	boardURL := strings.TrimSpace(r.FormValue("board"))
	loc, poster, ok := s.newThreadTarget(w, r, isEnv, username, boardURL)
	if !ok {
		return
	}
	defaultAction := normalizePostDefaultAction(r.FormValue("default_action"))
	form := newThreadFormData{
		BoardURL: boardURL, Board: loc.Board, Host: loc.Host,
		Subject:       r.FormValue("subject"),
		Name:          r.FormValue("name"),
		Mail:          r.FormValue("mail"),
		Message:       r.FormValue("message"),
		DefaultAction: defaultAction,
	}
	opts, useUplift, useDonguri, credErr := s.buildBrowserPostOptions(r, isEnv, username, boardURL)
	form.UseUplift = useUplift
	form.UseDonguri = useDonguri
	if credErr != "" {
		form.Notice = credErr
		s.renderNewThreadForm(w, r, http.StatusBadRequest, isEnv, form)
		return
	}
	if msg := validatePostDefaultSubmission(defaultAction, form.Name, form.Mail); msg != "" {
		form.Notice = msg
		s.renderNewThreadForm(w, r, http.StatusBadRequest, isEnv, form)
		return
	}
	if strings.TrimSpace(form.Subject) == "" {
		form.Notice = "タイトル入れてや"
		s.renderNewThreadForm(w, r, http.StatusOK, isEnv, form)
		return
	}
	if strings.TrimSpace(form.Message) == "" {
		form.Notice = "本文入れてや"
		s.renderNewThreadForm(w, r, http.StatusOK, isEnv, form)
		return
	}
	opts.DefaultAction = defaultAction
	s.savePostToggleChoices(r.Context(), isEnv, username, boardURL, r)

	result, err := poster.CreateThread(r.Context(), boardURL, form.Subject, form.Name, form.Mail, form.Message, opts)
	if err != nil {
		log.Printf("スレ立て送信あかんかったわ %s: %v", boardURL, err)
		form.Notice = "スレ立て送れんかったわ（通信エラー等や）。時間おいてもう一回やってや"
		s.renderNewThreadForm(w, r, http.StatusOK, isEnv, form)
		return
	}
	s.renderNewThreadOutcome(w, r, isEnv, username, boardURL, result, &form)
}

// handleNewThreadConfirm は、読み手がボタンを押したときに中継
// されたスレ立て確認を送信する。
func (s *Server) handleNewThreadConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	isEnv, ok := s.checkPostAccessOrRender(w, r, username)
	if !ok {
		return
	}
	if !isEnv {
		unlock := s.lockUserPost(username)
		defer unlock()
		if !s.checkDailyPostLimit(w, r, username) {
			return
		}
	}
	poster := s.posterFor(username)
	if poster == nil {
		// checkPostAccessOrRender 通過後に管理者の post_disable と競合した場合の防御。
		s.renderPostForbidden(w, r)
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
	s.renderNewThreadOutcome(w, r, isEnv, username, result.ThreadURL, result, nil)
}

// renderNewThreadOutcome は分類済みのスレ立て結果を1つ描く:
// 成功したら新しいスレ画面に遷移し、確認なら中継ページを描き、
// エラーなら送信値がまだ分かっている間は (新規送信) その値で
// フォームを描き直し、分からない場合は (確認の送信) 結果ページを
// 描く。renderPostOutcome のスレ立て版 — 戻り先が板のため
// テンプレートが別になっている。
func (s *Server) renderNewThreadOutcome(w http.ResponseWriter, r *http.Request, isEnv bool, username, boardURL string, result *post.Result, form *newThreadFormData) {
	switch result.Kind {
	case post.KindSuccess:
		// 書き込み履歴へ残す。確認経由 (form が nil) のときは
		// 保存済みスレが無いため、Result.Subject (スレタイ) を
		// 使う — 返信の確認経由は保存済みスレから取るが、
		// 新規スレにはそれが無いため。
		title := result.Subject
		if form != nil {
			title = form.Subject
		}
		// 新規スレ立ての最初のレスは必ず 1 番として記録する。
		s.recordPostHistoryWithNumber(r.Context(), r, username, result, &postFormData{Title: title}, 1)
		// 立てたスレはお気に入りに無ければ viewer が 404 を返す
		// ため、成功したらその場でお気に入りに登録する
		// (板ページの追加と同じ AddThread、★組、立てた直後で 1 レス)。
		// 登録できなくてもリダイレクトはする (板ページから追加できる)
		// — ログだけ残す。
		if _, err := s.store.AddThread(r.Context(), username, result.ThreadURL, title, "★", 1); err != nil {
			log.Printf("立てたスレのお気に入り登録できんかったわ %s: %v", result.ThreadURL, err)
		}
		action := result.DefaultAction
		postedName := result.PostedName
		postedMail := result.PostedMail
		origBoardURL := result.BoardURL
		if origBoardURL == "" {
			origBoardURL = boardURL
		}
		if form != nil {
			action = form.DefaultAction
			postedName = form.Name
			postedMail = form.Mail
			origBoardURL = boardURL
		}
		s.applyPostDefaultOutcome(r.Context(), username, action, result.ThreadURL, origBoardURL, title, postedName, postedMail)
		http.Redirect(w, r, "/thread?url="+url.QueryEscape(result.ThreadURL), http.StatusSeeOther)
	case post.KindConfirmation:
		subject := result.Subject
		if form != nil {
			subject = form.Subject
		}
		w.Header().Set("Content-Security-Policy", confirmPageCSP)
		data := newThreadConfirmData{
			Subject:   subject,
			BoardURL:  boardURL,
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
		renderHTML(w, http.StatusOK, true, newThreadConfirmTmpl, data, "スレ立て確認画面描けんかったわ")
	default:
		if form != nil {
			form.Notice = result.Message
			form.Detail = result.Detail
			s.renderNewThreadForm(w, r, http.StatusOK, isEnv, *form)
			return
		}
		s.renderPostResult(w, r, postResultData{
			Message: result.Message,
			Detail:  result.Detail,
		})
	}
}

// newThreadTarget はスレ立てリクエストの対象を検証する:
// 書き込みが有効で、板が 5ch の板トップ URL の形でなければならない。
// 返信の postTarget と違って、お気に入りスレの存在は不要 —
// 板そのものはお気に入り登録の対象ではないため。失敗は自身で
// 描き、進めてよいかどうかを返す。
func (s *Server) newThreadTarget(w http.ResponseWriter, r *http.Request, isEnv bool, username, boardURL string) (dat.Location, threadPoster, bool) {
	poster := s.posterFor(username)
	if poster == nil {
		if !isEnv {
			// checkPostAccessOrRender 通過後に管理者の post_disable と競合した場合の防御。
			s.renderPostForbidden(w, r)
		} else {
			s.renderPostUnavailable(w, r)
		}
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

func (s *Server) renderNewThreadForm(w http.ResponseWriter, r *http.Request, status int, isEnv bool, data newThreadFormData) {
	username := usernameFromContext(r.Context())
	data.DefaultAction = normalizePostDefaultAction(data.DefaultAction)
	if !data.HasBoardDefault && s.store != nil {
		if resolved, err := s.store.ResolvePostDefaultForNewThread(r.Context(), username, data.BoardURL, ""); err == nil {
			data.HasBoardDefault = resolved.HasBoardDefault
		}
	}
	if isEnv {
		data.ShowUplift = s.upliftCheckboxOffered(username, data.BoardURL)
		data.ShowDonguri = s.donguriCheckboxOffered(username, data.BoardURL)
	} else {
		data.BrowserCredentials = !dat.IsShitarabaURL(data.BoardURL) && !dat.IsShitarabaHost(data.BoardURL)
		data.DailyPostLimit, data.DailyPostCount, data.DailyRemain, data.DailyLimitReached = s.dailyPostQuota(r.Context(), false, username)
	}
	data.AppHeader = s.appHeader(r)
	data.FontStyle = s.fontStyle(r.Context())
	data.Theme = s.themeName(r.Context())
	data.CSRFToken = csrfTokenFromContext(r)
	renderHTML(w, status, true, newThreadFormTmpl, data, "スレ立てフォーム描けんかったわ")
}
