package app

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

type starChoice struct {
	Rank  int
	Label string
}

var starChoices = []starChoice{
	{Rank: 0, Label: "☆"},
	{Rank: 1, Label: "★"},
	{Rank: 2, Label: "★★"},
	{Rank: 3, Label: "★★★"},
	{Rank: 4, Label: "★★★★"},
	{Rank: 5, Label: "★★★★★"},
}

func threadStarRank(dir string) (int, bool) {
	for _, c := range starChoices {
		if dir == c.Label {
			return c.Rank, true
		}
	}
	return -1, false
}

func parseStarRankParam(raw string) (int, bool) {
	switch raw {
	case "0":
		return 0, true
	case "1":
		return 1, true
	case "2":
		return 2, true
	case "3":
		return 3, true
	case "4":
		return 4, true
	case "5":
		return 5, true
	default:
		return 0, false
	}
}

// handleStarChange はスレ1件の星ランク (Dir) 変更や (POST /threads/star)。
// rank が空文字の場合はカスタム Dir の保持選択肢が送られた扱いとして、
// DB を変更せずに return_to へ戻るで。
func (s *Server) handleStarChange(w http.ResponseWriter, r *http.Request) {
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

	rawRank := strings.TrimSpace(r.FormValue("rank"))
	if rawRank == "" {
		http.Redirect(w, r, redirectTarget(r, ""), http.StatusSeeOther)
		return
	}
	rank, ok := parseStarRankParam(rawRank)
	if !ok {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	dir, err := store.StarRankToDir(rank)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	updated, err := s.store.SetThreadStar(r.Context(), username, threadURL, rank)
	if err != nil {
		if errors.Is(err, store.ErrInvalidStarRank) {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("星変更できんかったわ: %v", err)
		return
	}
	if !updated {
		http.Redirect(w, r, redirectTarget(r, "そのスレあらへんわ"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, redirectTarget(r, fmt.Sprintf("星を「%s」にしたで", dir)), http.StatusSeeOther)
}
