package app

import (
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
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
	NGChainAboon        bool
	NGRules             []store.NGRule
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
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif;
      color: var(--ink);
      background:
        radial-gradient(circle at top left, rgba(15, 118, 110, 0.18), transparent 26%),
        linear-gradient(160deg, #fbf6ee 0%, #f3e6d6 52%, #efe3d7 100%);
    }

    /* .shell・h1・.notice・.save-button と @media (max-width: 760px)
       の .shell のページ規則は削除した（§2.6.2）：ベース
       （theme.go）が同じ項目を決めており、ページ側は負けて
       いた／重なっていたためや。.save-button はベースの
       B 規則に移した。.panel は padding・罫だけ残す
       （角・背景はベースが決める）。 */
    .panel {
      border: 1px solid var(--line);
      padding: 18px;
    }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <!-- 誘導リンクも h1 の上の nav.links に置き、メッセージは
         h1 の下にする（統一性レビュー F1・F12）：全ページの
         上部構造は リンク → h1 → .sub → メッセージ の順で
         統一する。設定には .sub が無い（同レビュー F11 の
         意図的な例外）。 -->
    {{if .IsAdmin}}<nav class="links"><a href="/settings/users">ユーザー管理やで（管理者だけや）</a></nav>{{end}}
    <h1>設定やで</h1>
    {{if .Message}}<p class="notice" id="settings-message">{{.Message}}</p>{{end}}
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
            100% が標準で、5% 刻みで小さい方は 50% までやで。
          </span>
          <div style="margin-top: 8px; display: flex; gap: 10px; align-items: center;">
            <input type="range" name="font_size" min="50" max="100" step="5" value="{{.FontSizePercent}}" oninput="document.getElementById('font-size-value').textContent = this.value + '%'" style="flex: 1; max-width: 280px;">
            <output id="font-size-value">{{.FontSizePercent}}%</output>
          </div>
        </div>
        <div style="margin-top: 18px;">
          <strong>テーマやで</strong><br>
          <span style="color: var(--muted); font-size: 0.92rem;">
            この WebUI の全画面に効く見た目はこれ1つだけや。ページごとの設定はあらへん。
            自動は端末の設定に合わせるで。
          </span>
          <div style="margin-top: 8px;">
            <select id="theme-select" name="theme" style="font: inherit; padding: 6px 10px;">
              {{range .ThemeChoices}}<option value="{{.Value}}"{{if eq .Value $.Theme}} selected{{end}}>{{.Label}}</option>{{end}}
            </select>
            <p id="effective-theme" style="color: var(--muted); font-size: 0.92rem; margin: 6px 0 0;"></p>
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
          <strong>連鎖あぼーんやで</strong><br>
          <span style="color: var(--muted); font-size: 0.92rem;">
            親レスが NG のとき、その子孫レスも一緒にあぼーんするかどうかや。
            OFF（既定）やと親だけあぼーんして、子レスは残るで。ON やと親子ごとあぼーんするで。
          </span>
          <label style="display: flex; gap: 10px; align-items: flex-start; cursor: pointer; margin-top: 8px;">
            <input type="checkbox" name="ng_chain_aboon" value="1" {{if .NGChainAboon}}checked{{end}} style="margin-top: 4px;">
            <span>連鎖あぼーんするで</span>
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
            <input type="url" name="{{.Name}}" value="{{.Value}}" placeholder="https://menu.5ch.io/bbsmenu.html" style="font: inherit; width: 100%; max-width: 560px; padding: 8px 10px; border: 1px solid var(--line); background: var(--input-bg); color: inherit;">
          </div>
          {{end}}
        </div>
        <div style="margin-top: 12px;">
          <button type="submit" class="save-button">保存するで</button>
        </div>
      </form>
    </section>
    <section class="panel" style="margin-top: 18px;">
      <h2 style="margin: 0 0 8px; font-size: 1.1rem;">NG やで</h2>
      <p style="color: var(--muted); font-size: 0.92rem; margin: 0 0 12px;">
        NGワードは本文に部分一致、NG ID・NGネーム・NGワッチョイは完全一致で、あぼーん（「あぼーんやで」と表示）するで。
        ワードとネームは別々に管理するから、ワードに「荒らし」を入れても名前の「荒らし太郎」は消えへんし、
        ネームに「荒らし」を入れたらその名前の人だけが消えるで。ルールは最大200件までや。
      </p>
      <form method="post" action="/settings/ng/add" style="display: flex; gap: 8px; flex-wrap: wrap; align-items: center;">
        <input type="hidden" name="csrf" value="{{.CSRFToken}}">
        <select name="kind" style="font: inherit; padding: 6px 10px;">
          <option value="word">ワード</option>
          <option value="id">ID</option>
          <option value="name">ネーム</option>
          <option value="watchoi">ワッチョイ</option>
        </select>
        <input type="text" name="value" placeholder="NGにする言葉・ID・名前・ワッチョイ" style="font: inherit; flex: 1; min-width: 180px; padding: 8px 10px; border: 1px solid var(--line); background: var(--input-bg); color: inherit;">
        <button type="submit" class="save-button">追加するで</button>
      </form>
      {{if .NGRules}}
      <ul style="margin: 14px 0 0; padding: 0; list-style: none;">
        {{range .NGRules}}
        <li style="display: flex; gap: 8px; align-items: center; padding: 6px 0; border-top: 1px solid var(--line);">
          <span style="flex: 1;">{{if eq .Kind "word"}}ワード{{else if eq .Kind "id"}}ID{{else if eq .Kind "watchoi"}}ワッチョイ{{else}}ネーム{{end}}: {{.Value}}</span>
          <form method="post" action="/settings/ng/delete">
            <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
            <input type="hidden" name="kind" value="{{.Kind}}">
            <input type="hidden" name="value" value="{{.Value}}">
            <button type="submit" class="delete-button">消すで</button>
          </form>
        </li>
        {{end}}
      </ul>
      {{end}}
    </section>
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
  <script>
    // 一時的なお知らせ（設定のメッセージ）は 8秒たったらフェードして
    // 消えるで。一覧・スレ画面のメッセージとおんなじ扱いや。
    (() => {
      ` + stripMessageQueryJS + `
      const el = document.getElementById('settings-message');
      if (!el) { return; }
      setTimeout(() => {
        el.style.transition = 'opacity 0.5s';
        el.style.opacity = '0';
        setTimeout(() => el.remove(), 500);
      }, 8000);
    })();
    // 「自動」を選んどるとき、いまどっちに倒れとるか出すで。
    // 「自動」は見た目が変わらへんこともあるから、保存値だけやと
    // 「変わらんぞ」に見えるんや。select の現在値と端末の
    // ダークモードの両方に追従させるで。
    (() => {
      const select = document.getElementById('theme-select');
      const el = document.getElementById('effective-theme');
      if (!select || !el) { return; }
      const mq = window.matchMedia('(prefers-color-scheme: dark)');
      const update = () => {
        if (select.value !== 'auto') { el.textContent = ''; return; }
        el.textContent = mq.matches ? 'いまはダークで表示しとるで' : 'いまはライトで表示しとるで';
      };
      select.addEventListener('change', update);
      if (typeof mq.addEventListener === 'function') {
        mq.addEventListener('change', update);
      } else if (typeof mq.addListener === 'function') {
        mq.addListener(update);
      }
      update();
    })();
  </script>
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

	ngRules, err := s.store.ListNGRules(r.Context(), username)
	if err != nil {
		log.Printf("NGルール取れんかったわ: %v", err)
	}

	ngChainAboon, err := s.store.NGChainAboon(r.Context(), username)
	if err != nil {
		log.Printf("連鎖あぼーん設定取れんかったわ: %v", err)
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
		Theme:               theme,
		ThemeChoices:        ThemeChoices,
		ThumbEnabled:        thumbEnabled,
		ThumbMosaic:         thumbMosaic,
		CheckFreshOnOpen:    checkFreshOnOpen,
		NGChainAboon:        ngChainAboon,
		NGRules:             ngRules,
		BBSMenuSlots:        bbsMenuSlots(bbsMenuURLs),
		TabBar:              tabBarHTML(tabSettings, s.unreadTotal(r.Context(), username)),
		FontStyle:           s.fontStyle(r.Context()),
		CSRFToken:           csrfTokenFromContext(r),
	}); err != nil {
		log.Printf("設定画面描けんかったわ: %v", err)
	}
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
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	percent, err := s.store.FontSizePercent(r.Context(), usernameFromContext(r.Context()))
	if err != nil {
		log.Printf("フォントサイズ設定取れんかったわ: %v", err)
		percent = store.FontSizeDefaultPercent
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"theme":             s.themeName(r.Context()),
		"font_size_percent": store.ClampFontSizePercent(percent),
	})
}
