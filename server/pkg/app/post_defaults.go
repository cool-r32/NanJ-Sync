package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

const (
	postDefaultActionKeep        = "keep"
	postDefaultActionSaveThread  = "save_thread"
	postDefaultActionSaveBoard   = "save_board"
	postDefaultActionClearThread = "clear_thread"
	postDefaultActionClearBoard  = "clear_board"
)

type postDefaultView struct {
	Scope string // "board" または "thread"
	Key   string
	Label string
	Name  string
	Mail  string
}

func normalizePostDefaultAction(raw string) string {
	switch strings.TrimSpace(raw) {
	case postDefaultActionSaveThread:
		return postDefaultActionSaveThread
	case postDefaultActionSaveBoard:
		return postDefaultActionSaveBoard
	case postDefaultActionClearThread:
		return postDefaultActionClearThread
	case postDefaultActionClearBoard:
		return postDefaultActionClearBoard
	default:
		return postDefaultActionKeep
	}
}

func validatePostDefaultSubmission(action, name, mail string) string {
	if action != postDefaultActionSaveThread && action != postDefaultActionSaveBoard {
		return ""
	}
	if _, _, err := store.ValidatePostDefaultFields(name, mail); err != nil {
		if errors.Is(err, store.ErrPostDefaultTooLong) {
			return "名前・メールが長すぎるで（128 文字までにしてや）"
		}
		return "名前・メールの既定値を検証できへんかったわ"
	}
	return ""
}

// applyPostDefaultOutcome は投稿成功（KindSuccess）確定後にのみ
// 名前・メール既定値の保存・削除を反映する。
// UPLIFT・どんぐりの認証情報はいかなる場合も引数・保存先に含めない。
func (s *Server) applyPostDefaultOutcome(ctx context.Context, username, action, threadURL, boardURL, threadTitle, name, mail string) {
	if s.store == nil || username == "" {
		return
	}
	switch normalizePostDefaultAction(action) {
	case postDefaultActionSaveThread:
		if strings.TrimSpace(threadURL) == "" {
			return
		}
		if err := s.store.SetThreadPostDefault(ctx, username, threadURL, name, mail, threadTitle); err != nil {
			log.Printf("名前・メール既定値（スレ）保存できんかったわ %s: %v", threadURL, err)
		}
	case postDefaultActionSaveBoard:
		target := strings.TrimSpace(boardURL)
		if target == "" {
			target = strings.TrimSpace(threadURL)
		}
		if target == "" {
			return
		}
		if err := s.store.SetBoardPostDefault(ctx, username, target, name, mail, ""); err != nil {
			log.Printf("名前・メール既定値（板）保存できんかったわ %s: %v", target, err)
		}
	case postDefaultActionClearThread:
		if strings.TrimSpace(threadURL) == "" {
			return
		}
		if _, err := s.store.DeleteThreadPostDefault(ctx, username, threadURL); err != nil {
			log.Printf("名前・メール既定値（スレ）消せんかったわ %s: %v", threadURL, err)
		}
	case postDefaultActionClearBoard:
		target := strings.TrimSpace(boardURL)
		if target == "" {
			target = strings.TrimSpace(threadURL)
		}
		if target == "" {
			return
		}
		if _, err := s.store.DeleteBoardPostDefault(ctx, username, target); err != nil {
			log.Printf("名前・メール既定値（板）消せんかったわ %s: %v", target, err)
		}
	}
}

func (s *Server) loadPostDefaultViews(ctx context.Context, username string) []postDefaultView {
	boards, threads, err := s.store.ListPostDefaults(ctx, username)
	if err != nil {
		log.Printf("名前・メール既定値一覧取れんかったわ: %v", err)
		return nil
	}
	views := make([]postDefaultView, 0, len(boards)+len(threads))
	for _, b := range boards {
		views = append(views, postDefaultView{
			Scope: string(store.PostDefaultScopeBoard),
			Key:   b.Key,
			Label: b.Label,
			Name:  b.Name,
			Mail:  b.Mail,
		})
	}
	for _, t := range threads {
		views = append(views, postDefaultView{
			Scope: string(store.PostDefaultScopeThread),
			Key:   t.Key,
			Label: t.Label,
			Name:  t.Name,
			Mail:  t.Mail,
		})
	}
	return views
}

// handlePostDefaultSave は設定画面から板別の名前・メール既定値を事前登録・更新する。
func (s *Server) handlePostDefaultSave(w http.ResponseWriter, r *http.Request) {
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
	rawURL := strings.TrimSpace(r.FormValue("url"))
	name := r.FormValue("name")
	mail := r.FormValue("mail")
	err := s.store.SetBoardPostDefault(r.Context(), username, rawURL, name, mail, "")
	if err != nil {
		msg := "名前・メールの既定値を保存できへんかったわ"
		switch {
		case errors.Is(err, store.ErrInvalidPostDefaultTarget):
			msg = "板またはスレの URL がおかしいで"
		case errors.Is(err, store.ErrPostDefaultTooLong):
			msg = "名前・メールが長すぎるで（128 文字までにしてや）"
		default:
			log.Printf("設定画面: 名前・メール既定値保存失敗: %v", err)
		}
		redirectWithFlash(w, r, "/settings", "message", msg)
		return
	}
	redirectWithFlash(w, r, "/settings", "message", "名前・メールの既定値を保存したで")
}

// handlePostDefaultDelete は設定画面から板別またはスレ別の名前・メール既定値を削除する。
func (s *Server) handlePostDefaultDelete(w http.ResponseWriter, r *http.Request) {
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
	scope := strings.TrimSpace(r.FormValue("scope"))
	key := strings.TrimSpace(r.FormValue("key"))
	if key == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	var err error
	switch scope {
	case string(store.PostDefaultScopeBoard):
		_, err = s.store.DeleteBoardPostDefault(r.Context(), username, key)
	case string(store.PostDefaultScopeThread):
		_, err = s.store.DeleteThreadPostDefault(r.Context(), username, key)
	default:
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if err != nil {
		log.Printf("設定画面: 名前・メール既定値削除失敗 (%s %q): %v", scope, key, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	redirectWithFlash(w, r, "/settings", "message", "名前・メールの既定値を消したで")
}
