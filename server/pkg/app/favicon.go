package app

import (
	_ "embed"
	"net/http"
	"strconv"
)

//go:embed assets/favicon.ico
var faviconICO []byte

//go:embed assets/favicon-512.png
var faviconPNG []byte

// handleFaviconICO はブラウザタブ用の /favicon.ico を返す。
// ログイン画面やブラウザの自動取得でも 401 にしないため認証は要求しない。
func (s *Server) handleFaviconICO(w http.ResponseWriter, r *http.Request) {
	serveEmbeddedAsset(w, r, "image/x-icon", faviconICO)
}

// handleFaviconPNG は高解像度アイコン用の /favicon-512.png を返す。
// ログイン画面やブラウザの自動取得でも 401 にしないため認証は要求しない。
func (s *Server) handleFaviconPNG(w http.ResponseWriter, r *http.Request) {
	serveEmbeddedAsset(w, r, "image/png", faviconPNG)
}

func serveEmbeddedAsset(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}
