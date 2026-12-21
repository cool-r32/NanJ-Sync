package app

import (
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/store"
)

// カード行の1行化（2026-12-20、指摘）の回帰テストや。
// 中身の長いカードだけ「消すで」が下の行に落ちていた問題で、
// デスクトップ幅（961px 以上）では .card-meta を nowrap にし、
// 幅の吸収はフォルダ移動フォームだけが担う。実ブラウザでの
// 全幅・全フォント実測は ~/workspace/ns-fix/verify-cardrow/ にある。

// cardRowMediaBlock は threadCardsCSS から
// @media (min-width: 961px) のブロックを取り出す（その後ろに
// あるのは通常の規則だけや。max-width 側の media query は
// このブロックより前に置いてある）。
func cardRowMediaBlock(t *testing.T) string {
	t.Helper()
	start := strings.Index(threadCardsCSS, "@media (min-width: 961px)")
	if start < 0 {
		t.Fatalf("threadCardsCSS should contain the desktop media query for the card row fix")
	}
	return threadCardsCSS[start:]
}

func TestCardRowDesktopNowrap(t *testing.T) {
	block := cardRowMediaBlock(t)
	// 編集モードは対象外（数値入力欄ぶんの幅が要るため、
	// 従来の折り返しを維持する）。
	if !strings.Contains(block, "body:not(.edit-mode) .card-meta {\n        flex-wrap: nowrap;") {
		t.Errorf("desktop .card-meta should be nowrap outside edit mode (card row fix)")
	}
	if !strings.Contains(block, "gap: 6px 8px;") {
		t.Errorf("desktop .card-meta gap should be 6px 8px (card row fix)")
	}
	// 板名・種別・数値・ボタン置き場は縮めない。
	if !strings.Contains(block, "body:not(.edit-mode) .card-meta .meta-actions {\n        flex: 0 0 auto;") {
		t.Errorf("desktop meta items (board/dir/metrics/actions) should not shrink (card row fix)")
	}
	// flex の縮みだけでは 100% フォントの重いカードが約90px
	// 足りなかったため、デスクトップ幅だけメタ行の文字を
	// 僅かに小さくする（パレットの色値は変えていない）。
	if !strings.Contains(block, "body:not(.edit-mode) .card-meta .meta-item {\n        font-size: 0.9rem;") {
		t.Errorf("desktop .meta-item font-size should be 0.9rem (card row fix)")
	}
	if !strings.Contains(block, "body:not(.edit-mode) .card-meta .meta-board {\n        font-size: 0.87rem;") {
		t.Errorf("desktop .meta-board font-size should be 0.87rem (card row fix)")
	}
	if !strings.Contains(block, "body:not(.edit-mode) .folder-form select {\n        max-width: 112px;") {
		t.Errorf("desktop folder select max-width should be 112px (card row fix)")
	}
}

// プルダウンより右側の右揃え（2026-12-20、指摘）の回帰テストや。
// デスクトップ幅では .meta-folder が伸びて行の余白を吸収し、
// フォーム内の余白は入力欄の左マージン（auto）が吸収する。
// これで「消すで」の右端が全カードでカードの右端（内側）に揃う。
// 実ブラウザでの全幅・全フォント実測は
// ~/workspace/ns-fix/verify-cardrow/rightalign/ にある。
func TestCardRowDesktopRightAlign(t *testing.T) {
	block := cardRowMediaBlock(t)
	// .meta-folder はデスクトップ幅だけ伸びる（ベースの
	// flex: 0 1 auto を上書き）。編集モードは対象外。
	if !strings.Contains(block, "body:not(.edit-mode) .card-meta .meta-folder {\n        flex: 1 1 auto;") {
		t.Errorf("desktop .meta-folder should grow to absorb the row's slack (right-align fix)")
	}
	// フォーム内の余白は入力欄の左マージンが吸収し、入力欄・
	// 「移動やで」・「消すで」の塊が右へ寄る。プルダウンの
	// 位置は変わらへん。
	if !strings.Contains(block, "body:not(.edit-mode) .folder-form input[type=\"text\"] {\n        margin-left: auto;") {
		t.Errorf("desktop folder input should push the right block with margin-left: auto (right-align fix)")
	}
	// ベース（狭幅・編集モード）の .meta-folder は従来どおり
	// 伸びへんこと。
	if !strings.Contains(threadCardsCSS, ".meta-folder {\n      flex: 0 1 auto;\n      min-width: 0;") {
		t.Errorf("base .meta-folder should stay flex: 0 1 auto outside the desktop media query (right-align fix)")
	}
}

// プルダウンの列揃え（2026-12-20、指摘）の回帰テストや。
// プルダウンの左端がメタ文字列の長さに引きずられてカードごとに
// ズレていたため、メタ情報を固定幅のゾーン（.meta-info）に
// 収める。狭い幅と編集モードでは display: contents で包みを
// 無いものとして扱い、従来の並びを変えへん。実ブラウザでの
// 全幅・全フォント実測は
// ~/workspace/ns-fix/verify-cardrow/selectalign/ にある。
func TestCardRowDesktopSelectAlign(t *testing.T) {
	// テンプレート：メタ情報（板名〜日時）が .meta-info で
	// 包まれ、フォルダ移動フォームは包みの外にあること。
	html, err := renderThreadCard(store.ThreadRecord{
		URL:   "https://kizuna.5ch.io/test/read.cgi/cafe50/2001/",
		Title: "50代・芦田愛菜 ファンクラブ Part23",
		Dir:   "★",
		Read:  489, Now: 489, Count: 491,
		UpdatedAt: "2026-12-20 05:12:00",
	}, "csrf", nil, false)
	if err != nil {
		t.Fatalf("renderThreadCard: %v", err)
	}
	body := string(html)
	markers := []string{
		`<span class="meta-info">`,
		`<span class="meta-item meta-board">`,
		`<span class="meta-item metrics sync-time thread-updated"`,
		`<span class="meta-item meta-folder">`,
	}
	pos := -1
	for _, marker := range markers {
		next := strings.Index(body[pos+1:], marker)
		if next < 0 {
			t.Fatalf("marker %q not found (in order) in rendered card", marker)
		}
		pos += next + 1
	}
	// ベース（狭い幅・編集モード）では包みを無いものとして扱う。
	if !strings.Contains(threadCardsCSS, ".meta-info {\n      display: contents;") {
		t.Errorf(".meta-info should be display: contents outside the desktop media query (select-align fix)")
	}
	block := cardRowMediaBlock(t)
	// デスクトップ幅では固定幅のゾーンにする。ゾーンは
	// 縮めへん（縮むと左端がまたズレる）。
	if !strings.Contains(block, "body:not(.edit-mode) .card-meta .meta-info {\n        display: flex;") {
		t.Errorf("desktop .meta-info should be a flex zone (select-align fix)")
	}
	if !strings.Contains(block, "flex-basis: min(40rem, 596px);") {
		t.Errorf("desktop .meta-info flex-basis should be min(40rem, 596px) (select-align fix)")
	}
	if !strings.Contains(block, "flex-shrink: 0;") {
		t.Errorf("desktop .meta-info should not shrink (select-align fix)")
	}
	// ゾーンに収まらへんときは板名だけが … で省略される。
	if !strings.Contains(block, "body:not(.edit-mode) .card-meta .meta-info .meta-board {") {
		t.Errorf("desktop zone should have a board rule (select-align fix)")
	}
	if !strings.Contains(block, "text-overflow: ellipsis;") {
		t.Errorf("desktop zone board should ellipsize (select-align fix)")
	}
}

// カード行内のボタンの小型化（2026-12-20、決定）の
// 回帰テストや。「消すで」だけが隣の「移動やで」より大きく
// 見えたため、カード行内のボタンは全部フォーム側のボタンと
// 同じ padding（6px 10px）に揃える。これは B” の基準
// （10px 14px）と B の基準（10px 18px）へのカード行内だけの
// 例外（計画書 §10.8）で、カード以外のボタンは変えへん。
// 実際に効く規則は詳細度の都合で theme.go の役割規則側に
// 置く（ページ CSS の同名規則は baseSel の役割規則に負ける
// ため）。実ブラウザでの高さ実測は
// ~/workspace/ns-fix/verify-cardrow/deletebtn/ にある。
func TestCardRowButtonsMatchFormSize(t *testing.T) {
	// 役割規則側の例外：カード内の「消すで」「保存するで」だけ
	// padding 6px 10px（baseSel で展開された形で確かめる）。
	if !lineContainingAll(".thread-card .delete-button", ".thread-card .save-button", "padding: 6px 10px;") {
		t.Errorf("base role rules should carry the card-row exception: .thread-card .delete-button/.save-button at padding 6px 10px (§10.8)")
	}
	// 基準は不変：カード以外の B'' は 10px 14px のまま。
	if !hasTopbarRule(".delete-button", "border-radius: 0; padding: 10px 14px; font-weight: 700;") {
		t.Errorf("base B'' rule (.delete-button) should keep padding: 10px 14px outside cards (§10.8)")
	}
	// ページ CSS 側の宣言も例外の値に合わせてあること（古い
	// 10px 14px が残っていないこと）。
	if !strings.Contains(threadCardsCSS, ".delete-button {\n      border: 0;\n      border-radius: 999px;\n      padding: 6px 10px;") {
		t.Errorf("card .delete-button should declare padding: 6px 10px (§10.8)")
	}
	if !strings.Contains(threadCardsCSS, ".thread-card .save-button {\n      border: 0;\n      border-radius: 999px;\n      padding: 6px 10px;") {
		t.Errorf("card .save-button should declare padding: 6px 10px (§10.8)")
	}
	if strings.Contains(threadCardsCSS, "padding: 10px 14px;") {
		t.Errorf("threadCardsCSS should not keep the old 10px 14px button padding (§10.8)")
	}
}

// スマホ・タブレット幅の並び（2026-12-20、指摘）の
// 回帰テストや。狭い幅ではメタ情報の折り返しの途中に
// フォルダフォームが割り込み、「消すで」が単独で最後の行に
// 落ちて、カードごとに落ち方が違った。960px 以下では
// 情報ゾーン（.meta-info）と操作行（.meta-controls）を別の
// 行に分け、操作系は nowrap の1行に必ず収める。961px 以上は
// 無変更。元はスマホ幅（760px 以下）だけが対象やったが、
// タブレット帯（761〜960px）も同じ崩れが出たため対象を
// 広げた（計画書 §10.10）。実ブラウザでの全幅・全フォント
// 実測は ~/workspace/ns-fix/verify-cardrow/phonelayout/ と
// ~/workspace/ns-fix/verify-cardrow/tabletband/final/ にある。
func cardRowPhoneMediaBlock(t *testing.T) string {
	t.Helper()
	start := strings.Index(threadCardsCSS, "@media (max-width: 960px)")
	if start < 0 {
		t.Fatalf("threadCardsCSS should contain the phone media query for the phone layout fix")
	}
	end := strings.Index(threadCardsCSS[start:], "@media (min-width: 961px)")
	if end < 0 {
		t.Fatalf("phone media block should be followed by the desktop media query")
	}
	return threadCardsCSS[start : start+end]
}

func TestCardRowPhoneLayout(t *testing.T) {
	// テンプレート：操作系（フォルダ移動と削除・保存）が
	// .meta-controls で包まれ、情報ゾーンとは別になっている
	// こと。
	html, err := renderThreadCard(store.ThreadRecord{
		URL:   "https://kizuna.5ch.io/test/read.cgi/cafe50/2001/",
		Title: "50代・芦田愛菜 ファンクラブ Part23",
		Dir:   "★",
		Read:  489, Now: 489, Count: 491,
		UpdatedAt: "2026-12-20 05:12:00",
	}, "csrf", nil, false)
	if err != nil {
		t.Fatalf("renderThreadCard: %v", err)
	}
	body := string(html)
	markers := []string{
		`<span class="meta-info">`,
		`<span class="meta-controls">`,
		`<span class="meta-item meta-folder">`,
		`<span class="meta-item meta-actions">`,
	}
	pos := -1
	for _, marker := range markers {
		next := strings.Index(body[pos+1:], marker)
		if next < 0 {
			t.Fatalf("marker %q not found (in order) in rendered card", marker)
		}
		pos += next + 1
	}
	// ベース（961px 以上）では包みを無いものとして扱い、
	// 従来の並びを変えへんこと。
	if !strings.Contains(threadCardsCSS, ".meta-controls {\n      display: contents;") {
		t.Errorf(".meta-controls should be display: contents outside the phone media query (phone layout fix)")
	}
	block := cardRowPhoneMediaBlock(t)
	// 情報ゾーンは全幅を取り、中で折り返す。
	if !strings.Contains(block, ".meta-info {\n        display: flex;") {
		t.Errorf("phone .meta-info should be a flex zone (phone layout fix)")
	}
	if !strings.Contains(block, "flex: 1 1 100%;") {
		t.Errorf("phone .meta-info should take the full row width (phone layout fix)")
	}
	// 操作行は nowrap の1行：入らへん分はフォルダフォーム側が
	// 縮んで吸収し、「消すで」は落ちへん。
	if !strings.Contains(block, ".meta-controls {\n        display: flex;\n        flex-wrap: nowrap;") {
		t.Errorf("phone .meta-controls should be a nowrap flex row (phone layout fix)")
	}
}

// タブレット帯の操作系クラスタ右寄せ（2026-12-20、GO）の回帰テストや。スマホ並びを 960px まで広げただけ
// では、操作系は自然な大きさのまま左詰めになり、タブレット
// 帯では操作行の右側が空白になった。当初は PC の並び
// （§10.6）と同じ仕組み（.meta-folder が伸びて余白を吸収
// し、入力欄の左マージン auto で右の塊を寄せる）で select
// を左に残したが、実機確認で「プルダウンメニューが
// なぜ左に？」と指摘された：タブレットでは情報が別の行に
// あるため select だけが左端に孤立した。そこで 761〜960px
// では .meta-controls 自体を justify-content: flex-end で
// 右詰めにし、select・入力欄・「移動やで」・「消すで」を
// 一塊のまま右へ寄せる（計画書 §10.11、試作検証済み）。
// .meta-folder は伸ばさず（ベースの flex: 0 1 auto）、
// 入力欄のマージンも使わへん。入力欄は max-width 140px の
// まま伸ばさへん。スマホ幅（760px 以下）と PC 幅（961px
// 以上）はこの media query の対象外で従来どおり。置換は
// threadcards.go 内に限る話で、admin.go の max-width: 760px
// （管理画面テーブル用）は別部品として残すこと。実ブラウザ
// での全幅・全フォント実測は
// ~/workspace/ns-fix/verify-cardrow/tabletband/cluster-final/
// にある。
func cardRowTabletMediaBlock(t *testing.T) string {
	t.Helper()
	start := strings.Index(threadCardsCSS, "@media (min-width: 761px) and (max-width: 960px)")
	if start < 0 {
		t.Fatalf("threadCardsCSS should contain the tablet media query for the tablet right-align fix")
	}
	end := strings.Index(threadCardsCSS[start:], "@media (min-width: 961px)")
	if end < 0 {
		t.Fatalf("tablet media block should be followed by the desktop media query")
	}
	return threadCardsCSS[start : start+end]
}

func TestCardRowTabletRightAlign(t *testing.T) {
	block := cardRowTabletMediaBlock(t)
	// 操作行ごと右詰めにするのがクラスタ化の本体。編集モード
	// も対象に含む（「保存するで」も塊の右端に来るため、
	// デスクトップ側のような body:not(.edit-mode) の限定は
	// 付けへん）。
	if !strings.Contains(block, ".meta-controls {\n        justify-content: flex-end;") {
		t.Errorf("tablet .meta-controls should pack the controls row to the right (tablet cluster fix)")
	}
	if strings.Contains(block, "edit-mode") {
		t.Errorf("tablet cluster should also apply in edit mode (save button joins the cluster)")
	}
	// .meta-folder は伸ばさへん（ベースの flex: 0 1 auto に
	// 戻す）。伸ばす方式は select を左に孤立させた前方式や。
	if !strings.Contains(block, ".meta-folder {\n        flex: 0 1 auto;") {
		t.Errorf("tablet .meta-folder should stay at the base flex (tablet cluster fix)")
	}
	if strings.Contains(block, "flex: 1 1 auto;") {
		t.Errorf("tablet block should not grow any item (tablet cluster fix)")
	}
	// 入力欄の左マージン auto も使わへん（右寄せは
	// .meta-controls の justify-content が担う）。
	if !strings.Contains(block, ".folder-form input[type=\"text\"] {\n        margin-left: 0;") {
		t.Errorf("tablet folder input should not carry an auto margin (tablet cluster fix)")
	}
	if strings.Contains(block, "margin-left: auto;") {
		t.Errorf("tablet block should not use margin-left: auto (tablet cluster fix)")
	}
	// 入力欄の上限は従来どおり 140px（伸ばして埋める案は
	// 採用されなかった）。ベースの max-width を確認する。
	if !strings.Contains(threadCardsCSS, ".folder-form select, .folder-form input[type=\"text\"] {") ||
		!strings.Contains(threadCardsCSS, "max-width: 140px;") {
		t.Errorf("folder select/input should keep max-width: 140px (tablet cluster fix)")
	}
	// スマホ幅は対象外：狭幅ブロック（max-width: 960px）の
	// 中にクラスタの規則が紛れ込んでいないこと（紛れると
	// 760px 以下まで効いてしまう）。
	phone := cardRowPhoneMediaBlock(t)
	phoneOnly := phone[:strings.Index(phone, "@media (min-width: 761px)")]
	if strings.Contains(phoneOnly, "margin-left: auto;") ||
		strings.Contains(phoneOnly, ".meta-controls {\n        justify-content: flex-end;") {
		t.Errorf("phone block should not carry the tablet cluster rules (tablet cluster fix)")
	}
}

func TestCardRowFolderFormAbsorbsShrink(t *testing.T) {
	// フォルダ移動フォームだけが縮む：コンテナは伸びず、
	// フォームは折り返さない。
	if !strings.Contains(threadCardsCSS, ".meta-folder {\n      flex: 0 1 auto;\n      min-width: 0;") {
		t.Errorf(".meta-folder should be the shrinkable item with min-width 0 (card row fix)")
	}
	if !strings.Contains(threadCardsCSS, ".folder-form {\n      display: flex;\n      flex-wrap: nowrap;") {
		t.Errorf(".folder-form should not wrap internally (card row fix)")
	}
	// 入力欄が一番縮み、select はフォルダ名が読める下限を持つ。
	// min-width は潰しすぎ防止や。
	if !strings.Contains(threadCardsCSS, ".folder-form input[type=\"text\"] {\n      flex: 1 1 auto;\n      min-width: 48px;") {
		t.Errorf("folder name input should shrink first with min-width 48px (card row fix)")
	}
	if !strings.Contains(threadCardsCSS, ".folder-form select {\n      flex: 0 1 auto;\n      min-width: 64px;") {
		t.Errorf("folder select should shrink with min-width 64px (card row fix)")
	}
	if !strings.Contains(threadCardsCSS, ".meta-actions {\n      flex: 0 0 auto;") {
		t.Errorf(".meta-actions should never shrink (card row fix)")
	}
}
