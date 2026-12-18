package app

import (
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
)

type settingsPageData struct {
	Username            string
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
	FontSizeSteps       []int
	BBSMenuSlots        []bbsMenuSlot
	TabBar              template.HTML
	FontStyle           template.HTML
	CSRFToken           string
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
var settingsPageTmpl = template.Must(template.New("settings-page").Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>なんJ Sync — 設定やで</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root {
      color-scheme: light;
      --paper: rgba(255, 251, 245, 0.92);
      --ink: #1d1a17;
      --muted: #6b6258;
      --line: rgba(77, 57, 36, 0.14);
      --accent: #0f766e;
      --accent-strong: #115e59;
      --shadow: 0 24px 60px rgba(69, 44, 23, 0.12);
    }

    * { box-sizing: border-box; }

    body {
      margin: 0;
      min-height: 100vh;
      padding-bottom: 88px;
      font-family: "Bahnschrift", "Yu Gothic UI", "Segoe UI Variable Text", sans-serif;
      color: var(--ink);
      background:
        radial-gradient(circle at top left, rgba(15, 118, 110, 0.18), transparent 26%),
        linear-gradient(160deg, #fbf6ee 0%, #f3e6d6 52%, #efe3d7 100%);
    }

    .shell {
      width: min(1120px, calc(100% - 32px));
      margin: 32px auto;
      padding: 28px;
      border: 1px solid rgba(255, 255, 255, 0.45);
      border-radius: 24px;
      background: var(--paper);
      box-shadow: var(--shadow);
    }

    h1 {
      margin: 0 0 20px;
      font-size: clamp(1.6rem, 3vw, 2.4rem);
      line-height: 1.1;
      letter-spacing: -0.03em;
    }

    .notice {
      margin: 0 0 20px;
      padding: 14px 16px;
      border-left: 4px solid var(--accent);
      border-radius: 14px;
      background: rgba(15, 118, 110, 0.08);
    }

    .panel {
      border: 1px solid var(--line);
      border-radius: 18px;
      background: rgba(255, 255, 255, 0.72);
      padding: 18px;
    }

    .save-button {
      border: 0;
      border-radius: 999px;
      padding: 10px 18px;
      background: var(--accent);
      color: #fff;
      font: inherit;
      font-weight: 700;
      cursor: pointer;
    }

    @media (max-width: 760px) {
      .shell {
        width: min(100% - 16px, 100%);
        margin: 8px auto;
        padding: 20px;
        border-radius: 20px;
      }
    }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <h1>設定やで</h1>
    {{if .Message}}<p class="notice">{{.Message}}</p>{{end}}
    {{if .IsAdmin}}<p><a href="/settings/users">ユーザー管理やで（管理者だけや）</a></p>{{end}}
    <section class="panel">
      <form method="post" action="/settings">
        <input type="hidden" name="csrf" value="{{.CSRFToken}}">
        <input type="hidden" name="return" value="settings">
        <label style="display: flex; gap: 10px; align-items: flex-start; cursor: pointer;">
          <input type="checkbox" name="deletion_sync_enabled" value="1" {{if .DeletionSyncEnabled}}checked{{end}} style="margin-top: 4px;">
          <span>
            <strong>削除同期やで</strong><br>
            <span style="color: var(--muted); font-size: 0.92rem;">
              ON にすると、ある端末で消したお気に入りは、別の端末が同期したときに
              「もう無い」と判断されて削除扱いになるで（同期 # が 0 やなくて、スレが1件以上送られてきた場合や）。
              消えたスレは消えっぱなしやなくゴミ箱に入って、戻すこともできるで。
              OFF（既定）やと、今まで通り無いスレは全部残るで。
            </span>
          </span>
        </label>
        <div style="margin-top: 18px;">
          <strong>既定の表示やで</strong><br>
          <span style="color: var(--muted); font-size: 0.92rem;">
            全スレ共通の表示モードはこれ1つだけや。スレ画面の 通常表示やで / ツリー表示やで
            の切り替えもこの同じ設定を書き換えるから、どのスレ開いても同じ表示になるで。
          </span>
          <div style="margin-top: 8px; display: flex; gap: 18px;">
            <label style="display: flex; gap: 6px; align-items: center; cursor: pointer;">
              <input type="radio" name="default_view" value="normal" {{if not .DefaultViewTree}}checked{{end}}>
              <span>通常表示やで</span>
            </label>
            <label style="display: flex; gap: 6px; align-items: center; cursor: pointer;">
              <input type="radio" name="default_view" value="tree" {{if .DefaultViewTree}}checked{{end}}>
              <span>ツリー表示やで</span>
            </label>
          </div>
        </div>
        <div style="margin-top: 18px;">
          <strong>フォントサイズやで</strong><br>
          <span style="color: var(--muted); font-size: 0.92rem;">
            この WebUI の全画面に効くサイズはこれ1つだけや。ページごとの設定はあらへん。
            100% が標準で、小さい方は 50% までやで。
          </span>
          <div style="margin-top: 8px;">
            <select name="font_size" style="font: inherit; padding: 6px 10px; border-radius: 8px;">
              {{range .FontSizeSteps}}<option value="{{.}}"{{if eq . $.FontSizePercent}} selected{{end}}>{{.}}%</option>{{end}}
            </select>
          </div>
        </div>
        <div style="margin-top: 18px;">
          <strong>テーマやで</strong><br>
          <span style="color: var(--muted); font-size: 0.92rem;">
            この WebUI の全画面に効く見た目はこれ1つだけや。ページごとの設定はあらへん。
            自動は端末の設定に合わせるで。
          </span>
          <div style="margin-top: 8px;">
            <select name="theme" style="font: inherit; padding: 6px 10px; border-radius: 8px;">
              {{range .ThemeChoices}}<option value="{{.Value}}"{{if eq .Value $.Theme}} selected{{end}}>{{.Label}}</option>{{end}}
            </select>
          </div>
        </div>
        <div style="margin-top: 18px;">
          <strong>画像サムネイルやで</strong><br>
          <span style="color: var(--muted); font-size: 0.92rem;">
            スレ本文の画像 URL の下にサムネイルを出すで。画像はこのサーバーが
            中継するから、ブラウザが画像ホストへ直接繋ぐことはあらへん。
            ChMate の「サムネイル・画像」「セーフモード」と同型の設定やで。
          </span>
          <label style="display: flex; gap: 10px; align-items: flex-start; cursor: pointer; margin-top: 8px;">
            <input type="checkbox" name="thumb_enabled" value="1" {{if .ThumbEnabled}}checked{{end}} style="margin-top: 4px;">
            <span>サムネイルを表示するで</span>
          </label>
          <label style="display: flex; gap: 10px; align-items: flex-start; cursor: pointer; margin-top: 8px;">
            <input type="checkbox" name="thumb_mosaic" value="1" {{if .ThumbMosaic}}checked{{end}} style="margin-top: 4px;">
            <span>
              モザイクで伏せるで（セーフモードや）<br>
              <span style="color: var(--muted); font-size: 0.92rem;">
                ON（既定）やとぼかして出して、クリックで鮮明化、もう1回で原寸を開くで。
              </span>
            </span>
          </label>
        </div>
        <div style="margin-top: 18px;">
          <strong>スレを開いたときの新着チェックやで</strong><br>
          <span style="color: var(--muted); font-size: 0.92rem;">
            スレを開いたときに差分を取りに行くかどうかや。OFF（既定）やと保存しとる
            dat だけ表示して、新着チェックは新着チェックボタンだけがやるで。
            ON やと今まで通り、開くときに差分だけ取りに行くで。
          </span>
          <label style="display: flex; gap: 10px; align-items: flex-start; cursor: pointer; margin-top: 8px;">
            <input type="checkbox" name="check_fresh_on_open" value="1" {{if .CheckFreshOnOpen}}checked{{end}} style="margin-top: 4px;">
            <span>スレを開いたときに新着チェックするで</span>
          </label>
        </div>
        <div style="margin-top: 18px;">
          <strong>bbsmenu の URL やで</strong><br>
          <span style="color: var(--muted); font-size: 0.92rem;">
            板が別サーバーへ引っ越したときと、メニューから板を探すときに見る BBS メニューや。
            ChMate と同じで最大5件まで、上から順に見るで。
            何も設定しとらん間は、1番目の欄に既定の https://menu.5ch.io/bbsmenu.html が出るし、
            全部空にして保存したら既定に戻るで。http/https の URL として使えんもんは無視されるで。
          </span>
          {{range .BBSMenuSlots}}
          <div style="margin-top: 8px;">
            <label style="display: block; font-size: 0.92rem; color: var(--muted); margin-bottom: 4px;">{{.Label}}</label>
            <input type="url" name="{{.Name}}" value="{{.Value}}" placeholder="https://menu.5ch.io/bbsmenu.html" style="font: inherit; width: 100%; max-width: 560px; padding: 8px 10px; border-radius: 8px; border: 1px solid var(--line); background: var(--input-bg); color: inherit;">
          </div>
          {{end}}
        </div>
        <div style="margin-top: 12px;">
          <button type="submit" class="save-button">保存するで</button>
        </div>
      </form>
    </section>
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
</body>
</html>`))

// handleSettingsPage は設定画面を描くやつや (GET /settings)。
// 保存済み設定を今の状態のまま見せるで
func (s *Server) handleSettingsPage(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticate(w, r)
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

	// 他のタブバー画面と同じで no-store や: 戻る/進むの復元は
	// 設定を今の状態で見せなあかん (表示モードはスレ画面の
	// 切り替えからも変わりうる) し、保存するで が古い値を
	// 黙って書き戻すような固まったページはあかん — それに
	// タブバーの未読合計も今の数字を保つで
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := settingsPageTmpl.Execute(w, settingsPageData{
		Username:            username,
		IsAdmin:             isAdminFromContext(r.Context()),
		Message:             r.URL.Query().Get("message"),
		DeletionSyncEnabled: deletionSyncEnabled,
		DefaultViewTree:     defaultViewTree,
		FontSizePercent:     fontSizePercent,
		FontSizeSteps:       FontSizeSteps,
		Theme:               theme,
		ThemeChoices:        ThemeChoices,
		ThumbEnabled:        thumbEnabled,
		ThumbMosaic:         thumbMosaic,
		CheckFreshOnOpen:    checkFreshOnOpen,
		BBSMenuSlots:        bbsMenuSlots(bbsMenuURLs),
		TabBar:              tabBarHTML(tabSettings, s.unreadTotal(r.Context(), username)),
		FontStyle:           s.fontStyle(r.Context()),
		CSRFToken:           csrfTokenFromContext(r),
	}); err != nil {
		log.Printf("設定画面描けんかったわ: %v", err)
	}
}
