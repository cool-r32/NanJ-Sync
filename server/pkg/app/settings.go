package app

import (
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

type settingsPageData struct {
	IsAdmin             bool
	Message             string
	DeletionSyncEnabled bool
	DefaultViewTree     bool
	FontSizePercent     int
	Theme               string
	ThemeChoices        []ThemeChoice
	ThumbEnabled        bool
	ThumbMosaic         bool
	CheckFreshOnOpen    bool
	NGChainAboon        bool
	NGIDCountThreshold  int
	NGRules             []store.NGRule
	BBSMenuSlots        []bbsMenuSlot
	TabBar              template.HTML
	AppHeader           template.HTML
	FontStyle           template.HTML
	CSRFToken           string
	EmailChangeEnabled  bool
	CurrentEmail        string
	PendingNewEmail     string
	EmailError          string
}

// bbsMenuSlot は設定フォームの BBS メニュー URL 欄の1つや
// (WishList 10): ChMate 風のラベル、フォーム欄名、初期表示
// される値を持つで
type bbsMenuSlot struct {
	Label string
	Name  string
	Value string
}

// bbsMenuSlotName はメニューのスロット i (0 始まり) の
// フォーム欄名や: bbsmenu_url_1 … bbsmenu_url_5 やで
func bbsMenuSlotName(i int) string {
	return "bbsmenu_url_" + strconv.Itoa(i+1)
}

// bbsMenuSlots は保存済みのメニュー URL リストをフォームの
// dat.MaxMenuURLs 個のスロットへ順番に割るやつや; 無い
// スロットは空や。最後のスロットより先のエントリはフォーム
// からは作れんし表示もされへん (保存したら落ちる) — 消費側
// も実効リストを同じ件数で cap しとるからな。
//
// 何も保存されとらん場合 — リストキーも旧式の単一 URL も
// 無いか、全スロット空で保存されたリストの場合 — 実効
// メニューは組み込みの既定になって、スロット1にはそれが
// 初期表示される。空欄やなく実際に使われとるもんがフォーム
// に出るようにや (「空 = 既定、それを表示」)。そのまま保存
// したら既定が明示的に保存されて、振る舞いはまったく同じ
// や; 全スロットを空にして保存したらこの表示に戻る。
// 保存済みの中身 (設定済みリストでも移行された旧 URL でも)
// は保存された通りに描く — 初期表示がそれを上書きすることは
// 絶対あらへんで
func bbsMenuSlots(stored string) []bbsMenuSlot {
	if strings.TrimSpace(stored) == "" {
		stored = dat.DefaultMenuURL
	}
	lines := strings.Split(stored, "\n")
	slots := make([]bbsMenuSlot, 0, dat.MaxMenuURLs)
	for i := 0; i < dat.MaxMenuURLs; i++ {
		value := ""
		if i < len(lines) {
			value = strings.TrimSpace(lines[i])
		}
		slots = append(slots, bbsMenuSlot{
			Label: "BBSMENU の URL " + strconv.Itoa(i+1),
			Name:  bbsMenuSlotName(i),
			Value: value,
		})
	}
	return slots
}

// 設定画面は設定フォームを独立したトップレベル画面にした
// やつや (設定やんタブの行き先) — フォームが住む唯一の場所
// や。お気に入りリストの下部に埋め込まれとったコピーは
// 無くなったからな。設定は POST /settings で編集する;
// 隠しの return 欄が、保存後のリダイレクトをリストやなく
// ここへ戻すんや
//
//go:embed templates/settings.html
var rawSettingsPageTmpl string

var settingsPageTmpl = template.Must(template.New("settings-page").Parse(buildSettingsPageTemplate()))

func buildSettingsPageTemplate() string {
	tmpl := normalizeLF(rawSettingsPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", forkCreditHTML())
	return replaceOnceOrPanic(tmpl, "/*__NOTICE_JS__*/", autoDismissNoticeJS("settings-message"))
}

// handleSettingsPage は設定画面を描くやつや (GET /settings)。
// 保存済み設定を今の状態のまま見せるで
func (s *Server) handleSettingsPage(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	deletionSyncEnabled, err := s.store.DeletionSyncEnabled(r.Context(), username)
	if err != nil {
		log.Printf("削除同期設定取れんかったわ: %v", err)
	}

	defaultViewTree, err := s.store.DefaultViewTree(r.Context(), username)
	if err != nil {
		log.Printf("既定の表示設定取れんかったわ: %v", err)
	}

	fontSizePercent, err := s.store.FontSizePercent(r.Context(), username)
	if err != nil {
		log.Printf("フォントサイズ設定取れんかったわ: %v", err)
	}

	theme, err := s.store.Theme(r.Context(), username)
	if err != nil {
		log.Printf("テーマ設定取れんかったわ: %v", err)
	}

	bbsMenuURLs, err := s.store.BBSMenuURLs(r.Context(), username)
	if err != nil {
		log.Printf("bbsmenu URL 設定取れんかったわ: %v", err)
	}

	thumbEnabled, err := s.store.ThumbEnabled(r.Context(), username)
	if err != nil {
		log.Printf("サムネイル設定取れんかったわ: %v", err)
		thumbEnabled = true
	}

	thumbMosaic, err := s.store.ThumbMosaic(r.Context(), username)
	if err != nil {
		log.Printf("モザイク設定取れんかったわ: %v", err)
		thumbMosaic = true
	}

	checkFreshOnOpen, err := s.store.CheckFreshOnOpen(r.Context(), username)
	if err != nil {
		log.Printf("開いたときの新着チェック設定取れんかったわ: %v", err)
	}

	ngRules, err := s.store.ListNGRules(r.Context(), username)
	if err != nil {
		log.Printf("NGルール取れんかったわ: %v", err)
	}

	ngChainAboon, err := s.store.NGChainAboon(r.Context(), username)
	if err != nil {
		log.Printf("連鎖あぼーん設定取れんかったわ: %v", err)
	}

	ngIDCountThreshold, err := s.store.NGIDCountThreshold(r.Context(), username)
	if err != nil {
		log.Printf("ID回数あぼーん閾値取れんかったわ: %v", err)
	}

	var (
		emailChangeEnabled bool
		currentEmail       string
		pendingNewEmail    string
		emailError         string
	)
	if s.mailEnabled() && !s.cfg.IsEnvAccount(username) {
		if u, found, uerr := s.store.GetUser(r.Context(), username); uerr != nil {
			log.Printf("ユーザー情報取れんかったわ: %v", uerr)
		} else if found && u.Email != "" {
			emailChangeEnabled = true
			currentEmail = u.Email
			emailError = r.URL.Query().Get("email_error")
			if pending, pok, perr := s.store.LatestActiveEmailChangeCode(r.Context(), username); perr != nil {
				log.Printf("メール変更コード確認に失敗したわ: %v", perr)
			} else if pok {
				pendingNewEmail = pending.Email
			}
		}
	}

	// 他のタブバー画面と同じで no-store や: 戻る/進むの復元は
	// 設定を今の状態で見せなあかん (表示モードはスレ画面の
	// 切り替えからも変わりうる) し、保存するで が古い値を
	// 黙って書き戻すような固まったページはあかん — それに
	// タブバーの未読合計も今の数字を保つで
	renderHTML(w, http.StatusOK, true, settingsPageTmpl, settingsPageData{
		IsAdmin:             isAdminFromContext(r.Context()),
		Message:             r.URL.Query().Get("message"),
		DeletionSyncEnabled: deletionSyncEnabled,
		DefaultViewTree:     defaultViewTree,
		FontSizePercent:     fontSizePercent,
		Theme:               theme,
		ThemeChoices:        ThemeChoices,
		ThumbEnabled:        thumbEnabled,
		ThumbMosaic:         thumbMosaic,
		CheckFreshOnOpen:    checkFreshOnOpen,
		NGChainAboon:        ngChainAboon,
		NGIDCountThreshold:  ngIDCountThreshold,
		NGRules:             ngRules,
		BBSMenuSlots:        bbsMenuSlots(bbsMenuURLs),
		TabBar:              tabBarHTML(tabSettings, s.unreadTotal(r.Context(), username)),
		AppHeader:           s.appHeader(r),
		FontStyle:           s.fontStyle(r.Context()),
		CSRFToken:           csrfTokenFromContext(r),
		EmailChangeEnabled:  emailChangeEnabled,
		CurrentEmail:        currentEmail,
		PendingNewEmail:     pendingNewEmail,
		EmailError:          emailError,
	}, "設定画面描けんかったわ")
}

// handleSettingsTheme は保存済みのテーマとフォントサイズを JSON で
// 返すやつや (M1 案 B-1)。スレ画面が bfcache から復元されたときに、
// 古いテーマのままにならんよう pageshow で取りに来るで。
// テーマは保存値 (light/dark/auto/hai) をそのまま返すんや：
// 実効値に解決して返したら、auto のときに端末切替へ追従できへんからな。
// GET だけやから CSRF は要らへん。認証は必須やで。
func (s *Server) handleSettingsTheme(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authenticateSession(w, r); !ok {
		return
	}
	percent, err := s.store.FontSizePercent(r.Context(), usernameFromContext(r.Context()))
	if err != nil {
		log.Printf("フォントサイズ設定取れんかったわ: %v", err)
		percent = store.FontSizeDefaultPercent
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"theme":             s.themeName(r.Context()),
		"font_size_percent": store.ClampFontSizePercent(percent),
	})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		// 設定画面 (設定やんタブの行き先) が設定フォームの
		// 住む唯一の場所や
		s.handleSettingsPage(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	enabled := r.FormValue("deletion_sync_enabled") == "1"
	if err := s.store.SetDeletionSyncEnabled(r.Context(), username, enabled); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("削除同期の設定保存できんかったわ: %v", err)
		return
	}

	defaultTree := r.FormValue("default_view") == "tree"
	if err := s.store.SetDefaultViewTree(r.Context(), username, defaultTree); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("既定の表示の設定保存できんかったわ: %v", err)
		return
	}

	// フォントサイズ欄は 5% 刻みのスライダーや (50〜100%、step 5);
	// 欄が無い場合 (それより前のフォーム) は保存値をそのままにして、
	// パースできん値も同じや — store は渡されたどんな数字も対応
	// 範囲にクランプするで
	fontPercent, err := s.store.FontSizePercent(r.Context(), username)
	if err != nil {
		log.Printf("フォントサイズ設定取れんかったわ: %v", err)
		fontPercent = store.FontSizeDefaultPercent
	}
	if raw := strings.TrimSpace(r.FormValue("font_size")); raw != "" {
		if parsed, perr := strconv.Atoi(raw); perr == nil {
			if err := s.store.SetFontSizePercent(r.Context(), username, parsed); err != nil {
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				log.Printf("フォントサイズ設定保存できんかったわ: %v", err)
				return
			}
			fontPercent = store.ClampFontSizePercent(parsed)
		}
	}

	// テーマ欄は light/dark/auto/hai の select や; 欄が無い場合
	// (それより前のフォーム) は保存値をそのままにして、
	// 知らん値も store が light へ正規化するで。灰は手動だけ、
	// 自動はライト/ダークだけや
	theme, err := s.store.Theme(r.Context(), username)
	if err != nil {
		log.Printf("テーマ設定取れんかったわ: %v", err)
		theme = store.ThemeDefault
	}
	if raw := strings.TrimSpace(r.FormValue("theme")); raw != "" {
		if err := s.store.SetTheme(r.Context(), username, raw); err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			log.Printf("テーマ設定保存できんかったわ: %v", err)
			return
		}
		theme = store.NormalizeTheme(raw)
	}

	// 画像サムネイルとモザイクのチェックボックスや
	// (WishList 13)。削除同期と同じで、欄が無い = OFF やで
	// (チェックボックスは外すと送られてこへんからな)。
	thumbEnabled := r.FormValue("thumb_enabled") == "1"
	if err := s.store.SetThumbEnabled(r.Context(), username, thumbEnabled); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("サムネイルの設定保存できんかったわ: %v", err)
		return
	}
	thumbMosaic := r.FormValue("thumb_mosaic") == "1"
	if err := s.store.SetThumbMosaic(r.Context(), username, thumbMosaic); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("モザイクの設定保存できんかったわ: %v", err)
		return
	}

	// スレを開いたときの新着チェックのチェックボックスや。
	// 欄が無い = OFF やで (チェックボックスは外すと送られてこへんからな)。
	checkFreshOnOpen := r.FormValue("check_fresh_on_open") == "1"
	if err := s.store.SetCheckFreshOnOpen(r.Context(), username, checkFreshOnOpen); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("開いたときの新着チェックの設定保存できんかったわ: %v", err)
		return
	}

	// 連鎖あぼーんのチェックボックスや (WishList 22)。
	// 欄が無い = OFF やで (チェックボックスは外すと送られてこへんからな)。
	ngChainAboon := r.FormValue("ng_chain_aboon") == "1"
	if err := s.store.SetNGChainAboon(r.Context(), username, ngChainAboon); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("連鎖あぼーんの設定保存できんかったわ: %v", err)
		return
	}

	// ID 回数による自動あぼーん閾値や。
	// 欄が存在するときだけ正規化して保存するで（不正値・空・負数は 0 に正規化し、
	// 1 項目の不正でフォーム保存全体を拒否せえへん。1 はそのまま保存し消費側で無効扱い）。
	// 欄が無い古い/部分フォーム POST では既存値を保つで。
	if r.PostForm.Has("ng_id_count_threshold") {
		raw := strings.TrimSpace(r.PostFormValue("ng_id_count_threshold"))
		threshold := 0
		if parsed, perr := strconv.Atoi(raw); perr == nil && parsed > 0 {
			threshold = parsed
		}
		if err := s.store.SetNGIDCountThreshold(r.Context(), username, threshold); err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			log.Printf("ID回数あぼーん閾値の設定保存できんかったわ: %v", err)
			return
		}
	}

	deletionState := "OFF"
	if enabled {
		deletionState = "ON"
	}
	thumbState := "OFF"
	if thumbEnabled {
		thumbState = "ON"
	}
	mosaicState := "OFF"
	if thumbMosaic {
		mosaicState = "ON"
	}
	viewName := "通常表示やで"
	if defaultTree {
		viewName = "ツリー表示やで"
	}
	// bbsmenu URL は入力された通りに保存される (各スロットは
	// trim して、スロット順に改行で連結); フェッチャは使う
	// たびにエントリを検証して、使えるもんが残っとらんかったら
	// 既定メニューにフォールバックするから、保存が板の引っ越し
	// 解決を壊すことは絶対あらへん。
	// スロット値は1行に収めなあかん: 保存リストは改行連結や
	// から、1欄の中に改行が紛れ込んだら余分なメニューとして
	// 表面化して、後の全スロットの初期表示がずれる — CR/LF は
	// trim の前に剥がすで。
	// リストより前のフォーム (WishList 04 の単一 bbsmenu_url
	// 欄を送るやつ) はスロット1として読むから、古いページの
	// 保存が黙ってリストを消すことはあらへんで
	cleanSlot := func(value string) string {
		value = strings.ReplaceAll(value, "\r", "")
		value = strings.ReplaceAll(value, "\n", "")
		return strings.TrimSpace(value)
	}
	slots := make([]string, 0, dat.MaxMenuURLs)
	for i := 0; i < dat.MaxMenuURLs; i++ {
		slots = append(slots, cleanSlot(r.FormValue(bbsMenuSlotName(i))))
	}
	if slots[0] == "" {
		if legacy := cleanSlot(r.FormValue("bbsmenu_url")); legacy != "" {
			slots[0] = legacy
		}
	}
	if err := s.store.SetBBSMenuURLs(r.Context(), username, strings.Join(slots, "\n")); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("bbsmenu URL の設定保存できんかったわ: %v", err)
		return
	}

	message := "保存したで: 削除同期は " + deletionState + "、既定の表示は " + viewName +
		"、フォントサイズは " + strconv.Itoa(fontPercent) + "%" +
		"、テーマは " + themeLabel(theme) +
		"、サムネイルは " + thumbState + "、モザイクは " + mosaicState + " やで"
	// 設定画面のフォームは return=settings を持っとるから保存は
	// その画面に戻る; それの無い post は元のリストへの
	// リダイレクトのままやで
	basePath := "/"
	if r.FormValue("return") == "settings" {
		basePath = "/settings"
	}
	redirectWithFlash(w, r, basePath, "message", message)
}
