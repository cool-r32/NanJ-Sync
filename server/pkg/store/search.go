package store

import (
	"context"
	"sort"
	"strings"
	"time"
)

// KnownThreadOrigin は検索対象となる既知スレッドの出所を表す。
type KnownThreadOrigin string

const (
	KnownThreadFavorite KnownThreadOrigin = "favorite"
	KnownThreadHistory  KnownThreadOrigin = "history"
	KnownThreadTrash    KnownThreadOrigin = "trash"
)

// KnownSearchThread はログイン中ユーザーの既知スレッド（お気に入り・読み込み履歴・ゴミ箱）
// 1 件分のメタ情報。
type KnownSearchThread struct {
	URL        string
	Title      string
	Origin     KnownThreadOrigin
	IsFavorite bool
	IsDead     bool
	SortAt     string
}

func parseRFC3339SortTime(raw string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}
	}
	return t
}

// ListKnownSearchThreads はログイン中ユーザー自身の既知スレッドを
// 「お気に入り（updated_at DESC） → お気に入り外の履歴・ゴミ箱（新しい順）」で重複なく返す。
// 既存の読み込み DB のみを参照するため、DB 書き込みや新規日次ファイル作成は一切行わない。
func (s *Store) ListKnownSearchThreads(ctx context.Context, username string) ([]KnownSearchThread, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, nil
	}

	favorites, err := s.ListThreads(ctx, username)
	if err != nil {
		return nil, err
	}
	trashed, err := s.ListTrashedThreads(ctx, username)
	if err != nil {
		return nil, err
	}
	history, err := s.ListReadHistory(ctx, username, HistoryRetention, 0)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(favorites)+len(trashed)+len(history))
	result := make([]KnownSearchThread, 0, len(favorites)+len(trashed)+len(history))

	// 第 1 優先: 現在のお気に入り（ListThreads は updated_at DESC, url ASC）。
	for _, r := range favorites {
		u := strings.TrimSpace(r.URL)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		result = append(result, KnownSearchThread{
			URL:        u,
			Title:      r.Title,
			Origin:     KnownThreadFavorite,
			IsFavorite: true,
			IsDead:     r.IsDead(),
			SortAt:     r.UpdatedAt,
		})
	}

	// 第 2 優先: お気に入り外の履歴・ゴミ箱を URL で統合して新しい順に並べる。
	type nonFavCandidate struct {
		item   KnownSearchThread
		sortAt time.Time
	}
	nonFavMap := make(map[string]nonFavCandidate, len(trashed)+len(history))

	for _, d := range trashed {
		u := strings.TrimSpace(d.URL)
		if u == "" || seen[u] {
			continue
		}
		nonFavMap[u] = nonFavCandidate{
			item: KnownSearchThread{
				URL:        u,
				Title:      d.Title,
				Origin:     KnownThreadTrash,
				IsFavorite: false,
				IsDead:     d.Archived || d.Count >= 1000,
				SortAt:     d.UpdatedAt,
			},
			sortAt: parseRFC3339SortTime(d.UpdatedAt),
		}
	}

	for _, h := range history {
		u := strings.TrimSpace(h.URL)
		if u == "" || seen[u] {
			continue
		}
		hTime := parseRFC3339SortTime(h.At)
		if existing, ok := nonFavMap[u]; ok {
			// ゴミ箱と履歴の両方にある場合はゴミ箱バッジを優先し、時刻は新しい方を採る。
			if existing.item.Title == "" && h.Title != "" {
				existing.item.Title = h.Title
			}
			if hTime.After(existing.sortAt) {
				existing.sortAt = hTime
				existing.item.SortAt = h.At
			}
			nonFavMap[u] = existing
			continue
		}
		nonFavMap[u] = nonFavCandidate{
			item: KnownSearchThread{
				URL:        u,
				Title:      h.Title,
				Origin:     KnownThreadHistory,
				IsFavorite: false,
				IsDead:     false,
				SortAt:     h.At,
			},
			sortAt: hTime,
		}
	}

	if len(nonFavMap) > 0 {
		nonFav := make([]nonFavCandidate, 0, len(nonFavMap))
		for _, c := range nonFavMap {
			nonFav = append(nonFav, c)
		}
		sort.SliceStable(nonFav, func(i, j int) bool {
			if !nonFav[i].sortAt.Equal(nonFav[j].sortAt) {
				return nonFav[i].sortAt.After(nonFav[j].sortAt)
			}
			return nonFav[i].item.URL < nonFav[j].item.URL
		})
		for _, c := range nonFav {
			result = append(result, c.item)
		}
	}

	return result, nil
}
