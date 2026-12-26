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
	AppHeader   template.HTML
	FontStyle   template.HTML
	Theme       string
	CSRFToken   string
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
	username, ok := s.authenticateSession(w, r)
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
	username, ok := s.authenticateSession(w, r)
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
	useUplift, useDonguri := s.resolvePostOptions(r, username, boardURL)
	form.UseUplift = useUplift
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
		renderHTML(w, http.StatusOK, false, newThreadConfirmTmpl, data, "スレ立て確認画面描けんかったわ")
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
	data.AppHeader = s.appHeader(r)
	data.FontStyle = s.fontStyle(r.Context())
	data.Theme = s.themeName(r.Context())
	data.CSRFToken = csrfTokenFromContext(r)
	renderHTML(w, http.StatusOK, false, newThreadFormTmpl, data, "スレ立てフォーム描けんかったわ")
}
