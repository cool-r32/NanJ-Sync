package app

import (
	"fmt"
	"log"
	"net/http"
	"strings"
)

// handleFolderMove はスレ1件のフォルダ移動を行う
// (POST /threads/folder/move、WishList 24)。フォームは select
// の folder と text の new_folder の両方を送る: new_folder が
// 空でなければそちらを優先する (新規フォルダ作成)。空文字は
// 未分類に戻す。移動後は一覧へ戻って通知する。
func (s *Server) handleFolderMove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	threadURL := strings.TrimSpace(r.FormValue("url"))
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	folder := strings.TrimSpace(r.FormValue("new_folder"))
	if folder == "" {
		folder = strings.TrimSpace(r.FormValue("folder"))
	}
	// 「未分類」は未分類グループの表示名と重複するため、フォルダ名には
	// 使用不可。許可すると同じ見出しが2つ並んで区別がつかなくなる。
	if folder == "未分類" {
		http.Error(w, "「未分類」はフォルダ名に使えへんわ", http.StatusBadRequest)
		return
	}

	moved, err := s.store.MoveThreadToFolder(r.Context(), username, threadURL, folder)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("フォルダ移動できんかったわ: %v", err)
		return
	}
	if !moved {
		http.Redirect(w, r, redirectTarget(r, "そのスレあらへんわ"), http.StatusSeeOther)
		return
	}
	if folder == "" {
		http.Redirect(w, r, redirectTarget(r, "未分類に戻したで"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, redirectTarget(r, fmt.Sprintf("フォルダ「%s」へ移したで", folder)), http.StatusSeeOther)
}

// handleFolderDelete はフォルダの削除を行う
// (POST /threads/folder/delete、WishList 24)。中のスレは
// 消さず、すべて未分類に戻すだけである。戻した件数を一覧へ
// 戻って通知する。
func (s *Server) handleFolderDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	folder := strings.TrimSpace(r.FormValue("folder"))
	if folder == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	count, err := s.store.DeleteFolder(r.Context(), username, folder)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("フォルダ消せんかったわ: %v", err)
		return
	}
	if count == 0 {
		http.Redirect(w, r, redirectTarget(r, "そのフォルダあらへんわ"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, redirectTarget(r, fmt.Sprintf("フォルダ「%s」を消して、%d件のスレを未分類に戻したで", folder, count)), http.StatusSeeOther)
}
