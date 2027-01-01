package app

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

const maxAutoNextChainHops = 3

type resolvedSubjectFetcher interface {
	FetchSubjectResolved(ctx context.Context, threadURL string) (dat.SubjectBoardResult, error)
}

func (s *Server) fetchBoardSubjectResolved(ctx context.Context, sampleURL string) (dat.SubjectBoardResult, error) {
	if rf, ok := s.subject.(resolvedSubjectFetcher); ok {
		return rf.FetchSubjectResolved(ctx, sampleURL)
	}
	threads, err := s.subject.FetchSubject(ctx, sampleURL)
	if err != nil {
		return dat.SubjectBoardResult{}, err
	}
	boardKey, _ := dat.NextThreadBoardGroupKey(sampleURL)
	buildURL := func(key string) (string, bool) {
		if dat.IsShitarabaURL(sampleURL) {
			return dat.ShitarabaThreadURL(sampleURL, key)
		}
		return dat.ThreadURL(sampleURL, key)
	}
	return dat.SubjectBoardResult{
		BoardKey:       boardKey,
		Threads:        threads,
		BuildThreadURL: buildURL,
	}, nil
}

func (s *Server) resolveNextThreadChain(
	ctx context.Context,
	username string,
	source store.ThreadRecord,
	subjects []dat.SubjectThread,
	buildURL func(key string) (string, bool),
	recordMiss bool,
) []string {
	curURL := source.URL
	curTitle := source.Title
	visited := map[string]bool{
		dat.CanonicalThreadIdentity(curURL): true,
	}
	var addedTitles []string

	for hop := 0; hop < maxAutoNextChainHops; hop++ {
		if ctx.Err() != nil {
			break
		}
		cand, found := dat.FindNextThread(curURL, curTitle, subjects, buildURL, visited)
		if !found {
			if recordMiss {
				if err := s.store.RecordNextThreadMiss(ctx, username, curURL); err != nil {
					log.Printf("次スレ検索: 未発見記録の保存失敗 %s: %v", curURL, err)
				}
			}
			break
		}
		visited[dat.CanonicalThreadIdentity(cand.URL)] = true

		res, err := s.store.RegisterAutoNextThread(ctx, username, curURL, cand.URL, cand.Title, cand.Count)
		if err != nil {
			log.Printf("次スレ検索: 自動登録失敗 %s -> %s: %v", curURL, cand.URL, err)
			break
		}
		if res.Outcome != store.AutoNextAdded {
			break
		}
		addedTitles = append(addedTitles, cand.Title)
		if cand.Count < 1000 {
			break
		}
		curURL = res.NextURL
		curTitle = cand.Title
	}
	return addedTitles
}

func (s *Server) runAutoNextSearchForBulk(ctx context.Context, username string, epoch int64) {
	if s.subject == nil || s.store == nil || ctx.Err() != nil || s.freshEpochOf(username) != epoch {
		return
	}
	enabled, err := s.store.AutoNextThreadEnabled(ctx, username)
	if err != nil {
		log.Printf("次スレ検索: 設定取得失敗: %v", err)
		return
	}
	if !enabled {
		return
	}

	threads, err := s.store.ListThreads(ctx, username)
	if err != nil {
		log.Printf("次スレ検索: スレ一覧取得失敗: %v", err)
		return
	}
	links, err := s.store.ListThreadNextLinks(ctx, username)
	if err != nil {
		log.Printf("次スレ検索: 探索状態取得失敗: %v", err)
		return
	}

	now := time.Now()
	groups := make(map[string][]store.ThreadRecord)
	var groupOrder []string
	for _, th := range threads {
		if !th.IsDead() {
			continue
		}
		if !links[th.URL].ShouldSearch(now, false) {
			continue
		}
		boardKey, ok := dat.NextThreadBoardGroupKey(th.URL)
		if !ok {
			continue
		}
		if _, exists := groups[boardKey]; !exists {
			groupOrder = append(groupOrder, boardKey)
		}
		groups[boardKey] = append(groups[boardKey], th)
	}
	if len(groupOrder) == 0 {
		return
	}

	jobs := make(chan string)
	var wg sync.WaitGroup
	workers := freshCheckConcurrency
	if len(groupOrder) < workers {
		workers = len(groupOrder)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for boardKey := range jobs {
				if ctx.Err() != nil || s.freshEpochOf(username) != epoch {
					return
				}
				sources := groups[boardKey]
				boardRes, ferr := s.fetchBoardSubjectResolved(ctx, sources[0].URL)
				if ferr != nil {
					// 403 等で subject.txt が取れない環境では静かにスキップし、Failed や miss には数えない。
					log.Printf("次スレ検索: subject.txt 取得失敗 (%s): %v", boardKey, ferr)
					continue
				}
				added := 0
				for _, src := range sources {
					if ctx.Err() != nil || s.freshEpochOf(username) != epoch {
						return
					}
					titles := s.resolveNextThreadChain(ctx, username, src, boardRes.Threads, boardRes.BuildThreadURL, true)
					added += len(titles)
				}
				if added > 0 {
					s.updateFreshStatusEpoch(username, epoch, func(st *freshCheckStatus) {
						st.AutoAdded += added
					})
				}
			}
		}()
	}

feed:
	for _, boardKey := range groupOrder {
		select {
		case jobs <- boardKey:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
}

func (s *Server) runAutoNextSearchForSingle(ctx context.Context, username string, record store.ThreadRecord) []string {
	if s.subject == nil || s.store == nil || !record.IsDead() {
		return nil
	}
	enabled, err := s.store.AutoNextThreadEnabled(ctx, username)
	if err != nil {
		log.Printf("次スレ検索: 設定取得失敗: %v", err)
		return nil
	}
	if !enabled {
		return nil
	}
	links, err := s.store.ListThreadNextLinks(ctx, username)
	if err != nil {
		log.Printf("次スレ検索: 探索状態取得失敗: %v", err)
		return nil
	}
	if !links[record.URL].ShouldSearch(time.Now(), true) {
		return nil
	}
	boardKey, ok := dat.NextThreadBoardGroupKey(record.URL)
	if !ok {
		return nil
	}
	boardRes, err := s.fetchBoardSubjectResolved(ctx, record.URL)
	if err != nil {
		log.Printf("次スレ検索: subject.txt 取得失敗 (%s): %v", boardKey, err)
		return nil
	}
	return s.resolveNextThreadChain(ctx, username, record, boardRes.Threads, boardRes.BuildThreadURL, true)
}

func (s *Server) findLinkedNextThread(ctx context.Context, username, nextURL string) *viewerNavLink {
	if s.store == nil || nextURL == "" {
		return nil
	}
	if th, found, err := s.store.GetThread(ctx, username, nextURL); err == nil && found {
		return &viewerNavLink{URL: th.URL, Title: th.Title}
	}
	targetIdent := dat.CanonicalThreadIdentity(nextURL)
	threads, err := s.store.ListThreads(ctx, username)
	if err != nil {
		return nil
	}
	for _, th := range threads {
		if dat.CanonicalThreadIdentity(th.URL) == targetIdent {
			return &viewerNavLink{URL: th.URL, Title: th.Title}
		}
	}
	return nil
}
