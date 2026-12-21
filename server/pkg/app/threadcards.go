package app

import (
	"bytes"
	"html/template"
	"net/url"

	"github.com/romtenma/monasync/pkg/store"
)

// スレカード1枚や：スレ一覧と未読一覧で同じもんを出すための
// 共通部品や。表やのうてカード (div) にしたのは、9列の表やと
// スマホでタイトル列が糞詰まりになるからや — カードなら
// タイトルが幅いっぱいに広がって、メタ行は折り返すで。
// 行でできること (ソート・編集・フォルダ移動・削除・DAT落ち
// バッジ・更新表示) は両ページで同じや。ページ単位の機能
// (DAT落ちチェックボックス・新着チェックボタン) は一覧だけや。
type threadCardData struct {
	Thread     store.ThreadRecord
	CSRFToken  string
	Folders    []string
	UnreadOnly bool
}

var threadCardTmpl = template.Must(template.New("thread-card").Funcs(template.FuncMap{
	"urlquery":  url.QueryEscape,
	"boardlink": boardLink,
}).Parse(`<article class="thread-card{{if gt .Thread.Unread 0}} has-unread{{end}}" data-folder="{{.Thread.Folder}}" data-url="{{.Thread.URL}}" data-title="{{.Thread.Title}}" data-dir="{{.Thread.Dir}}" data-read="{{.Thread.Read}}" data-now="{{.Thread.Now}}" data-count="{{.Thread.Count}}" data-unread="{{.Thread.Unread}}" data-updated="{{.Thread.UpdatedAt}}">
  <div class="card-title"><a href="/thread?url={{urlquery .Thread.URL}}">{{.Thread.Title}}</a>{{if .Thread.IsDead}} <span class="archived-badge">DAT落ち</span>{{end}}</div>
  <div class="card-meta">
    <span class="meta-info">
      {{with boardlink .Thread.URL}}<span class="meta-item meta-board">板やで: <a href="/board?from={{urlquery .From}}">{{.Board}}</a> <span class="meta-host">({{.Host}})</span></span>{{end}}
      <span class="meta-item meta-dir">{{.Thread.Dir}}</span>
      <span class="meta-item metrics">既読 <span class="edit-val" data-field="read">{{.Thread.Read}}</span><input class="edit-input" type="number" min="0" data-field="read" value="{{.Thread.Read}}"></span>
      <span class="meta-item metrics">現在位置 <span class="edit-val" data-field="now">{{.Thread.Now}}</span><input class="edit-input" type="number" min="0" data-field="now" value="{{.Thread.Now}}"></span>
      <span class="meta-item metrics">レス数 <span class="edit-val" data-field="count">{{.Thread.Count}}</span><input class="edit-input" type="number" min="0" data-field="count" value="{{.Thread.Count}}"></span>
      <span class="meta-item metrics">未読 <span class="unread-value">{{if gt .Thread.Unread 0}}<span class="unread-badge">{{.Thread.Unread}}</span>{{else}}0{{end}}</span></span>
      <span class="meta-item metrics sync-time thread-updated" data-sort-value="{{.Thread.UpdatedAt}}">{{.Thread.UpdatedAt}}</span>
    </span>
    <span class="meta-controls">
    <span class="meta-item meta-folder">
      <form class="folder-form" method="post" action="/threads/folder/move">
        <input type="hidden" name="csrf" value="{{.CSRFToken}}">
        <input type="hidden" name="return_to" value="{{if .UnreadOnly}}/?unread=1{{else}}/{{end}}">
        <input type="hidden" name="url" value="{{.Thread.URL}}">
        <select name="folder" aria-label="フォルダ">
          <option value="" {{if eq .Thread.Folder ""}}selected{{end}}>未分類</option>
          {{range $f := .Folders}}<option value="{{$f}}" {{if eq $f $.Thread.Folder}}selected{{end}}>{{$f}}</option>{{end}}
        </select>
        <input type="text" name="new_folder" placeholder="新しいフォルダ名" title="入力すると新しいフォルダになります">
        <button type="submit">移動やで</button>
      </form>
    </span>
    <span class="meta-item meta-actions">
      <form class="delete-form" method="post" action="/threads/delete">
        <input type="hidden" name="csrf" value="{{.CSRFToken}}">
        <input type="hidden" name="url" value="{{.Thread.URL}}">
        <button class="delete-button" type="button" onclick="confirmDelete(this)">消すで</button>
      </form>
      <button class="save-button" type="button" onclick="saveThread(this)">保存するで</button>
    </span>
    </span>
  </div>
</article>`))

// renderThreadCard はスレ1件をカード HTML にするやつや。ページの
// テンプレートから {{threadCard . $.CSRFToken $.Folders $.UnreadOnly}} で
// 呼ぶで。スレ一覧と未読一覧で同じ関数を通すから、見た目も
// 機能もズレへん。
func renderThreadCard(thread store.ThreadRecord, csrfToken string, folders []string, unreadOnly bool) (template.HTML, error) {
	var buf bytes.Buffer
	if err := threadCardTmpl.Execute(&buf, threadCardData{
		Thread:     thread,
		CSRFToken:  csrfToken,
		Folders:    folders,
		UnreadOnly: unreadOnly,
	}); err != nil {
		return "", err
	}
	return template.HTML(buf.String()), nil
}

// threadCardsCSS はスレカードとソートバーの見た目や。スレ一覧と
// 未読一覧の両ページの <style> に入れるで。表のときの
// .table-wrap / table / th / td の流儀は捨てた — カードは
// div やから横スクロールも最小幅も要らへん。ダークの
// .save-button の塗り (theme.go) はここには置かへん：
// あっちの断片が決めとるからな。
const threadCardsCSS = `
    .thread-list {
      display: flex;
      flex-direction: column;
      gap: 12px;
    }

    .sort-bar {
      display: flex;
      flex-wrap: wrap;
      gap: 8px;
      align-items: center;
      margin-bottom: 12px;
    }

    .sort-bar .sort-label {
      color: var(--muted);
      font-size: 0.9rem;
    }

    /* .sort-bar button はベースと重なる指定（罫・角・padding・
       背景・文字色・太さ・cursor）を 1 行ずつ確認して削除した
       （§2.6.2）。ベースにない font: inherit だけ残す。
       .sort-bar button.active は全指定がベースと重なるため
       規則ごと削除した。 */
    .sort-bar button {
      font: inherit;
    }

    .thread-card {
      border: 1px solid var(--line);
      border-radius: 14px;
      padding: 12px 14px;
      background: rgba(255, 255, 255, 0.5);
    }

    /* 地は統一性レビュー F4 で変数にした：実際に勝っとったのは
       ベースの --card-unread-bg で、直書きティールは将来テーマ
       規則を変えたときに灰へ漏れる芽やったためや（計算スタイル
       は変わらへん）。 */
    .thread-card.has-unread {
      background: var(--card-unread-bg);
    }

    .thread-card.has-unread .card-title a {
      color: var(--accent-strong);
    }

    .thread-card:not(.has-unread) .card-title {
      color: var(--muted);
    }

    .card-title {
      font-weight: 700;
      font-size: 1.05rem;
      margin-bottom: 6px;
      overflow-wrap: break-word;
    }

    .card-title a {
      color: inherit;
    }

    .card-meta {
      display: flex;
      flex-wrap: wrap;
      gap: 6px 16px;
      align-items: center;
    }

    /* メタ情報（板名・種別・数値・日時）の包みや。デスク
       トップ幅の編集モードでは display: contents にして
       包み自体は無いものとして扱い、中身が従来どおり
       .card-meta の子として並ぶようにする。デスクトップ
       幅（非編集）では下の media query で固定幅のゾーンに
       して、後ろに続くプルダウンの左端を全カードで揃える。
       スマホ・タブレット幅（960px 以下）では下の media
       query で情報ゾーンとして独立した行にする。 */
    .meta-info {
      display: contents;
    }

    /* 操作系（フォルダ移動と削除・保存）の包みや。通常は
       display: contents で無いものとして扱い、中身が
       従来どおり .card-meta の子として並ぶ。スマホ・
       タブレット幅（960px 以下）では下の media query で
       nowrap の1行にして、「消すで」が単独行に落ちる
       のを防ぐ。 */
    .meta-controls {
      display: contents;
    }

    .meta-item {
      font-size: 0.95rem;
    }

    .meta-board {
      color: var(--muted);
      font-size: 0.92rem;
      overflow-wrap: break-word;
    }

    .meta-dir {
      font-weight: 700;
      color: var(--accent-strong);
    }

    .metrics {
      font-feature-settings: "tnum" 1;
      white-space: nowrap;
    }

    .unread-badge {
      display: inline-block;
      min-width: 2.2em;
      text-align: center;
      padding: 2px 8px;
      border-radius: 999px;
      background: var(--accent);
      color: #fff;
      font-weight: 700;
    }

    .archived-badge {
      display: inline-block;
      padding: 1px 8px;
      border-radius: 999px;
      border: 1px solid var(--muted);
      color: var(--muted);
      font-size: 0.8rem;
      font-weight: 700;
      white-space: nowrap;
    }

    /* 地は統一性レビュー F4 で変数にした（実際に勝っとったのは
       ベースの --panel。計算スタイルは変わらへん）。 */
    .dir-group-header {
      background: var(--panel);
      color: var(--accent-strong);
      font-weight: 700;
      font-size: 1.02rem;
      letter-spacing: 0.04em;
      padding: 10px 16px;
      border-radius: 12px;
    }

    /* 地は統一性レビュー F4 で変数にした（.dir-group-header と同じ）。 */
    .folder-group-header {
      background: var(--panel);
      color: var(--accent-strong);
      font-weight: 700;
      font-size: 1.1rem;
      letter-spacing: 0.04em;
      padding: 10px 16px;
      border-radius: 12px;
    }

    .folder-group-header .folder-name {
      margin-right: 12px;
    }

    .folder-group-header .folder-delete-form {
      display: inline;
    }

    .folder-delete-button {
      border: 1px solid var(--line);
      padding: 4px 12px;
      font: inherit;
      font-size: 0.85rem;
      font-weight: 700;
      cursor: pointer;
    }

    /* フォルダ移動フォームは折り返さへん：幅が足りんときは
       下の select / input が縮んで1行を保つ（カード行の
       1行化 2026-12-20。理由は .card-meta の media query 参照）。 */
    .folder-form {
      display: flex;
      flex-wrap: nowrap;
      gap: 6px;
      align-items: center;
      margin: 0;
    }

    .folder-form select, .folder-form input[type="text"] {
      font: inherit;
      padding: 6px 8px;
      border-radius: 8px;
      border: 1px solid var(--line);
      background: var(--paper, #fff);
      color: inherit;
      max-width: 140px;
    }

    .folder-form button {
      padding: 6px 10px;
      font: inherit;
      font-weight: 700;
      cursor: pointer;
      white-space: nowrap;
    }

    /* メタ行の縮み配分や：フォルダ移動フォーム（.meta-folder）
       だけが縮んで幅を吸収し、板名・数値・削除ボタンは
       縮めへん（伸びることもせえへん：収まるカードでは
       「消すで」が従来どおり「移動やで」の隣に来る）。
       例外は右揃えのための media query で、デスクトップ幅と
       タブレット帯（761〜960px）では .meta-folder が伸びて
       余白を吸収する（そちらを参照）。
       フォームの中では新しいフォルダ名の入力欄が一番縮み、
       select は現在のフォルダが読める幅を下限にする。
       入力欄・select に min-width があるのは、潰しすぎて
       使えんようになるのを防ぐためや。 */
    .meta-folder {
      flex: 0 1 auto;
      min-width: 0;
    }

    .meta-actions {
      flex: 0 0 auto;
    }

    .folder-form select {
      flex: 0 1 auto;
      min-width: 64px;
    }

    .folder-form input[type="text"] {
      flex: 1 1 auto;
      min-width: 48px;
    }

    .folder-form button {
      flex: 0 0 auto;
    }

    /* スマホ・タブレット幅（960px 以下）専用の並び（指摘 2026-12-20：iPhone ではメタ情報の折り返しの
       途中にフォルダフォームが割り込み、「消すで」が単独で
       最後の行に落ちて、カードごとに落ち方が違った）。
       情報と操作を別の行に分ける：.meta-info を全幅の
       情報ゾーンとして独立させ（中では自然に折り返して
       よい）、操作系は .meta-controls の nowrap の1行に
       まとめる。.card-meta は折り返し（wrap）のままだと、
       入らへん要素は縮まずに次の行へ回ってしまうため、
       操作行だけは包みの中で nowrap にして、幅の吸収を
       フォルダフォーム側の縮み（入力欄が一番縮み、
       select は下限まで縮む）で担う。「消すで」は
       縮めへん。編集モードでも同じ分け方で、「保存するで」が
       操作行に並ぶ。
       元はスマホ幅（760px 以下）だけが対象やったが、
       タブレット帯（761〜960px）は専用の並びが無くて
       項目ごとの折り返し任せになっており、実機
       タブレット（約853px）でカードごとに落ち方が違う
       崩れが出たため、対象を 960px 以下まで広げた
       （調査・試作・3区分チェック・セルフレビュー済み、
       計画書 §10.10）。タブレット帯ではさらに直後の
       media query で「消すで」を右端に揃える。 */
    @media (max-width: 960px) {
      .meta-info {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: 6px 12px;
        flex: 1 1 100%;
        min-width: 0;
      }

      .meta-controls {
        display: flex;
        flex-wrap: nowrap;
        align-items: center;
        gap: 16px;
        flex: 1 1 100%;
        min-width: 0;
      }
    }

    /* タブレット帯（761〜960px）では操作系4点を一塊のまま
       右寄せにし、「消すで」をカードの右端に揃える。当初は
       デスクトップ幅の右揃え（§10.6）と同じ仕組み
       （.meta-folder を伸ばし、フォーム内の余白は入力欄の
       左マージン auto が吸収）で select を左に残し、入力欄・
       「移動やで」・「消すで」だけを右へ寄せたが、実機確認で「プルダウンメニューがなぜ左に？」と指摘
       された（2026-12-20）。PC では select が情報ゾーンの
       直後（カードの中ほど）に来るから自然やが、タブレット
       では情報が別の行にあるため select だけが左端に孤立し、
       右の塊との間に大きな空白ができて一体感が無かった。
       そこでこの帯域では .meta-folder を伸ばさず（ベースの
       flex: 0 1 auto に戻す）入力欄のマージンも使わず、
       .meta-controls 自体を justify-content: flex-end で
       右詰めにする（GO 2026-12-20、計画書 §10.11、
       試作検証済み）。select・入力欄・「移動やで」・
       「消すで」が順序そのまま一塊で右へ寄り、空白は塊の
       左側に移る。要素の大きさは変えへん（入力欄は
       max-width 140px のまま）し、塊の内部の間隔は
       [6, 6, 16]px で均一や。編集モードでも同じで、
       「保存するで」も塊の右端に来る。スマホ幅（760px
       以下）では操作行に余白がほぼ無いため対象外で、
       従来どおり操作系が行いっぱいになる。 */
    @media (min-width: 761px) and (max-width: 960px) {
      .meta-controls {
        justify-content: flex-end;
      }

      .meta-folder {
        flex: 0 1 auto;
      }

      .folder-form input[type="text"] {
        margin-left: 0;
      }
    }

    /* デスクトップ幅（961px 以上）ではメタ行を必ず1行にする
       （指摘 2026-12-20：中身の長いカードだけ「消すで」が
       下の行に落ちて、カードごとに並びが違った）。板名・数値・
       ボタンは縮めず、幅の吸収は .meta-folder だけが担う。
       それでもフォントサイズ設定 100% の重いカードでは
       約90px 足りんかったため、デスクトップ幅に限りメタ行の
       文字を僅かに小さくする（0.95rem → 0.90rem、板名は
       0.92rem → 0.87rem）：flex の縮みだけでは1行に収まらず、
       板名を中で折るか行をはみ出させるしかなくなるための
       措置や。編集モードは数値入力欄ぶん幅が要るため対象外で、
       従来どおりフォルダ移動と「保存するで」が同じ行に
       まとまる折り返しを維持する。
       あわせて、プルダウン（select）より右側は右揃えにする
       （指摘 2026-12-20）：1行化だけでは余白のあるカードで
       「消すで」の右端の位置がカードごとにバラバラやった。
       .meta-folder を伸ばして行の余白を吸収し、フォームの中では
       入力欄の左マージン（auto）が余白を吸収する。これで
       入力欄・「移動やで」・「消すで」の塊が右へ寄って
       「消すで」の右端が全カードでカードの右端（内側）に揃い、
       プルダウンの位置は変わらへん。幅が足りんカードでは
       余白が 0 になり、従来どおり入力欄・select が下限まで
       縮む（右端の一致はその場合も保たれる）。 */
    @media (min-width: 961px) {
      body:not(.edit-mode) .card-meta {
        flex-wrap: nowrap;
        gap: 6px 8px;
      }

      body:not(.edit-mode) .card-meta .meta-item {
        font-size: 0.9rem;
      }

      body:not(.edit-mode) .card-meta .meta-board {
        font-size: 0.87rem;
      }

      body:not(.edit-mode) .card-meta .meta-board,
      body:not(.edit-mode) .card-meta .meta-dir,
      body:not(.edit-mode) .card-meta .metrics,
      body:not(.edit-mode) .card-meta .meta-actions {
        flex: 0 0 auto;
      }

      body:not(.edit-mode) .folder-form select {
        max-width: 112px;
      }

      /* 右揃え：.meta-folder が伸びて行の余白を吸収し
         （ベースの flex: 0 1 auto を上書きする）、フォーム内の
         余白は入力欄の左マージンが吸収する。入力欄は
         max-width 140px までしか伸びへんため、残りの余白は
         マージン側に回って塊ごと右へ寄る。 */
      body:not(.edit-mode) .card-meta .meta-folder {
        flex: 1 1 auto;
      }

      body:not(.edit-mode) .folder-form input[type="text"] {
        margin-left: auto;
      }

      /* プルダウンの列揃え（指摘 2026-12-20）：プルダウンの
         左端がメタ文字列の長さに引きずられてカードごとに
         ズレていたため、メタ情報（板名・種別・数値・日時）を
         固定幅のゾーン（.meta-info）に収める。ゾーン幅は
         flex-basis の min(40rem, 596px) や：40rem はフォント
         75% で実カード（cafe50・3桁数字）もストレスカード
         （4桁数字・長いフォルダ名）も省略なしに収まる値で、
         596px の上限はフォント 100% でゾーンが rem 換算の
         まま大きくなりすぎて、フォルダ移動フォームの最小幅を
         食い潰さへんための値や（100% の実カードも全テーマで
         上限側に収まる）。ゾーンは縮めへん（flex-shrink: 0）
         ため、幅の吸収は従来どおり .meta-folder が担い、余りが
         あるときはゾーンと .meta-folder が伸びを分け合う
         （どちらもカードによらへん幅やから、プルダウンの
         左端は全カードで一致する）。ゾーン内の間隔は 6px に
         して、そのぶん板名の入る余地を広げている。ゾーンに
         収まらへんカード（100% のストレスカード等）は
         板名だけが … で省略される（種別・数値・日時は
         縮めへん）。 */
      body:not(.edit-mode) .card-meta .meta-info {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-grow: 1;
        flex-shrink: 0;
        flex-basis: min(40rem, 596px);
        min-width: 0;
      }

      body:not(.edit-mode) .card-meta .meta-info .meta-board {
        flex: 0 1 auto;
        min-width: 0;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
      }
    }

    .delete-form {
      margin: 0;
    }

    /* 「消すで」の padding は 6px 10px：カード行内のボタンは
       行の高さを揃えるため、フォーム側のボタン（「移動やで」
       6px 10px）と同じ大きさにする、B'' の基準（10px 14px）
       へのカード行内だけの例外や（決定 2026-12-20、
       計画書 §10.8）。実際に効く規則は詳細度の都合で
       theme.go の役割規則側（.thread-card .delete-button の
       例外規則）に置いてあり、ここの宣言はその値に合わせて
       ある。色は B'' の危険色のまま。カード以外の B''
       （ゴミ箱・ユーザー管理・設定）は基準どおり 10px 14px。 */
    .delete-button {
      border: 0;
      border-radius: 999px;
      padding: 6px 10px;
      font: inherit;
      font-weight: 700;
      cursor: pointer;
    }

    .delete-button:hover {
      background: var(--danger-bg);
    }

    /* .save-button の背景・文字色（hover の背景も）は削除した：
       ベースの B 規則・B hover が決めるためや（§3.3・§2.2.2）。
       padding は「消すで」と同じく 6px 10px にする：編集
       モードで同じ行に並ぶボタン同士の高さを揃えるための
       カード行内の例外や（§10.8）。実際に効く規則は
       theme.go の役割規則側の例外規則に置いてある。
       display: none と body.edit-mode の表示規則は残す。
       ただし表示規則はカード内ボタン専用や：ヒーローの
       「新着チェックやで」も §2.4.2 で save-button になったため、
       ページ全体に効く書き方やとそっちまで隠れてしまう。
       カード内にスコープして両立させる（計画書 §2.4.2 と §3.3 の
       両立のための対処。最終判断は保留）。 */
    .thread-card .save-button {
      border: 0;
      border-radius: 999px;
      padding: 6px 10px;
      font: inherit;
      font-weight: 700;
      cursor: pointer;
      display: none;
    }

    /* .edit-toggle はベースと重なる指定（角・背景・文字色・
       太さ）を削除した（§2.6.2）。ベースにない罫・padding・
       font・cursor は残す。.edit-toggle.active は全指定が
       ベースと重なるため規則ごと削除した。 */
    .edit-toggle {
      border: 1px solid var(--line);
      padding: 8px 18px;
      font: inherit;
      cursor: pointer;
    }

    .edit-input {
      display: none;
      width: 72px;
      padding: 4px 8px;
      border: 1px solid var(--line);
      border-radius: 0;
      font: inherit;
      font-feature-settings: "tnum" 1;
      background: var(--input-bg);
      color: var(--ink);
    }

    body.edit-mode .edit-input {
      display: inline-block;
    }

    body.edit-mode .edit-val {
      display: none;
    }

    body.edit-mode .thread-card .save-button {
      display: inline-block;
    }

    body.edit-mode .delete-button {
      display: none;
    }

    /* .empty は全指定（padding: 40px 24px・中央寄せ・muted）が
       ベースの F 規則と重なり、ベースにない指定はなかったため
       規則ごと削除した（§2.4.6・§2.6.2）。 */
`

// threadCardsScript はスレカードの操作ぜんぶや：ソートバーでの
// 並べ替え、ページ内編集と保存、削除、フォルダ見出しの作り直し、
// タブバーの未読合計の歩調合わせや。スレ一覧と未読一覧の両ページ
// に同じもんを入れるで — 片方だけ直してズレるのを防ぐためや。
// カードは article.thread-card 1枚がスレ1件で、ソートに要る値は
// 全部 data-* に載せとる (タイトル・★・既読・現在位置・レス数・
// 未読・更新・URL・フォルダ)。表のときは td から読んどったけど、
// カードには列があらへんからな。
const threadCardsScript = `
    let threadSort = { key: 'default', direction: 'desc' };

    // 並べ替えとスクロール位置の保存・復元や (M2)。リロード（未読の
    // 取り直し・新着チェック完了の自動リロード・手動リロード・POST 遷移）
    // で並べ替えとスクロールが捨てられへんように、sessionStorage に
    // 1 セットで保存するで。タブごとの保存や（リロードは同じタブで
    // 起きるからな）。復元したら消さへん：次に一覧を開いたときも
    // 同じ並べ替えが残る方が使いやすいからな。
    function threadSortStorageKey() {
      const isUnread = new URLSearchParams(window.location.search).get('unread') === '1';
      return isUnread ? 'nanjsync-thread-sort-v1:unread' : 'nanjsync-thread-sort-v1:all';
    }
    const knownThreadSortKeys = ['default', 'thread', 'dir', 'read', 'now', 'count', 'unread', 'updated_at'];

    function threadSortStateUser() {
      const badge = document.getElementById('list-user-badge');
      return badge ? (badge.dataset.username || '') : '';
    }

    function saveThreadSortState() {
      try {
        const state = {
          key: threadSort.key,
          direction: threadSort.direction,
          scrollY: window.scrollY || 0,
          unread: new URLSearchParams(window.location.search).get('unread') === '1',
          user: threadSortStateUser(),
        };
        window.sessionStorage.setItem(threadSortStorageKey(), JSON.stringify(state));
      } catch (e) { /* sessionStorage が使えへんときは復元せえへんだけや */ }
    }

    function loadThreadSortState() {
      try {
        const raw = window.sessionStorage.getItem(threadSortStorageKey());
        if (!raw) { return null; }
        const state = JSON.parse(raw);
        if (!state || knownThreadSortKeys.indexOf(state.key) === -1) { return null; }
        if (state.direction !== 'asc' && state.direction !== 'desc') { return null; }
        if (state.unread !== (new URLSearchParams(window.location.search).get('unread') === '1')) { return null; }
        if (state.user !== threadSortStateUser()) { return null; }
        if (typeof state.scrollY !== 'number' || state.scrollY < 0) { return null; }
        return state;
      } catch (e) { return null; }
    }

    // ソートバーの active／↑↓ を threadSort に合わせるで。
    // sortThreadsByKey と復元の両方から使うんや。
    function markSortBarButtons() {
      document.querySelectorAll('.sort-bar button[data-sort-key]').forEach(b => {
        b.classList.remove('active');
        const base = b.dataset.baseLabel || b.textContent.replace(/ [↑↓]$/, '');
        b.dataset.baseLabel = base;
        b.textContent = base;
      });
      const btn = document.querySelector('.sort-bar button[data-sort-key="' + threadSort.key + '"]');
      if (!btn) { return; }
      const mark = threadSort.key === 'default' ? '' : (threadSort.direction === 'asc' ? ' ↑' : ' ↓');
      const base = btn.dataset.baseLabel || btn.textContent.replace(/ [↑↓]$/, '');
      btn.dataset.baseLabel = base;
      btn.textContent = base + mark;
      btn.classList.add('active');
    }

    function restoreThreadSortState() {
      const state = loadThreadSortState();
      if (!state) { return null; }
      threadSort.key = state.key;
      threadSort.direction = state.direction;
      markSortBarButtons();
      return state;
    }

    function restoreThreadScrollPosition(state) {
      if (!state) { return; }
      // ソート適用後・requestAnimationFrame 後にスクロールを戻すで。
      // scrollRestoration は既定の auto のまま（ブラウザ任せ）にして、
      // こっちが後から上書きするんや。
      requestAnimationFrame(() => { window.scrollTo(0, state.scrollY); });
    }

    // 自動リロード・手動リロード・POST 遷移のどれでも、離れる直前に
    // 並べ替えとスクロール位置を保存するで。各 location.reload() の
    // 直前に書く設計やと、手動リロードや POST 遷移ではスクロールが
    // 戻らへん不整合が残るからな。
    window.addEventListener('beforeunload', () => { saveThreadSortState(); });

    function formatFullDateTime(date) {
      return new Intl.DateTimeFormat(undefined, {
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
      }).format(date);
    }

    function formatShortDateTime(date) {
      return new Intl.DateTimeFormat(undefined, {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
      }).format(date);
    }

    function getThreadSortValue(card, key) {
      const attr = { thread: 'title', dir: 'dir', read: 'read', now: 'now', count: 'count', unread: 'unread', updated_at: 'updated' }[key];
      if (!attr) {
        return '';
      }
      const raw = (card.dataset[attr] || '').trim();
      if (key === 'read' || key === 'now' || key === 'count' || key === 'unread') {
        const n = Number(raw);
        return Number.isNaN(n) ? 0 : n;
      }
      if (key === 'updated_at') {
        const t = Date.parse(raw);
        return Number.isNaN(t) ? 0 : t;
      }
      return raw.toLowerCase();
    }

    function threadRowURL(card) {
      return (card.dataset.url || '').trim();
    }

    function threadRowDir(card) {
      return card.dataset.dir || '';
    }

    function threadRowFolder(card) {
      return card.dataset.folder || '';
    }

    function threadRowTitle(card) {
      return card.dataset.title || '';
    }

    // Dir 文字列に符号化された ChMate の星ランクや (サーバー側の
    // dirStarRank): ☆ はランク 0、★ はランク 1、★★★★★ の
    // ランク 5 までや。純粋な星ランクやない文字列は null やで
    function dirStarRank(dir) {
      const trimmed = (dir || '').trim();
      if (trimmed === '') {
        return null;
      }
      let rank = 0;
      for (const ch of trimmed) {
        if (ch === '★') {
          rank++;
        } else if (ch !== '☆') {
          return null;
        }
      }
      return rank;
    }

    // Unicode コードポイントでの文字列比較や。サーバーの UTF-8
    // 文字列のバイト単位比較に合わせとる。素の < は UTF-16
    // コード単位で比較するから、astral な文字 (サロゲートペア、
    // 最初の単位は U+D800–U+DBFF) が、サーバーが後ろに置く
    // U+E000–U+FFFF の BMP 文字より前に来てしまう — そうなると
    // それらの範囲が混ざったタイトルでミラーがサーバーの順序
    // からずれるんや
    function compareCodePoints(a, b) {
      const ai = Array.from(a);
      const bi = Array.from(b);
      const n = Math.min(ai.length, bi.length);
      for (let i = 0; i < n; i++) {
        const ac = ai[i].codePointAt(0);
        const bc = bi[i].codePointAt(0);
        if (ac !== bc) {
          return ac < bc ? -1 : 1;
        }
      }
      if (ai.length === bi.length) {
        return 0;
      }
      return ai.length < bi.length ? -1 : 1;
    }

    function compareThreadDirs(a, b) {
      const ra = dirStarRank(a);
      const rb = dirStarRank(b);
      if (ra !== null && rb !== null) {
        if (ra !== rb) {
          return ra - rb;
        }
      } else if (ra !== null) {
        return -1;
      } else if (rb !== null) {
        return 1;
      }
      return compareCodePoints(a, b);
    }

    // サーバーの正規リスト順序をミラーしたやつや。ページ内の
    // 再ソート (初回パスと、インライン編集の後) が、新鮮な
    // ページ読み込みが各行を置く場所にちょうど着くようにや。
    // その順序 (サーバー側の groupThreadsByFolder) は
    // フォルダ順 (未分類は一番下)、次に星ランク (Dir) グループ、
    // スレタイトル、URL が最後のタイブレークや。未読状態と板は
    // 一切関係あらへん — 1つの板のスレが集まって見えるのは、
    // タイトルがプレフィックスを共有しとるからだけや。代わりに
    // 読み込み時に単一列でソートしたら、グループ化が黙って潰れて
    // しまうで
    function compareFolderNames(a, b) {
      if (a === '' && b === '') {
        return 0;
      }
      if (a === '') {
        return 1;
      }
      if (b === '') {
        return -1;
      }
      return compareCodePoints(a, b);
    }

    function compareDefaultThreadRows(a, b) {
      const folderCmp = compareFolderNames(threadRowFolder(a), threadRowFolder(b));
      if (folderCmp !== 0) {
        return folderCmp;
      }
      const dirCmp = compareThreadDirs(threadRowDir(a), threadRowDir(b));
      if (dirCmp !== 0) {
        return dirCmp;
      }
      const aTitle = threadRowTitle(a);
      const bTitle = threadRowTitle(b);
      if (aTitle !== bTitle) {
        return compareCodePoints(aTitle, bTitle);
      }
      return compareCodePoints(threadRowURL(a), threadRowURL(b));
    }

    function makeDirGroupHeader(dir) {
      const el = document.createElement('div');
      el.className = 'dir-group-header';
      el.textContent = dir;
      return el;
    }

    function makeFolderGroupHeader(folder, count) {
      const el = document.createElement('div');
      el.className = 'folder-group-header';
      const label = document.createElement('span');
      label.className = 'folder-name';
      label.textContent = '📁 ' + (folder || '未分類') + ' (' + count + '件)';
      el.appendChild(label);
      if (folder) {
        const form = document.createElement('form');
        form.className = 'folder-delete-form';
        form.method = 'post';
        form.action = '/threads/folder/delete';
        form.onsubmit = () => confirm('このフォルダを消しますか？中のスレは未分類に戻ります。');
        const csrf = document.createElement('input');
        csrf.type = 'hidden';
        csrf.name = 'csrf';
        csrf.value = csrfToken();
        // 送信したあとも今の表示（スレ一覧か未読表示か）に留まるで。
        // いまの URL のクエリに unread=1 があったら未読表示や。
        const back = document.createElement('input');
        back.type = 'hidden';
        back.name = 'return_to';
        back.value = new URLSearchParams(window.location.search).get('unread') === '1' ? '/?unread=1' : '/';
        const name = document.createElement('input');
        name.type = 'hidden';
        name.name = 'folder';
        name.value = folder;
        const btn = document.createElement('button');
        btn.className = 'folder-delete-button';
        btn.type = 'submit';
        btn.textContent = 'フォルダを消すで';
        form.appendChild(csrf);
        form.appendChild(back);
        form.appendChild(name);
        form.appendChild(btn);
        el.appendChild(form);
      }
      return el;
    }

    function applyThreadSort() {
      const list = document.querySelector('#threads-list');
      if (!list || !threadSort.key) {
        return;
      }

      const cards = Array.from(list.querySelectorAll('.thread-card'));
      // Dir グループヘッダとフォルダヘッダは既定順の
      // グループ化だけを出す。それ以外は何もせえへん: 既定ソートは
      // グループ境界でそれらを作り直して、単一列ソートは落とすから、
      // ヘッダが間違ったカードのラベルになることは絶対あらへんで
      list.querySelectorAll('.dir-group-header, .folder-group-header').forEach(header => header.remove());
      if (threadSort.key === 'default') {
        cards.sort(compareDefaultThreadRows);
        const folderCounts = Object.create(null);
        cards.forEach(card => {
          const folder = threadRowFolder(card);
          folderCounts[folder] = (folderCounts[folder] || 0) + 1;
        });
        let lastFolder = null;
        let lastDir = null;
        cards.forEach(card => {
          const folder = threadRowFolder(card);
          if (folder !== lastFolder) {
            list.appendChild(makeFolderGroupHeader(folder, folderCounts[folder]));
            lastFolder = folder;
            lastDir = null;
          }
          const dir = threadRowDir(card);
          if (dir !== lastDir) {
            list.appendChild(makeDirGroupHeader(dir));
            lastDir = dir;
          }
          list.appendChild(card);
        });
      } else {
        cards.sort((a, b) => {
          if (threadSort.key === 'dir') {
            const cmp = compareThreadDirs(threadRowDir(a), threadRowDir(b));
            if (cmp !== 0) {
              return threadSort.direction === 'asc' ? cmp : -cmp;
            }
            return threadRowURL(a).localeCompare(threadRowURL(b));
          }
          const av = getThreadSortValue(a, threadSort.key);
          const bv = getThreadSortValue(b, threadSort.key);
          if (av < bv) {
            return threadSort.direction === 'asc' ? -1 : 1;
          }
          if (av > bv) {
            return threadSort.direction === 'asc' ? 1 : -1;
          }
          return threadRowURL(a).localeCompare(threadRowURL(b));
        });
        cards.forEach(card => list.appendChild(card));
      }
    }

    function sortThreadsByKey(btn) {
      const key = btn.dataset.sortKey;
      if (!key) {
        return;
      }

      if (key === 'default') {
        threadSort.key = 'default';
      } else if (threadSort.key === key) {
        threadSort.direction = threadSort.direction === 'asc' ? 'desc' : 'asc';
      } else {
        threadSort.key = key;
        threadSort.direction = key === 'updated_at' ? 'desc' : 'asc';
      }

      markSortBarButtons();

      applyThreadSort();
      saveThreadSortState();
    }

    // タブバーの未読合計はサーバー描画や; 下のページ内編集と
    // 削除は、自分らのカードに適用する差分でそれを歩調合わせ
    // しとるから、次のページ読み込みまでバーが画面のカードと
    // 食い違うことはあらへんで
    function adjustTabUnreadTotal(delta) {
      if (!delta) {
        return;
      }
      const el = document.querySelector('nav.tabbar .tab-count');
      if (!el) {
        return;
      }
      const current = parseInt(el.textContent, 10);
      if (Number.isNaN(current)) {
        return;
      }
      const next = Math.max(0, current + delta);
      el.textContent = next;
      el.setAttribute('data-total-unread', String(next));
    }

    function showNotice(msg) {
      let el = document.getElementById('admin-message');
      if (!el) {
        el = document.createElement('p');
        el.id = 'admin-message';
        el.className = 'notice';
        const anchor = document.querySelector('.hero') || document.querySelector('.shell h1');
        if (anchor) {
          anchor.insertAdjacentElement('afterend', el);
        } else {
          document.querySelector('.shell').prepend(el);
        }
      }
      el.textContent = msg;
      el.style.display = '';
      el.style.opacity = '';
      // 一時的なお知らせやから 8 秒でフェードして消えるで。連打されたら
      // タイマーを入れ直す（フェード開始済みでも消去予約ごと取り消す）。
      if (el._dismissTimer) { clearTimeout(el._dismissTimer); }
      if (el._removeTimer) { clearTimeout(el._removeTimer); }
      el._dismissTimer = setTimeout(() => {
        el.style.transition = 'opacity 0.5s';
        el.style.opacity = '0';
        el._removeTimer = setTimeout(() => el.remove(), 500);
      }, 8000);
    }

    async function parseJSONOrError(res) {
      const ct = (res.headers.get('content-type') || '').toLowerCase();
      if (ct.includes('application/json')) {
        return await res.json();
      }
      const text = (await res.text()).trim();
      return { ok: false, message: text || ('エラーやで (' + res.status + ')') };
    }

    // CSRF トークンは cookie から読むんや (double-submit や)。
    function csrfToken() {
      const m = document.cookie.match(/(?:^|; )nanjsync_csrf=([^;]*)/);
      return m ? decodeURIComponent(m[1]) : '';
    }

    function confirmDelete(btn) {
      if (btn.dataset.confirm !== 'true') {
        btn.dataset.confirm = 'true';
        btn.innerText = 'マジで消すで';
        btn.style.backgroundColor = '#b42318';
        btn.style.color = '#fff';
        if (btn._confirmTimer) { clearTimeout(btn._confirmTimer); }
        btn._confirmTimer = setTimeout(() => {
          btn.dataset.confirm = 'false';
          btn.innerText = '消すで';
          btn.style.backgroundColor = 'var(--danger-bg)';
          btn.style.color = 'var(--danger)';
        }, 3000);
      } else {
        if (btn._confirmTimer) { clearTimeout(btn._confirmTimer); btn._confirmTimer = null; }
        const card = btn.closest('.thread-card');
        const form = btn.closest('.delete-form');
        const threadUrl = form.querySelector('input[name="url"]').value;
        const body = new URLSearchParams({ url: threadUrl, csrf: csrfToken() });

        btn.disabled = true;
        btn.textContent = '...';

        fetch('/threads/delete', {
          method: 'POST',
          headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'Accept': 'application/json' },
          body: body.toString(),
        })
          .then(parseJSONOrError)
          .then(data => {
            showNotice(data.message || (data.ok ? '消したで' : '消せんかったわ'));
            if (data.ok) {
              const removedUnread = Number(card.dataset.unread || 0);
              card.remove();
              adjustTabUnreadTotal(-removedUnread);
              applyThreadSort();
              const badge = document.getElementById('list-user-badge');
              if (badge) {
                const remain = document.querySelectorAll('#threads-list .thread-card').length;
                badge.textContent = badge.textContent.replace(/\d+ 件やで/, remain + ' 件やで');
              }
            } else {
              btn.textContent = '消すで';
              btn.disabled = false;
              btn.dataset.confirm = 'false';
              btn.style.backgroundColor = 'var(--danger-bg)';
              btn.style.color = 'var(--danger)';
            }
          })
          .catch(() => {
            alert('通信エラーやわ');
            btn.textContent = '消すで';
            btn.disabled = false;
            btn.dataset.confirm = 'false';
            btn.style.backgroundColor = 'var(--danger-bg)';
            btn.style.color = 'var(--danger)';
          });
      }
    }

    function toggleEdit(btn) {
      const isEdit = document.body.classList.toggle('edit-mode');
      btn.classList.toggle('active', isEdit);
      btn.textContent = isEdit ? '編集やめる' : '編集やで';
    }

    function saveThread(btn) {
      const card = btn.closest('.thread-card');
      const url = card.dataset.url;
      const prevRead = card.querySelector('.edit-val[data-field="read"]').textContent.trim();
      const prevNow = card.querySelector('.edit-val[data-field="now"]').textContent.trim();
      const prevCount = card.querySelector('.edit-val[data-field="count"]').textContent.trim();
      const readRaw = card.querySelector('.edit-input[data-field="read"]').value.trim();
      const nowRaw  = card.querySelector('.edit-input[data-field="now"]').value.trim();
      const countRaw = card.querySelector('.edit-input[data-field="count"]').value.trim();
      const read = readRaw === '' ? '0' : readRaw;
      const now  = nowRaw === '' ? '0' : nowRaw;
      const count = countRaw === '' ? '0' : countRaw;

      const body = new URLSearchParams({ url, read, now, count, csrf: csrfToken() });

      btn.disabled = true;
      btn.textContent = '...';

      fetch('/threads/update', {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'Accept': 'application/json' },
        body: body.toString(),
      })
        .then(parseJSONOrError)
        .then(data => {
          if (data.ok) {
            card.querySelector('.edit-val[data-field="read"]').textContent = read;
            card.querySelector('.edit-val[data-field="now"]').textContent  = now;
            card.querySelector('.edit-val[data-field="count"]').textContent = count;
            card.dataset.read = read;
            card.dataset.now = now;
            card.dataset.count = count;

            const unread = Math.max(0, Number(count) - Number(read));
            card.dataset.unread = unread;
            const unreadEl = card.querySelector('.unread-value');
            unreadEl.innerHTML = unread > 0 ? '<span class="unread-badge">' + unread + '</span>' : '0';
            card.classList.toggle('has-unread', unread > 0);
            const prevUnread = Math.max(0, Number(prevCount) - Number(prevRead));
            adjustTabUnreadTotal(unread - prevUnread);

            const progressChanged = prevRead !== String(read) || prevNow !== String(now) || prevCount !== String(count);
            if (progressChanged) {
              const nowIso = new Date().toISOString();
              const updatedEl = card.querySelector('.thread-updated');
              card.dataset.updated = nowIso;
              updatedEl.dataset.sortValue = nowIso;
              updatedEl.textContent = formatShortDateTime(new Date(nowIso));
              updatedEl.title = formatFullDateTime(new Date(nowIso));
            }

            applyThreadSort();
            btn.textContent = 'できたで';
            setTimeout(() => { btn.textContent = '保存するで'; btn.disabled = false; }, 1500);
          } else {
            alert(data.message || '保存できんかったわ');
            btn.textContent = '保存するで';
            btn.disabled = false;
          }
        })
        .catch(() => {
          alert('通信エラーやわ');
          btn.textContent = '保存するで';
          btn.disabled = false;
        });
    }

    document.addEventListener('DOMContentLoaded', () => {
      document.querySelectorAll('.sync-time').forEach(el => {
        const raw = (el.dataset.sortValue || el.textContent || '').trim();
        const d = new Date(raw);
        if(!isNaN(d)) {
          el.textContent = formatShortDateTime(d);
          el.title = formatFullDateTime(d);
        }
      });

      // サーバーは正規の順序 (星ランク、次にタイトル) で描く;
      // 対応するクライアント側の既定を再適用したらその順序が
      // 保たれる。単一列ソートに潰れてしまうのとはちゃうで。
      // 保存されとる並べ替えがあったら、既存の applyThreadSort()
      // を呼ぶ前に threadSort にセットするで。別リスナーで後から
      // 上書きしたら二重適用とチラつきになるからな。
      const savedSort = restoreThreadSortState();
      applyThreadSort();
      restoreThreadScrollPosition(savedSort);
    });
`
