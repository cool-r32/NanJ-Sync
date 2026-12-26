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

// thumbService はサムネイル中継の裏側や (WishList 13)。
// テストがスタブに差し替えられるようインターフェースに
// しとる。nil やったらサムネイル全体が無効や (viewer は
// サムネイル要素を出さへんし、/thumb は 503 やで)。
type thumbService interface {
	Fetch(ctx context.Context, username, rawURL string) (thumb.Image, error)
	DeleteUserThumbs(ctx context.Context, username string) error
	ReviveUserThumbs(username string)
}

// SetThumbService はサムネイル中継を有効化するやつや。
// コンストラクタと別になっとるのは中継が独立モジュールや
// からや: main は配線して、無い場合はサムネイルだけが
// 無効になるで (poster factory と同じ形や)。
func (s *Server) SetThumbService(service *thumb.Service) {
	if service == nil {
		s.thumbs = nil
		return
	}
	s.thumbs = service
}

// handleThumb は画像サムネイルの中継や (GET /thumb?url=...)。
// 認証必須や — 無認証プロキシにしたらあかんで。同一オリジンの
// <img> 読み込みではブラウザが Basic 認証情報を送るから、
// 通常の閲覧フローでは追加のログイン操作は発生せえへんのや。
// 入口でも画像拡張子で絞る (本文レンダリングが出す URL と
// 同じ判定や) し、取得側の SSRF 防御は thumb.Service が
// 全部やるで。
//
// 取得は外部接続＋キャッシュ書き込みの副作用がある GET やから、
// viewer の既読進行と同じく sameOriginRequest で塞ぐんや
// (決定事項15)。他サイトの <img> に被害者の資格のまま任意の
// 公開画像を取得させて、キャッシュ枠を埋められたらあかんからな。
// 同一オリジンの <img> は same-origin、アドレス直接入力は none
// で通るで。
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
		// 取得失敗の詳細 (宛先や上流の応答) は画面に出さへんのや:
		// プロキシの探りを手伝うことになるからな。ログには残すで。
		log.Printf("thumb: %q の取得あかんかったわ: %v", rawURL, err)
		status := http.StatusBadGateway
		if errors.Is(err, thumb.ErrBlocked) || errors.Is(err, thumb.ErrNotImage) {
			status = http.StatusBadRequest
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	if err != nil {
		// 画像は取れたけどキャッシュ保存だけ失敗した形や。
		// 画像はそのまま返して、失敗はログにだけ残すで。
		log.Printf("thumb: %q のキャッシュ保存あかんかったわ: %v", rawURL, err)
	}
	w.Header().Set("Content-Type", img.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(img.Body)))
	// 中継した画像がブラウザに別形式として解釈されへんように
	// するんや: nosniff で Content-Type を固定して、sandbox で
	// 万一のスクリプト実行も封じるで (SVG は入口で除外済みや)。
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	// ブラウザキャッシュは private で1日や。サーバー側キャッシュ
	// があるから再取得は安いけど、スレ再表示のたびに往復する
	// のは無駄やからな。
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(img.Body)
}
