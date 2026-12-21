package app

import (
	"context"
	"fmt"
	"html/template"
	"log"

	"github.com/romtenma/monasync/pkg/store"
)

// WishList 02: WebUI のフォントサイズ設定や。ページはほぼ
// 全部 rem でサイズ決めしとるから、ルート要素への
// html { font-size: N% } の1ルールで全画面が一気に拡縮する。
// それがまさにこの設定の範囲や: 値はユーザーごとに1つだけ
// (store の font_size_percent、WishList 06) で、そのユーザーへ
// 描く全ページに効いて、ページごとの別値はあらへん。
//
// 断片は各ページの <head> に template.HTML フィールド
// (FontStyle) として差し込む。タブバーと同じパターンや。
// store のエラー時は 100%（設計上のサイズ）に落として、
// ログも出す: この設定のせいでページが落ちるようなことは
// 絶対あかんで

// fontScaleStyle はルートのフォントサイズをブラウザ既定の
// percent に拡縮する <style> 断片を作るやつや。値は対応
// 範囲にクランプされるから、保存されたどんな数字から
// 作っても安全やで。id を付けとるのは、スレ画面が bfcache
// 復元時に中身を書き換えるためや (M1 案 B-1)。
func fontScaleStyle(percent int) template.HTML {
	return template.HTML(fmt.Sprintf(
		"<style id=\"font-scale-style\">html { font-size: %d%%; }</style>",
		store.ClampFontSizePercent(percent)))
}

// fontStyle は認証済みユーザー (コンテキストに載っとるやつや)
// の保存済み設定に対するフォント拡縮断片を返すやつや。
// ハンドラがこれから描くページ用やで。認証前やったら
// ユーザー名は空で、デフォルト (100%) が返るんや。
func (s *Server) fontStyle(ctx context.Context) template.HTML {
	percent, err := s.store.FontSizePercent(ctx, usernameFromContext(ctx))
	if err != nil {
		log.Printf("フォントサイズ設定取れんかったわ: %v", err)
		percent = store.FontSizeDefaultPercent
	}
	return fontScaleStyle(percent)
}
