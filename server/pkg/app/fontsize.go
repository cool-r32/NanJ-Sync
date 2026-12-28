package app

import (
	"context"
	"fmt"
	"html/template"
	"log"

	"github.com/romtenma/monasync/pkg/store"
)

// WishList 02: WebUI のフォントサイズ設定。ページはほぼ
// すべて rem でサイズ指定しているため、ルート要素への
// html { font-size: N% } の1ルールで全画面が一括で拡縮する。
// それがこの設定の範囲である: 値はユーザーごとに1つだけ
// (store の font_size_percent、WishList 06) で、そのユーザー向けに
// 描く全ページに効き、ページごとの個別値は持たない。
//
// 断片は各ページの <head> に template.HTML フィールド
// (FontStyle) として差し込む。タブバーと同じパターン。
// store のエラー時は 100%（設計上のサイズ）に落とし、
// ログも出す: この設定のせいでページが落ちることは
// あってはならない。

// fontScaleStyle はルートのフォントサイズをブラウザ既定の
// percent に拡縮する <style> 断片を作る。値は対応
// 範囲にクランプされるため、保存されたどの数値から
// 作っても安全。id を付けているのは、スレ画面が bfcache
// 復元時に中身を書き換えるため (M1 案 B-1)。
func fontScaleStyle(percent int) template.HTML {
	return template.HTML(fmt.Sprintf(
		"<style id=\"font-scale-style\">html { font-size: %d%%; }</style>",
		store.ClampFontSizePercent(percent)))
}

// fontStyle は認証済みユーザー (コンテキストに格納された情報)
// の保存済み設定に対するフォント拡縮断片を返す。
// ハンドラがこれから描くページ用。認証前の場合は
// ユーザー名は空で、デフォルト (100%) が返る。
func (s *Server) fontStyle(ctx context.Context) template.HTML {
	percent, err := s.store.FontSizePercent(ctx, usernameFromContext(ctx))
	if err != nil {
		log.Printf("フォントサイズ設定取れんかったわ: %v", err)
		percent = store.FontSizeDefaultPercent
	}
	return fontScaleStyle(percent)
}
