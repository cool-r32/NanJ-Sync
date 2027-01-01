package app

import (
	"context"
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

const (
	searchMaxConcurrency    = 2
	searchExecTimeout       = 5 * time.Second
	searchScanChunkSize     = 64
	searchMaxMatchedThreads = 200
	searchPageSize          = 20
)

// cachedLogScanner はテスト用スタブ（datFetcher）を壊さずに
// 読み取り専用キャッシュ走査を利用するためのオプショナルインターフェース。
type cachedLogScanner interface {
	ScanCachedRawByURLs(ctx context.Context, urls []string, fn func(dat.Entry) error) error
}

// cachedMenuBoardSetProvider は外部通信を起こさずにメモリ上の BBS メニュー
// キャッシュだけから板キー集合を取得するためのオプショナルインターフェース。
type cachedMenuBoardSetProvider interface {
	CachedMenuBoardSet(configuredRaw string) map[string]bool
}

type searchExcerptView struct {
	Number      int
	ResHref     string
	AuthorHTML  template.HTML
	DateMain    string
	SnippetHTML template.HTML
}

type searchThreadView struct {
	URL           string
	ThreadHref    string
	TitleHTML     template.HTML
	Board         *boardLinkInfo
	Origin        string // "", "trash", "history"
	IsDead        bool
	TitleOnly     bool
	PostHitCount  int
	RemainingHits int
	Excerpts      []searchExcerptView
}

type searchPageData struct {
	Query          string
	HasQuery       bool
	Disabled       bool
	ErrorMessage   string
	ScannedThreads int
	TotalThreads   int
	TotalHits      int
	Truncated      bool
	Rows           []searchThreadView
	Page           int
	TotalPages     int
	HasPrev        bool
	HasNext        bool
	TabBar         template.HTML
	AppHeader      template.HTML
	FontStyle      template.HTML
	ForkCredit     template.HTML
	Theme          string
}

//go:embed templates/search.html
var rawSearchPageTmpl string

var searchPageTmpl = template.Must(template.New("search-page").Funcs(template.FuncMap{
	"urlquery": url.QueryEscape,
	"add":      func(a, b int) int { return a + b },
	"sub":      func(a, b int) int { return a - b },
}).Parse(buildSearchPageTemplate()))

func buildSearchPageTemplate() string {
	tmpl := normalizeLF(rawSearchPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	return replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
}

func (s *Server) searchAvailable() bool {
	if s.dat == nil {
		return false
	}
	_, ok := s.dat.(cachedLogScanner)
	return ok
}

func (s *Server) ensureSearchSem() chan struct{} {
	s.searchSemOnce.Do(func() {
		if s.searchSem == nil {
			s.searchSem = make(chan struct{}, searchMaxConcurrency)
		}
	})
	return s.searchSem
}

type searchCandidate struct {
	item       store.KnownSearchThread
	threadHref string
	originTag  string
}

type searchMatchRecord struct {
	candIndex    int
	cand         searchCandidate
	match        dat.ThreadSearchMatch
	threadHitSum int
}

// handleSearchPage は保存済み DAT キャッシュの横断検索画面を描く (GET /search)。
// 外部 HTTP 通信・DB 書き込み・LRU 時刻更新・既読進行は一切行わない。
func (s *Server) handleSearchPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	ctx := r.Context()
	baseData := func(query string) searchPageData {
		return searchPageData{
			Query:      query,
			HasQuery:   query != "",
			TabBar:     tabBarHTML("", s.unreadTotal(ctx, username)),
			AppHeader:  s.appHeader(r),
			FontStyle:  s.fontStyle(ctx),
			ForkCredit: s.forkCredit(),
			Theme:      s.themeName(ctx),
		}
	}

	scanner, scannerOK := s.dat.(cachedLogScanner)
	if s.dat == nil || !scannerOK {
		data := baseData(strings.TrimSpace(r.URL.Query().Get("q")))
		data.Disabled = true
		data.ErrorMessage = "このサーバーでは DAT キャッシュが無効やから検索できへんで"
		renderHTML(w, http.StatusServiceUnavailable, true, searchPageTmpl, data, "保存ログ検索画面描けんかったわ")
		return
	}

	trimmedQ, terms, qErr := dat.ParseSearchQuery(r.URL.Query().Get("q"))
	if qErr != nil {
		data := baseData(trimmedQ)
		if errors.Is(qErr, dat.ErrSearchQueryTooLong) {
			data.ErrorMessage = "検索語が長すぎるで（200 文字までにしてや）"
		} else {
			data.ErrorMessage = "キーワードが多すぎるで（8 個までにしてや）"
		}
		renderHTML(w, http.StatusBadRequest, true, searchPageTmpl, data, "保存ログ検索画面描けんかったわ")
		return
	}
	if len(terms) == 0 {
		renderHTML(w, http.StatusOK, true, searchPageTmpl, baseData(""), "保存ログ検索画面描けんかったわ")
		return
	}

	searchCtx, cancel := context.WithTimeout(ctx, searchExecTimeout)
	defer cancel()

	sem := s.ensureSearchSem()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-searchCtx.Done():
		data := baseData(trimmedQ)
		data.ErrorMessage = "検索が混み合っとるか時間切れになったわ。少し待ってから言葉を絞って試してや"
		renderHTML(w, http.StatusServiceUnavailable, true, searchPageTmpl, data, "保存ログ検索画面描けんかったわ")
		return
	}

	known, err := s.store.ListKnownSearchThreads(searchCtx, username)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(searchCtx.Err(), context.Canceled) {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(searchCtx.Err(), context.DeadlineExceeded) {
			data := baseData(trimmedQ)
			data.ErrorMessage = "検索が混み合っとるか時間切れになったわ。少し待ってから言葉を絞って試してや"
			renderHTML(w, http.StatusServiceUnavailable, true, searchPageTmpl, data, "保存ログ検索画面描けんかったわ")
			return
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("保存ログ検索: 既知スレ一覧取れんかったわ: %v", err)
		return
	}

	// 非 5ch ホストのお気に入り外スレがあるときだけ、メモリキャッシュ済み BBS MENU を読む（外部通信ゼロ）。
	var allowedBoards map[string]bool
	allowedLoaded := false
	loadCachedBoards := func() map[string]bool {
		if allowedLoaded {
			return allowedBoards
		}
		allowedLoaded = true
		provider, pok := s.menu.(cachedMenuBoardSetProvider)
		if !pok {
			return nil
		}
		bbsMenuRaw, berr := s.store.BBSMenuURLs(searchCtx, username)
		if berr != nil {
			log.Printf("保存ログ検索: bbsmenu 設定取れんかったわ: %v", berr)
		}
		allowedBoards = provider.CachedMenuBoardSet(bbsMenuRaw)
		return allowedBoards
	}

	candidates := make([]searchCandidate, 0, len(known))
	for _, item := range known {
		if item.IsFavorite {
			candidates = append(candidates, searchCandidate{
				item:       item,
				threadHref: "/thread?url=" + url.QueryEscape(item.URL),
			})
			continue
		}
		// viewer.go と同一条件: 未登録したらば・非 read.cgi・未許可板はリンク切れ防止のため除外。
		if dat.IsShitarabaHost(item.URL) {
			continue
		}
		loc, lok := dat.ParseThreadURL(item.URL)
		if !lok {
			continue
		}
		if !dat.Is5chHost(loc.Host) {
			if !loadCachedBoards()[dat.BoardKey(loc.Host, loc.Board)] {
				continue
			}
		}
		sig := s.signThreadLink(username, item.URL)
		if sig == "" {
			continue
		}
		originTag := "history"
		if item.Origin == store.KnownThreadTrash {
			originTag = "trash"
		}
		candidates = append(candidates, searchCandidate{
			item:       item,
			threadHref: "/thread?url=" + url.QueryEscape(item.URL) + "&sig=" + url.QueryEscape(sig),
			originTag:  originTag,
		})
	}

	// NG 設定を 1 回だけ読み込んで各スレでビューアと同一のあぼーん判定を適用する。
	ng := s.loadReplyNGSnapshot(searchCtx, username)

	scannedThreads := 0
	matched := make([]searchMatchRecord, 0)
	truncated := false

	for start := 0; start < len(candidates); start += searchScanChunkSize {
		if err := searchCtx.Err(); err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			data := baseData(trimmedQ)
			data.ErrorMessage = "検索が混み合っとるか時間切れになったわ。少し待ってから言葉を絞って試してや"
			renderHTML(w, http.StatusServiceUnavailable, true, searchPageTmpl, data, "保存ログ検索画面描けんかったわ")
			return
		}
		end := start + searchScanChunkSize
		if end > len(candidates) {
			end = len(candidates)
		}
		chunkURLs := make([]string, end-start)
		chunkIndex := make(map[string]int, end-start)
		for i := start; i < end; i++ {
			u := candidates[i].item.URL
			chunkURLs[i-start] = u
			chunkIndex[u] = i
		}

		serr := scanner.ScanCachedRawByURLs(searchCtx, chunkURLs, func(entry dat.Entry) error {
			if err := searchCtx.Err(); err != nil {
				return err
			}
			idx, found := chunkIndex[entry.URL]
			if !found {
				return nil
			}
			scannedThreads++
			thread, perr := dat.ParseCachedEntry(entry)
			if perr != nil || thread == nil {
				return nil
			}
			hidden := ng.hiddenPosts(thread.Posts)
			var isHidden func(dat.Post) bool
			if len(hidden) > 0 {
				isHidden = func(p dat.Post) bool { return hidden[p.Number] }
			}
			cand := candidates[idx]
			m := dat.SearchThread(thread, cand.item.Title, terms, isHidden, dat.DefaultSearchMaxExcerptsPerThread)
			if !m.Matched {
				return nil
			}
			hitSum := m.PostHitCount
			if m.TitleOnly {
				hitSum = 1
			}
			matched = append(matched, searchMatchRecord{
				candIndex:    idx,
				cand:         cand,
				match:        m,
				threadHitSum: hitSum,
			})
			return nil
		})
		if serr != nil {
			if errors.Is(serr, context.Canceled) || errors.Is(searchCtx.Err(), context.Canceled) {
				return
			}
			if errors.Is(serr, context.DeadlineExceeded) || errors.Is(searchCtx.Err(), context.DeadlineExceeded) {
				data := baseData(trimmedQ)
				data.ErrorMessage = "検索が混み合っとるか時間切れになったわ。少し待ってから言葉を絞って試してや"
				renderHTML(w, http.StatusServiceUnavailable, true, searchPageTmpl, data, "保存ログ検索画面描けんかったわ")
				return
			}
			log.Printf("保存ログ検索: キャッシュ走査失敗: %v", serr)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if len(matched) > searchMaxMatchedThreads {
			truncated = true
			break
		}
	}

	// チャンク内の SQLite 返却順を候補の優先順（お気に入り→履歴・ゴミ箱新しい順）へ戻す。
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].candIndex < matched[j].candIndex
	})
	if len(matched) > searchMaxMatchedThreads {
		truncated = true
		matched = matched[:searchMaxMatchedThreads]
	}

	totalThreads := len(matched)
	totalHits := 0
	for _, rec := range matched {
		totalHits += rec.threadHitSum
	}

	page := 1
	if n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("page"))); err == nil && n > 0 {
		page = n
	}
	totalPages := (totalThreads + searchPageSize - 1) / searchPageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}

	pageStart := (page - 1) * searchPageSize
	pageEnd := pageStart + searchPageSize
	if pageEnd > totalThreads {
		pageEnd = totalThreads
	}

	rows := make([]searchThreadView, 0, pageEnd-pageStart)
	for _, rec := range matched[pageStart:pageEnd] {
		excerpts := make([]searchExcerptView, 0, len(rec.match.Excerpts))
		for _, ex := range rec.match.Excerpts {
			excerpts = append(excerpts, searchExcerptView{
				Number:      ex.Number,
				ResHref:     rec.cand.threadHref + "#res" + strconv.Itoa(ex.Number),
				AuthorHTML:  template.HTML(ex.AuthorHTML),
				DateMain:    ex.DateMain,
				SnippetHTML: template.HTML(ex.SnippetHTML),
			})
		}
		remaining := 0
		if !rec.match.TitleOnly && rec.match.PostHitCount > len(excerpts) {
			remaining = rec.match.PostHitCount - len(excerpts)
		}
		rows = append(rows, searchThreadView{
			URL:           rec.cand.item.URL,
			ThreadHref:    rec.cand.threadHref,
			TitleHTML:     template.HTML(rec.match.TitleHTML),
			Board:         boardLink(rec.cand.item.URL),
			Origin:        rec.cand.originTag,
			IsDead:        rec.cand.item.IsDead,
			TitleOnly:     rec.match.TitleOnly,
			PostHitCount:  rec.match.PostHitCount,
			RemainingHits: remaining,
			Excerpts:      excerpts,
		})
	}

	data := baseData(trimmedQ)
	data.ScannedThreads = scannedThreads
	data.TotalThreads = totalThreads
	data.TotalHits = totalHits
	data.Truncated = truncated
	data.Rows = rows
	data.Page = page
	data.TotalPages = totalPages
	data.HasPrev = page > 1
	data.HasNext = page < totalPages

	renderHTML(w, http.StatusOK, true, searchPageTmpl, data, "保存ログ検索画面描けんかったわ")
}
