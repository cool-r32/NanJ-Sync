package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/thumb"
)

// thumbService はサムネイル中継の裏側 (WishList 13)。
// テストがスタブに差し替えられるようインターフェースに
// している。nil ならサムネイル全体が無効 (viewer は
// サムネイル要素を出さず、/thumb は 503)。
type thumbService interface {
	Fetch(ctx context.Context, username, rawURL string) (thumb.Image, error)
	DeleteUserThumbs(ctx context.Context, username string) error
	ReviveUserThumbs(username string)
}

// SetThumbService はサムネイル中継を有効化する。
// コンストラクタと別になっているのは中継が独立モジュールの
// ため: main は配線して、無い場合はサムネイルだけが
// 無効になる (poster factory と同じ形)。
func (s *Server) SetThumbService(service *thumb.Service) {
	if service == nil {
		s.thumbs = nil
		return
	}
	s.thumbs = service
}

// handleThumb は画像サムネイルの中継 (GET /thumb?url=...)。
// 認証必須 — 無認証プロキシにしてはならない。同一オリジンの
// <img> 読み込みではブラウザが Basic 認証情報を送るため、
// 通常の閲覧フローでは追加のログイン操作は発生しない。
// 入口でも画像拡張子で絞る (本文レンダリングが出す URL と
// 同じ判定) し、取得側の SSRF 防御は thumb.Service が
// すべて行う。
//
// 取得は外部接続＋キャッシュ書き込みの副作用がある GET のため、
// viewer の既読進行と同じく sameOriginRequest で塞ぐ
// (決定事項15)。他サイトの <img> に被害者の資格のまま任意の
// 公開画像を取得させて、キャッシュ枠を埋められてはならないため。
// 同一オリジンの <img> は same-origin、アドレス直接入力は none
// で通る。
func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if !sameOriginRequest(r) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	if s.thumbs == nil {
		http.Error(w, "サムネイルはこのサーバーでは使えんのや", http.StatusServiceUnavailable)
		return
	}
	rawURL := r.URL.Query().Get("url")
	if rawURL == "" || !dat.IsImageURL(rawURL) {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	img, err := s.thumbs.Fetch(r.Context(), username, rawURL)
	if err != nil && len(img.Body) == 0 {
		// 取得失敗の詳細 (宛先や上流の応答) は画面に出さない:
		// プロキシの探りを手伝うことになるため。ログには残す。
		log.Printf("thumb: %q の取得あかんかったわ: %v", rawURL, err)
		status := http.StatusBadGateway
		if errors.Is(err, thumb.ErrBlocked) || errors.Is(err, thumb.ErrNotImage) {
			status = http.StatusBadRequest
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	if err != nil {
		// 画像は取れたがキャッシュ保存だけ失敗したケース。
		// 画像はそのまま返して、失敗はログにだけ残す。
		log.Printf("thumb: %q のキャッシュ保存あかんかったわ: %v", rawURL, err)
	}
	w.Header().Set("Content-Type", img.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(img.Body)))
	// 中継した画像がブラウザに別形式として解釈されないように
	// する: nosniff で Content-Type を固定して、sandbox で
	// 万一のスクリプト実行も封じる (SVG は入口で除外済み)。
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	// ブラウザキャッシュは private で1日。サーバー側キャッシュ
	// があるため再取得は安いが、スレ再表示のたびに往復する
	// のは無駄なため。
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(img.Body)
}
