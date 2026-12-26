package app

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/url"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

// normalizeLF は //go:embed で取り込んだテキストの CRLF を LF に揃えるで。
// Go の生文字列リテラルはコンパイル時に \r を捨てるため、切り出し前後で
// バイト列を完全一致させるには package var 初期化時点で LF 正規化が要るんや。
func normalizeLF(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// スレカード1枚や：スレ一覧と未読一覧で同じもんを出すための
// 共通部品や。表やのうてカード (div) にしたのは、9列の表やと
// スマホでタイトル列が糞詰まりになるからや — カードなら
// タイトルが幅いっぱいに広がって、メタ行は折り返すで。
// 行でできること (ソート・編集・フォルダ移動・削除・DAT落ち
// バッジ・更新表示) は両ページで同じや。ページ単位の機能
// (DAT落ちチェックボックス・新着チェックボタン) は一覧だけや。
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

var threadCardTmpl = template.Must(template.New("thread-card").Funcs(template.FuncMap{
	"urlquery":  url.QueryEscape,
	"boardlink": boardLink,
}).Parse(normalizeLF(rawThreadCardTmpl)))

// renderThreadCard はスレ1件をカード HTML にするやつや。ページの
// テンプレートから {{threadCard . $.CSRFToken $.Folders $.UnreadOnly}} で
// 呼ぶで。スレ一覧と未読一覧で同じ関数を通すから、見た目も
// 機能もズレへん。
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

// threadCardsCSS はスレカードとソートバーの見た目や。スレ一覧と
// 未読一覧の両ページの <style> に入れるで。表のときの
// .table-wrap / table / th / td の流儀は捨てた — カードは
// div やから横スクロールも最小幅も要らへん。ダークの
// .save-button の塗り (theme.go) はここには置かへん：
// あっちの断片が決めとるからな。
//
//go:embed assets/threadcards.css
var rawThreadCardsCSS string

var threadCardsCSS = normalizeLF(rawThreadCardsCSS)

// threadCardsScript はスレカードの操作ぜんぶや：ソートバーでの
// 並べ替え、ページ内編集と保存、削除、フォルダ見出しの作り直し、
// タブバーの未読合計の歩調合わせや。スレ一覧と未読一覧の両ページ
// に同じもんを入れるで — 片方だけ直してズレるのを防ぐためや。
// カードは article.thread-card 1枚がスレ1件で、ソートに要る値は
// 全部 data-* に載せとる (タイトル・★・既読・現在位置・レス数・
// 未読・更新・URL・フォルダ)。表のときは td から読んどったけど、
// カードには列があらへんからな。
//
//go:embed assets/threadcards.js
var rawThreadCardsScript string

var threadCardsScript = normalizeLF(rawThreadCardsScript)
