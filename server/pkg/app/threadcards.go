package app

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/url"
	"strconv"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

// normalizeLF は //go:embed で取り込んだテキストの CRLF を LF に揃える。
// Go の生文字列リテラルはコンパイル時に \r を捨てるため、切り出し前後で
// バイト列を完全一致させるには package var 初期化時点で LF 正規化が要る。
func normalizeLF(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// スレカード1枚：スレ一覧と未読一覧で同じものを出すための
// 共通部品。表ではなくカード (div) にしたのは、9列の表だと
// スマホでタイトル列が非常に狭くなるため — カードなら
// タイトルが幅いっぱいに広がり、メタ行は折り返す。
// 行でできること (ソート・編集・フォルダ移動・削除・DAT落ち
// バッジ・更新表示) は両ページで同じ。ページ単位の機能
// (DAT落ちチェックボックス・新着チェックボタン) は一覧だけ。
type threadCardData struct {
	Thread      store.ThreadRecord
	CSRFToken   string
	Folders     []string
	UnreadOnly  bool
	StarChoices []starChoice
	StarRank    int
	HasStarRank bool
}

//go:embed templates/threadcard.html
var rawThreadCardTmpl string

func joinIntsCSV(nums []int) string {
	if len(nums) == 0 {
		return ""
	}
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

var threadCardTmpl = template.Must(template.New("thread-card").Funcs(template.FuncMap{
	"urlquery":  url.QueryEscape,
	"boardlink": boardLink,
	"joinints":  joinIntsCSV,
}).Parse(normalizeLF(rawThreadCardTmpl)))

// renderThreadCard はスレ1件をカード HTML にする。ページの
// テンプレートから {{threadCard . $.CSRFToken $.Folders $.UnreadOnly}} で
// 呼ぶ。スレ一覧と未読一覧で同じ関数を通すため、見た目も
// 機能もズレない。
func renderThreadCard(thread store.ThreadRecord, csrfToken string, folders []string, unreadOnly bool) (template.HTML, error) {
	rank, hasStarRank := threadStarRank(thread.Dir)
	var buf bytes.Buffer
	if err := threadCardTmpl.Execute(&buf, threadCardData{
		Thread:      thread,
		CSRFToken:   csrfToken,
		Folders:     folders,
		UnreadOnly:  unreadOnly,
		StarChoices: starChoices,
		StarRank:    rank,
		HasStarRank: hasStarRank,
	}); err != nil {
		return "", err
	}
	return template.HTML(buf.String()), nil
}

// threadCardsCSS はスレカードとソートバーの見た目。スレ一覧と
// 未読一覧の両ページの <style> に入れる。表のときの
// .table-wrap / table / th / td の流儀は捨てた — カードは
// div のため横スクロールも最小幅も不要。ダークの
// .save-button の塗り (theme.go) はここには置かない：
// そちらの断片が決めているため。
//
//go:embed assets/threadcards.css
var rawThreadCardsCSS string

var threadCardsCSS = normalizeLF(rawThreadCardsCSS)

// threadCardsScript はスレカードの操作すべて：ソートバーでの
// 並べ替え、ページ内編集と保存、削除、フォルダ見出しの作り直し、
// タブバーの未読合計の歩調合わせ。スレ一覧と未読一覧の両ページ
// に同じものを入れる — 片方だけ直してズレるのを防ぐため。
// カードは article.thread-card 1枚がスレ1件で、ソートに要る値は
// すべて data-* に載せている (タイトル・★・既読・現在位置・レス数・
// 未読・更新・URL・フォルダ)。表のときは td から読んでいたが、
// カードには列がないため。
//
//go:embed assets/threadcards.js
var rawThreadCardsScript string

var threadCardsScript = normalizeLF(rawThreadCardsScript)
