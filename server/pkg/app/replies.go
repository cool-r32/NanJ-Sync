package app

import (
	"context"
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sort"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

type replyListRow struct {
	URL             string
	Title           string
	Board           *boardLinkInfo
	Dir             string
	Read            int64
	Count           int64
	Unread          int64
	IsDead          bool
	UnreadReplies   int
	TotalReplies    int
	UnreadReplyNums []int
	ReadReplyNums   []int
}

type repliesPageData struct {
	ShowAll    bool
	Rows       []replyListRow
	TabBar     template.HTML
	AppHeader  template.HTML
	FontStyle  template.HTML
	ForkCredit template.HTML
	Theme      string
}

//go:embed templates/replies.html
var rawRepliesPageTmpl string

var repliesPageTmpl = template.Must(template.New("replies-page").Funcs(template.FuncMap{
	"urlquery": url.QueryEscape,
}).Parse(buildRepliesPageTemplate()))

func buildRepliesPageTemplate() string {
	tmpl := normalizeLF(rawRepliesPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	return replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
}

// replyNGSnapshot は新着チェックやスレ表示で返信から NG 対象レスを除外するためのスナップショット。
type replyNGSnapshot struct {
	rules       []store.NGRule
	chain       bool
	idThreshold int
}

func (s *Server) loadReplyNGSnapshot(ctx context.Context, username string) replyNGSnapshot {
	rules, rerr := s.store.ListNGRules(ctx, username)
	if rerr != nil {
		log.Printf("返信検出: NGルール取れんかったわ: %v", rerr)
	}
	idThreshold, terr := s.store.NGIDCountThreshold(ctx, username)
	if terr != nil {
		log.Printf("返信検出: ID回数あぼーん閾値取れんかったわ: %v", terr)
		idThreshold = 0
	}
	chain := false
	if len(rules) > 0 || idThreshold >= ngIDCountMinActiveThreshold {
		var cerr error
		chain, cerr = s.store.NGChainAboon(ctx, username)
		if cerr != nil {
			log.Printf("返信検出: 連鎖あぼーん設定取れんかったわ: %v", cerr)
		}
	}
	return replyNGSnapshot{rules: rules, chain: chain, idThreshold: idThreshold}
}

func (ng replyNGSnapshot) hiddenPosts(posts []dat.Post) map[int]bool {
	if len(ng.rules) == 0 && ng.idThreshold < ngIDCountMinActiveThreshold {
		return nil
	}
	idCounts := computeThreadIDCounts(posts)
	return computeAboonSetWithIDThreshold(posts, ng.rules, ng.chain, idCounts, ng.idThreshold)
}

// computeThreadReplies はスレ内レスから自分の確定済みレス番号集合 ownSet と、
// それにアンカーしている他者レス（NG 除外済み）の集合 replySet・昇順スライス replyNums を返す。
func computeThreadReplies(threadURL string, posts []dat.Post, ownNumbers []int, hidden map[int]bool) (ownSet map[int]bool, replySet map[int]bool, replyNums []int) {
	if len(ownNumbers) == 0 {
		return nil, nil, nil
	}
	ownSet = make(map[int]bool, len(ownNumbers))
	for _, n := range ownNumbers {
		if n >= 1 {
			ownSet[n] = true
		}
	}
	if len(ownSet) == 0 || len(posts) == 0 {
		return ownSet, nil, nil
	}

	seen := make(map[int]bool, len(posts))
	for _, p := range posts {
		if seen[p.Number] {
			continue
		}
		seen[p.Number] = true
		// 自分のレスからの自己アンカーおよび NG 対象レスは返信から除外する。
		if ownSet[p.Number] || hidden[p.Number] {
			continue
		}
		targets := dat.ReplyTargetsBefore(p.Body, p.Number, threadURL)
		for _, t := range targets {
			if ownSet[t] {
				if replySet == nil {
					replySet = make(map[int]bool)
				}
				replySet[p.Number] = true
				replyNums = append(replyNums, p.Number)
				break
			}
		}
	}
	if len(replyNums) > 1 {
		sort.Ints(replyNums)
	}
	return ownSet, replySet, replyNums
}

func (s *Server) updateThreadRepliesFromDAT(ctx context.Context, username, threadURL string, posts []dat.Post, ownNumbers []int, ng replyNGSnapshot) {
	if s.store == nil || username == "" || threadURL == "" {
		return
	}
	var replyNums []int
	if len(ownNumbers) > 0 {
		hidden := ng.hiddenPosts(posts)
		_, _, replyNums = computeThreadReplies(threadURL, posts, ownNumbers, hidden)
	}
	if err := s.store.SetThreadReplies(ctx, username, threadURL, replyNums); err != nil {
		log.Printf("返信検出: 保存できんかったわ %s: %v", threadURL, err)
	}
}

func countUnreadReplyThreads(threads []store.ThreadRecord) int {
	n := 0
	for _, t := range threads {
		if t.UnreadReplies() > 0 {
			n++
		}
	}
	return n
}

// handleRepliesPage は自分のレスに返信が付いたお気に入りスレの一覧を描く (GET /replies)。
// 既定は未読の返信があるスレのみとし、?all=1（非永続クエリ切替）で既読の返信スレも出す。
func (s *Server) handleRepliesPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	threads, err := s.store.ListThreads(r.Context(), username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("返信スレ一覧取れんかったわ: %v", err)
		return
	}

	showAll := r.URL.Query().Get("all") == "1"
	filtered := make([]store.ThreadRecord, 0)
	for _, t := range threads {
		if showAll {
			if t.HasAnyReplies() {
				filtered = append(filtered, t)
			}
		} else if t.UnreadReplies() > 0 {
			filtered = append(filtered, t)
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		ui := filtered[i].UnreadReplies() > 0
		uj := filtered[j].UnreadReplies() > 0
		if ui != uj {
			return ui
		}
		return compareThreadsForDisplay(filtered[i], filtered[j]) < 0
	})

	rows := make([]replyListRow, 0, len(filtered))
	for _, t := range filtered {
		rows = append(rows, replyListRow{
			URL:             t.URL,
			Title:           t.Title,
			Board:           boardLink(t.URL),
			Dir:             t.Dir,
			Read:            t.Read,
			Count:           t.Count,
			Unread:          t.Unread(),
			IsDead:          t.IsDead(),
			UnreadReplies:   t.UnreadReplies(),
			TotalReplies:    len(t.ReplyNumbers),
			UnreadReplyNums: t.UnreadReplyNumbers(),
			ReadReplyNums:   t.ReadReplyNumbers(),
		})
	}

	ctx := r.Context()
	renderHTML(w, http.StatusOK, true, repliesPageTmpl, repliesPageData{
		ShowAll:    showAll,
		Rows:       rows,
		TabBar:     tabBarHTML("", totalUnread(threads)),
		AppHeader:  s.appHeader(r),
		FontStyle:  s.fontStyle(ctx),
		ForkCredit: s.forkCredit(),
		Theme:      s.themeName(ctx),
	}, "返信スレ一覧画面描けんかったわ")
}
