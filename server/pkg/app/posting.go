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
	"github.com/romtenma/monasync/pkg/store"
)

// 書き込みエンドポイントは WebUI から板 (5ch と したらば) への
// 唯一の書き込みパス。プロトコル処理はすべて pkg/post に
// ある (bbs.cgi / write.cgi のフォーム、Shift_JIS / EUC-JP、
// クッキー、確認フロー); ここのハンドラは、対象が読み手自身の
// お気に入りの1つかを確認し、フォーム値を渡して結果を
// 描くだけ。書き込みが有効になるのは書き込みモジュールが有効な
// ときだけ — 無い場合はこのエンドポイントだけが無効に
// なり、他には何も影響しない。書き込みサービスは
// ユーザー別 (WishList 06): cookie jar も UPLIFT・どんぐり
// 資格もユーザーごとに分かれているため、確認トークンも自身の
// サービスの中でしか通用しない。

type postFormData struct {
	Title   string
	URL     string
	Name                string
	Mail                string
	Message             string
	DefaultAction       string
	AppliedDefaultScope string
	HasThreadDefault    bool
	HasBoardDefault     bool
	Notice              string
	Detail  string
	// ShowUplift は「UPLIFT で書き込むで」チェックボックスを
	// 出すかどうか: 会員が設定済みの 5ch 対象のときだけ。
	// UseUplift はチェックボックスの状態 — 初回既定は OFF で、
	// GET 時はユーザーごとの前回選択を復元し、エラー再表示では
	// その回の送信値を保持する。
	ShowUplift bool
	UseUplift  bool
	// ShowDonguri は「どんぐりで書き込むで」チェックボックスを
	// 出すかどうか: 警備員●が設定済みの 5ch 対象のときだけ。
	// UseDonguri はチェックボックスの状態 — 初回既定は OFF で、
	// GET 時はユーザーごとの前回選択を復元し、エラー再表示では
	// その回の送信値を保持する。
	ShowDonguri bool
	UseDonguri  bool
	// BrowserCredentials は解禁された一般 DB ユーザーの 5ch 投稿時に true となり、
	// UPLIFT・どんぐりのブラウザ側入力欄（既定 OFF・非保存）を表示する。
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
	URL       string // スレ URL。不明なとき (トークン期限切れ) は ""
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
// 送信 (POST) を担当する。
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
	isEnv, ok := s.checkPostAccessOrRender(w, r, username)
	if !ok {
		return
	}
	threadURL := strings.TrimSpace(r.URL.Query().Get("url"))
	title, _, ok := s.postTarget(w, r, isEnv, username, threadURL)
	if !ok {
		return
	}
	useUplift, useDonguri := s.loadPostToggleDefaults(r.Context(), isEnv, username, threadURL)
	form := postFormData{Title: title, URL: threadURL, UseUplift: useUplift, UseDonguri: useDonguri, DefaultAction: postDefaultActionKeep}
	if resolved, err := s.store.ResolvePostDefaultForThread(r.Context(), username, threadURL); err == nil {
		form.Name = resolved.Name
		form.Mail = resolved.Mail
		form.AppliedDefaultScope = string(resolved.AppliedScope)
		form.HasThreadDefault = resolved.HasThreadDefault
		form.HasBoardDefault = resolved.HasBoardDefault
	} else {
		log.Printf("書き込み: 名前・メール既定値取れんかったわ %s: %v", threadURL, err)
	}
	// 返信 (WishList 14): ?reply=N で本文欄に >>N を、&quote=1
	// なら参照レスの本文を "> " 付きで足して開く。N が範囲外や
	// DAT が取得できないときは replyPrefill がエラーを描き、
	// フォームは出さない。
	if replyParam := strings.TrimSpace(r.URL.Query().Get("reply")); replyParam != "" {
		message, ok := s.replyPrefill(w, r, threadURL, replyParam, r.URL.Query().Get("quote") == "1")
		if !ok {
			return
		}
		form.Message = message
	}
	s.renderPostForm(w, r, http.StatusOK, isEnv, form)
}

// replyPrefill は返信プリフィルの本文を作る (WishList 14):
// >>N のみ、または quote なら >>N + 参照レスの本文を "> " 付きで返す。
// 参照レスの本文は DAT から取る (viewer と同じ Fetch 経路)。
// N が数字でない・1 未満・スレに無い番号のときは 400、DAT が
// 取得できないときは 502、DAT 自体が無効なサーバーでは 503 を描いて
// false を返す。UPLIFT・どんぐりのチェックボックスや確認
// フローには触らない (プリフィルは本文の初期値のみ)。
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
// どうかを返す (WishList 08): 会員が設定済みで、対象が
// 5ch スレでなければならない — UPLIFT は 5ch の会員制度であり、
// したらばの書き込みには一切適用されない。チェックボックスが
// 出ないときは、フォームにその痕跡は一切無く、書き込みの
// 振る舞いはその選択肢が存在する前とまったく同じ。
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

// loadPostToggleDefaults は初回フォーム表示（GET）時のチェックボックス初期値を返す。
// 一般 DB ユーザーは常に OFF（settings を参照しない）。.env アカウントは提示対象のみ
// ユーザー別の記憶値を読み出し、未設定または読み出しエラー時は OFF とする。
func (s *Server) loadPostToggleDefaults(ctx context.Context, isEnv bool, username, targetURL string) (useUplift, useDonguri bool) {
	if !isEnv || s.store == nil || username == "" {
		return false, false
	}
	if s.upliftCheckboxOffered(username, targetURL) {
		v, err := s.store.PostUseUplift(ctx, username)
		if err != nil {
			log.Printf("書き込み: UPLIFT 選択状態取れんかったわ: %v", err)
		} else {
			useUplift = v
		}
	}
	if s.donguriCheckboxOffered(username, targetURL) {
		v, err := s.store.PostUseDonguri(ctx, username)
		if err != nil {
			log.Printf("書き込み: どんぐり選択状態取れんかったわ: %v", err)
		} else {
			useDonguri = v
		}
	}
	return useUplift, useDonguri
}

// savePostToggleChoices は事前検証通過後の掲示板送信直前に、提示されているチェックボックスの
// 選択状態のみをユーザー別に記憶する。resolvePostOptions が未提示時に返す true を
// 保存しないよう、提示可否を個別に確認したうえでフォーム値を読み取る。
func (s *Server) savePostToggleChoices(ctx context.Context, isEnv bool, username, targetURL string, r *http.Request) {
	if !isEnv || s.store == nil || username == "" || r == nil {
		return
	}
	if s.upliftCheckboxOffered(username, targetURL) {
		if err := s.store.SetPostUseUplift(ctx, username, r.FormValue("uplift") == "1"); err != nil {
			log.Printf("書き込み: UPLIFT 選択状態保存できんかったわ: %v", err)
		}
	}
	if s.donguriCheckboxOffered(username, targetURL) {
		if err := s.store.SetPostUseDonguri(ctx, username, r.FormValue("donguri") == "1"); err != nil {
			log.Printf("書き込み: どんぐり選択状態保存できんかったわ: %v", err)
		}
	}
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

func (s *Server) checkPostAccessOrRender(w http.ResponseWriter, r *http.Request, username string) (isEnv bool, ok bool) {
	isEnv, allowed, unavailable, err := s.postAccess(r.Context(), username)
	if err != nil {
		log.Printf("書き込み権限確認でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return false, false
	}
	if unavailable {
		s.renderPostUnavailable(w, r)
		return false, false
	}
	if !allowed {
		s.renderPostForbidden(w, r)
		return false, false
	}
	return isEnv, true
}

func (s *Server) checkDailyPostLimit(w http.ResponseWriter, r *http.Request, username string) bool {
	count, err := s.store.CountTodayPostHistory(r.Context(), username)
	if err != nil {
		log.Printf("書き込み上限カウントでエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return false
	}
	if count >= store.UnlockedUserDailyPostLimit {
		s.renderPostDailyLimit(w, r)
		return false
	}
	return true
}

func (s *Server) buildBrowserPostOptions(r *http.Request, isEnv bool, username, targetURL string) (opts post.PostOptions, useUplift, useDonguri bool, errMsg string) {
	if isEnv {
		useUplift, useDonguri = s.resolvePostOptions(r, username, targetURL)
		return post.PostOptions{NoUplift: !useUplift, NoDonguri: !useDonguri}, useUplift, useDonguri, ""
	}
	if dat.IsShitarabaURL(targetURL) || dat.IsShitarabaHost(targetURL) {
		return post.PostOptions{StrictCredentials: true, NoUplift: true, NoDonguri: true}, false, false, ""
	}
	useUplift = r.FormValue("uplift") == "1"
	useDonguri = r.FormValue("donguri") == "1"
	opts = post.PostOptions{
		StrictCredentials: true,
		NoUplift:          !useUplift,
		NoDonguri:         !useDonguri,
	}
	if useUplift {
		uEmail := strings.TrimSpace(r.FormValue("uplift_email"))
		uPass := r.FormValue("uplift_password")
		uSID := strings.TrimSpace(r.FormValue("uplift_sid"))
		if uSID == "" && (uEmail == "" || uPass == "") {
			return opts, useUplift, useDonguri, "UPLIFT で書くにはメールアドレスとパスワード、または SID を入れてや"
		}
		if uSID != "" && !post.ValidCookieTokenValue(uSID) {
			return opts, useUplift, useDonguri, "UPLIFT SID の形式が不正やで"
		}
		opts.EphemeralUplift = &post.UpliftConfig{
			Email:    uEmail,
			Password: uPass,
			SID:      uSID,
		}
	}
	if useDonguri {
		dEmail := strings.TrimSpace(r.FormValue("donguri_email"))
		dPass := r.FormValue("donguri_password")
		dAcorn := strings.TrimSpace(r.FormValue("donguri_acorn"))
		if dAcorn == "" && (dEmail == "" || dPass == "") {
			return opts, useUplift, useDonguri, "どんぐりで書くにはメールアドレスとパスワード、または acorn を入れてや"
		}
		if dAcorn != "" && !post.ValidCookieTokenValue(dAcorn) {
			return opts, useUplift, useDonguri, "どんぐり acorn の形式が不正やで"
		}
		opts.EphemeralDonguri = &post.DonguriConfig{
			Email:    dEmail,
			Password: dPass,
			Acorn:    dAcorn,
		}
	}
	return opts, useUplift, useDonguri, ""
}

func (s *Server) dailyPostQuota(ctx context.Context, isEnv bool, username string) (limit, count, remain int, reached bool) {
	if isEnv || s.store == nil {
		return 0, 0, 0, false
	}
	limit = store.UnlockedUserDailyPostLimit
	var err error
	count, err = s.store.CountTodayPostHistory(ctx, username)
	if err != nil {
		log.Printf("書き込み件数取得でエラーや: %v", err)
		count = 0
	}
	remain = limit - count
	if remain < 0 {
		remain = 0
	}
	return limit, count, remain, count >= limit
}

func (s *Server) handlePostSubmit(w http.ResponseWriter, r *http.Request) {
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
	threadURL := strings.TrimSpace(r.FormValue("url"))
	if !isEnv {
		unlock := s.lockUserPost(username)
		defer unlock()
		if !s.checkDailyPostLimit(w, r, username) {
			return
		}
	}
	title, poster, ok := s.postTarget(w, r, isEnv, username, threadURL)
	if !ok {
		return
	}
	defaultAction := normalizePostDefaultAction(r.FormValue("default_action"))
	form := postFormData{
		Title:         title,
		URL:           threadURL,
		Name:          r.FormValue("name"),
		Mail:          r.FormValue("mail"),
		Message:       r.FormValue("message"),
		DefaultAction: defaultAction,
	}
	opts, useUplift, useDonguri, credErr := s.buildBrowserPostOptions(r, isEnv, username, threadURL)
	form.UseUplift = useUplift
	form.UseDonguri = useDonguri
	if credErr != "" {
		form.Notice = credErr
		s.renderPostForm(w, r, http.StatusBadRequest, isEnv, form)
		return
	}
	if msg := validatePostDefaultSubmission(defaultAction, form.Name, form.Mail); msg != "" {
		form.Notice = msg
		s.renderPostForm(w, r, http.StatusBadRequest, isEnv, form)
		return
	}
	if strings.TrimSpace(form.Message) == "" {
		form.Notice = "本文入れてや"
		s.renderPostForm(w, r, http.StatusOK, isEnv, form)
		return
	}
	opts.DefaultAction = defaultAction
	s.savePostToggleChoices(r.Context(), isEnv, username, threadURL, r)

	result, err := poster.PostWithOptions(r.Context(), threadURL, form.Name, form.Mail, form.Message, opts)
	if err != nil {
		log.Printf("書き込み送信あかんかったわ %s: %v", threadURL, err)
		form.Notice = "投稿送れんかったわ（通信エラー等や）。時間おいてもう一回やってや"
		s.renderPostForm(w, r, http.StatusOK, isEnv, form)
		return
	}
	s.renderPostOutcome(w, r, isEnv, username, result, &form)
}

// handlePostConfirm は、読み手がボタンを押したときに中継
// された確認を送信する。トークンは板が出した正確な
// 欄の代表で、書き込みモジュールがサーバー側に保持している。
func (s *Server) handlePostConfirm(w http.ResponseWriter, r *http.Request) {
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
	s.renderPostOutcome(w, r, isEnv, username, result, nil)
}

// renderPostOutcome は分類済みの書き込み結果を1つ描く:
// 成功したらスレ画面に戻る (再取得するため新しいレスはそこに
// ある)、確認なら中継ページを描き、エラーなら送信値がまだ
// 分かっている間は (新規送信) その値で書き込みフォームを描き
// 直し、分からない場合は (確認の送信 — 欄は設計上サーバー側に
// 残っている) 結果ページを描く。
func (s *Server) renderPostOutcome(w http.ResponseWriter, r *http.Request, isEnv bool, username string, result *post.Result, form *postFormData) {
	switch result.Kind {
	case post.KindSuccess:
		prevCachedLast := s.cachedLastPostNumber(r.Context(), result.ThreadURL)
		postNum, freshRes := s.refreshThreadAfterPost(r.Context(), username, result.ThreadURL, result.PostedBody, prevCachedLast)
		s.recordPostHistoryWithNumber(r.Context(), r, username, result, form, postNum)
		action := result.DefaultAction
		postedName := result.PostedName
		postedMail := result.PostedMail
		threadTitle := ""
		if form != nil {
			action = form.DefaultAction
			postedName = form.Name
			postedMail = form.Mail
			threadTitle = form.Title
		} else if rec, found, gerr := s.store.GetThread(r.Context(), username, result.ThreadURL); gerr == nil && found {
			threadTitle = rec.Title
		}
		s.applyPostDefaultOutcome(r.Context(), username, action, result.ThreadURL, "", threadTitle, postedName, postedMail)
		if freshRes != nil && freshRes.Thread != nil {
			ownNums, oerr := s.store.ListUserThreadPostNumbers(r.Context(), username, result.ThreadURL)
			if oerr != nil {
				log.Printf("書き込み後の返信検出: 自分のレス番号取得失敗 %s: %v", result.ThreadURL, oerr)
			}
			var ngSnap replyNGSnapshot
			if len(ownNums) > 0 {
				ngSnap = s.loadReplyNGSnapshot(r.Context(), username)
			}
			s.updateThreadRepliesFromDAT(r.Context(), username, result.ThreadURL, freshRes.Thread.Posts, ownNums, ngSnap)
		}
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
		renderHTML(w, http.StatusOK, true, postConfirmTmpl, data, "書き込み確認画面描けんかったわ")
	default:
		if form != nil {
			form.Notice = result.Message
			form.Detail = result.Detail
			s.renderPostForm(w, r, http.StatusOK, isEnv, *form)
			return
		}
		s.renderPostResult(w, r, postResultData{
			URL:     result.ThreadURL,
			Message: result.Message,
			Detail:  result.Detail,
		})
	}
}

// recordPostHistory は書き込み成功をレス番号未確定（0）で書き込み履歴へ残す互換入口。
func (s *Server) recordPostHistory(ctx context.Context, r *http.Request, username string, result *post.Result, form *postFormData) {
	s.recordPostHistoryWithNumber(ctx, r, username, result, form, 0)
}

// recordPostHistoryWithNumber は書き込み成功を確定済みレス番号付きで書き込み履歴へ残す。
// タイトルはフォームが持っていればそちら、確認経由 (form が nil) は保存済みスレから取る。
// 抜粋は送った本文の先頭 100 文字のみ。IP は (*Server).clientIPKey で全書き込みに記録する。
// 履歴の失敗で書き込み自体を壊してはならないため、エラーはログ出力のみ行う。
func (s *Server) recordPostHistoryWithNumber(ctx context.Context, r *http.Request, username string, result *post.Result, form *postFormData, postNumber int) {
	title := ""
	if form != nil {
		title = form.Title
	}
	if title == "" {
		if record, found, err := s.store.GetThread(ctx, username, result.ThreadURL); err == nil && found {
			title = record.Title
		}
	}
	ip := ""
	if r != nil {
		ip = s.clientIPKey(r)
	}
	if err := s.store.RecordPostWithMeta(ctx, username, result.ThreadURL, title, excerptOf(result.PostedBody), ip, postNumber); err != nil {
		log.Printf("書き込み履歴残せんかったわ %s: %v", result.ThreadURL, err)
	}
}

// postTarget は書き込みリクエストの対象を検証する:
// 書き込みが有効で、スレが読み手の保存済みお気に入りの1つ
// でなければならない — viewer と同じガードのため、このエンド
// ポイントが任意スレへの書き込みプロキシにはならない。
// 失敗は自身で描き、進めてよいかどうかを返す。
func (s *Server) postTarget(w http.ResponseWriter, r *http.Request, isEnv bool, username, threadURL string) (title string, poster threadPoster, ok bool) {
	poster = s.posterFor(username)
	if poster == nil {
		if !isEnv {
			// checkPostAccessOrRender 通過後に管理者の post_disable と競合した場合の防御。
			s.renderPostForbidden(w, r)
		} else {
			s.renderPostUnavailable(w, r)
		}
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

func (s *Server) renderPostForm(w http.ResponseWriter, r *http.Request, status int, isEnv bool, data postFormData) {
	username := usernameFromContext(r.Context())
	data.DefaultAction = normalizePostDefaultAction(data.DefaultAction)
	if !data.HasThreadDefault && !data.HasBoardDefault && s.store != nil {
		if resolved, err := s.store.ResolvePostDefaultForThread(r.Context(), username, data.URL); err == nil {
			data.HasThreadDefault = resolved.HasThreadDefault
			data.HasBoardDefault = resolved.HasBoardDefault
		}
	}
	if isEnv {
		data.ShowUplift = s.upliftCheckboxOffered(username, data.URL)
		data.ShowDonguri = s.donguriCheckboxOffered(username, data.URL)
	} else {
		data.BrowserCredentials = !dat.IsShitarabaURL(data.URL) && !dat.IsShitarabaHost(data.URL)
		data.DailyPostLimit, data.DailyPostCount, data.DailyRemain, data.DailyLimitReached = s.dailyPostQuota(r.Context(), false, username)
	}
	data.AppHeader = s.appHeader(r)
	data.FontStyle = s.fontStyle(r.Context())
	data.Theme = s.themeName(r.Context())
	data.CSRFToken = csrfTokenFromContext(r)
	renderHTML(w, status, true, postFormTmpl, data, "書き込みフォーム描けんかったわ")
}

// renderPostResult は書き込み系専用の結果画面を Cache-Control: no-store 付きで描く。
func (s *Server) renderPostResult(w http.ResponseWriter, r *http.Request, data postResultData) {
	data.AppHeader = s.appHeader(r)
	data.FontStyle = s.fontStyle(r.Context())
	data.Theme = s.themeName(r.Context())
	renderHTML(w, http.StatusOK, true, postResultTmpl, data, "書き込み結果画面描けんかったわ")
}

func (s *Server) renderPostUnsupported(w http.ResponseWriter, r *http.Request) {
	renderHTML(w, http.StatusBadRequest, true, postResultTmpl, postResultData{
		Message:   "この掲示板の形式には書き込み対応しとらんのや",
		AppHeader: s.appHeader(r),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}, "書き込み非対応画面描けんかったわ")
}

func (s *Server) renderPostUnavailable(w http.ResponseWriter, r *http.Request) {
	renderHTML(w, http.StatusServiceUnavailable, true, postResultTmpl, postResultData{
		Message:   "書き込みはこのサーバーでは使えんのや",
		AppHeader: s.appHeader(r),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}, "書き込み無効画面描けんかったわ")
}

func (s *Server) renderPostForbidden(w http.ResponseWriter, r *http.Request) {
	renderHTML(w, http.StatusForbidden, true, postResultTmpl, postResultData{
		Message:   "このアカウントはまだ書き込みが解禁されとらへんで。管理者にお願いしてや",
		AppHeader: s.appHeader(r),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}, "書き込み未解禁画面描けんかったわ")
}

func (s *Server) renderPostDailyLimit(w http.ResponseWriter, r *http.Request) {
	renderHTML(w, http.StatusTooManyRequests, true, postResultTmpl, postResultData{
		Message:   "今日の書き込み上限（10 件）に達したで。また明日書いてや",
		AppHeader: s.appHeader(r),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}, "書き込み上限画面描けんかったわ")
}
