package dat

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SubjectThread は板の subject.txt の1行分：板にある現行スレで、
// 板自身の（活動）順。
type SubjectThread struct {
	Key   string // DAT キー（スレ id）。スレの開始時刻（Unix 秒）でもある
	Title string
	Count int64 // subject.txt からのレス数。行に無ければ 0
}

// CreatedAt はキーから導いたスレの開始時刻を返す
// （5ch のスレキーはスレが立てられた Unix 時刻）。
// もっともらしいタイムスタンプでないキーでは ok は false。
func (t SubjectThread) CreatedAt() (time.Time, bool) {
	sec, err := strconv.ParseInt(strings.TrimSpace(t.Key), 10, 64)
	if err != nil || sec <= 0 {
		return time.Time{}, false
	}
	return time.Unix(sec, 0), true
}

// Momentum は1日あたりのレス数（レス/日）でのスレの投稿
// レート。専用 5ch ブラウザの標準の勢い。キーが
// タイムスタンプでなければ ok は false。
func (t SubjectThread) Momentum(now time.Time) (float64, bool) {
	created, ok := t.CreatedAt()
	if !ok {
		return 0, false
	}
	ageDays := now.Sub(created).Hours() / 24
	if ageDays <= 0 {
		// 立てられたばかり（または時計がずれた）スレ：レートは
		// 少なくとも今までの件数以上である。
		return float64(t.Count), true
	}
	return float64(t.Count) / ageDays, true
}

// ParseSubject は生の subject.txt（Shift_JIS バイト列）を板の
// スレ一覧にデコードする。
//
// 形式：1行に1スレ、"{key}.dat<>{title} ({count})"。
// タイトル自体が "<>" や括弧を含むことがあるため、分割は
// 最初の "<>" だけで行う。件数は末尾の " (NNN)" から取る —
// それ以外は Count を 0（不明）のままにし、残り全部をタイトルとして
// 保持する。"<>" 区切りが無い行はスキップする。
func ParseSubject(raw []byte) []SubjectThread {
	text := DecodeSJIS(raw)
	threads := make([]SubjectThread, 0, 256)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		keyPart, rest, found := strings.Cut(line, "<>")
		if !found {
			continue
		}
		key := strings.TrimSpace(keyPart)
		if strings.HasSuffix(key, ".dat") {
			key = strings.TrimSuffix(key, ".dat")
		} else {
			key = strings.TrimSuffix(key, ".cgi")
		}
		if !isValidSegment(key) {
			continue
		}
		title := rest
		var count int64
		if open := strings.LastIndex(rest, " ("); open >= 0 && strings.HasSuffix(rest, ")") {
			if n, err := strconv.ParseInt(rest[open+2:len(rest)-1], 10, 64); err == nil && n >= 0 {
				title = rest[:open]
				count = n
			}
		}
		// subject.txt のタイトルは HTML エンティティを含む
		// （&gt; や、Shift_JIS に無い絵文字の &#128566; のような
		// 数値文字参照）。表示側のテンプレートが再エスケープ
		// するため、ここで1回だけ戻す。
		threads = append(threads, SubjectThread{Key: key, Title: html.UnescapeString(title), Count: count})
	}
	return threads
}

// subjectBudget は subject.txt 取得1回の上限。ファイルは小さい
// （数十 KB）ため、HTTP サーバの 15s WriteTimeout の内側に
// 収まる範囲で余裕を持たせている。
const subjectBudget = 10 * time.Second

// maxSubjectSize は subject.txt ダウンロードの上限。現行スレが
// 千件ある板でも数百 KB しかない。
const maxSubjectSize = 8 << 20

// FetchSubject は loc が属する板の subject.txt を取得して
// パースする。素の一発 GET である — DAT ファイルと違って
// subject.txt は小さく、板ページは新鮮なものを欲しがるため、
// キャッシュは関与しない。nil の client は defaultSafeClient (safehttp.NewClient) を
// 使い、空の userAgent は DefaultUserAgent を使う。HTTP 403/404 は
// DAT フェッチャと同じく ErrForbidden/ErrNotFound に対応する。
func FetchSubject(ctx context.Context, client *http.Client, userAgent string, loc Location) ([]SubjectThread, error) {
	return getSubject(ctx, client, userAgent, loc.SubjectURL(), ParseSubject)
}

// FetchShitarabaSubject はしたらば板向けの FetchSubject：
// subject.txt は異なる URL 形式の場所にあり
// （ShitarabaLocation.SubjectURL を参照）、JBBS 独自の行形式のため、
// 取得は共有しつつパーサはしたらばのものを使う。
func FetchShitarabaSubject(ctx context.Context, client *http.Client, userAgent string, loc ShitarabaLocation) ([]SubjectThread, error) {
	return getSubject(ctx, client, userAgent, loc.SubjectURL(), ParseShitarabaSubject)
}

// getSubject は subject.txt URL を1件取得して、指定された
// ネットワークのパーサでパースする。
func getSubject(ctx context.Context, client *http.Client, userAgent string, subjectURL string, parse func([]byte) []SubjectThread) ([]SubjectThread, error) {
	if client == nil {
		client = defaultSafeClient
	}
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}

	ctx, cancel := context.WithTimeout(ctx, subjectBudget)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, subjectURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build subject request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch subject: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		return nil, ErrForbidden
	case http.StatusNotFound:
		return nil, ErrNotFound
	default:
		return nil, fmt.Errorf("fetch subject: unexpected status %s", resp.Status)
	}

	body, err := readLimited(resp.Body, maxSubjectSize, "subject body")
	if err != nil {
		return nil, err
	}
	return parse(body), nil
}

// FetchSubject はスレ URL をその板に解決し、フェッチャの
// client と user agent を使って板の subject.txt を取得する。
// 移転した板は DAT フェッチャとまったく同じように追う
// （bbsmenu.go を参照）：覚えている移転はそのまま使い、保存済み
// URL のホストで subject.txt が 404 になったら移転を1回解決して、
// 板の現在のホームで取得をやり直す — 保存済みのお気に入りの
// 下から板が移転しただけで板ページが壊れてはいけない。
func (s *Service) FetchSubject(ctx context.Context, threadURL string) ([]SubjectThread, error) {
	// したらば板には独自の subject.txt の場所がある；下の
	// 板移転の仕組みは 5ch 専用で、ここには絶対に適用されない。
	if sloc, ok := ParseShitarabaURL(threadURL); ok {
		var client *http.Client
		userAgent := ""
		if s.Fetcher != nil {
			client = s.Fetcher.Client
			userAgent = s.Fetcher.userAgent()
		}
		return FetchShitarabaSubject(ctx, client, userAgent, sloc)
	}
	origLoc, ok := ParseThreadURL(threadURL)
	if !ok {
		return nil, fmt.Errorf("cannot derive board from %q", threadURL)
	}
	return s.fetchSubjectAt(ctx, origLoc)
}

// FetchSubjectForBoard は裸の location が指す板の subject.txt を
// 取得する。これはメニューブラウザ（WishList 05）のためにあり、
// スレ URL ではなく BBS メニューからの板 location を
// 持っている；移転への追従は FetchSubject とまったく同じ。
func (s *Service) FetchSubjectForBoard(ctx context.Context, loc Location) ([]SubjectThread, error) {
	return s.fetchSubjectAt(ctx, loc)
}

// SubjectBoardResult は板の subject.txt 取得結果と、移転解決後の板に応じた
// 正規スレ URL 組み立て関数を束ねる。
type SubjectBoardResult struct {
	BoardKey       string
	Threads        []SubjectThread
	BuildThreadURL func(key string) (string, bool)
}

// NextThreadBoardGroupKey は同一板の subject.txt を 1 回に集約するための正規化キーを返す。
// 5ch.net / 5ch.io は同一ファミリーとして束ね、BBSPINK や他ホストとは区別する。
func NextThreadBoardGroupKey(threadURL string) (string, bool) {
	if sloc, ok := ParseShitarabaURL(threadURL); ok {
		return "jbbs:" + strings.ToLower(sloc.Host) + "/" + sloc.Category + "/" + sloc.Board, true
	}
	loc, ok := ParseThreadURL(threadURL)
	if !ok {
		return "", false
	}
	if Is5chHost(loc.Host) {
		return "fam:" + hostFamily(loc.Host) + "/" + loc.Board, true
	}
	return "host:" + strings.ToLower(loc.Host) + "/" + loc.Board, true
}

// FetchSubjectResolved は FetchSubject と同じ手順で subject.txt を取得しつつ、
// 板移転が解決された場合は移転先ホストでスレ URL を組み立てる関数を返す。
func (s *Service) FetchSubjectResolved(ctx context.Context, threadURL string) (SubjectBoardResult, error) {
	boardKey, _ := NextThreadBoardGroupKey(threadURL)
	if sloc, ok := ParseShitarabaURL(threadURL); ok {
		var client *http.Client
		userAgent := ""
		if s.Fetcher != nil {
			client = s.Fetcher.Client
			userAgent = s.Fetcher.userAgent()
		}
		threads, err := FetchShitarabaSubject(ctx, client, userAgent, sloc)
		if err != nil {
			return SubjectBoardResult{}, err
		}
		return SubjectBoardResult{
			BoardKey: boardKey,
			Threads:  threads,
			BuildThreadURL: func(key string) (string, bool) {
				return ShitarabaThreadURL(threadURL, key)
			},
		}, nil
	}
	origLoc, ok := ParseThreadURL(threadURL)
	if !ok {
		return SubjectBoardResult{}, fmt.Errorf("cannot derive board from %q", threadURL)
	}
	threads, resolvedLoc, err := s.fetchSubjectResolvedAt(ctx, origLoc)
	if err != nil {
		return SubjectBoardResult{}, err
	}
	moved := !strings.EqualFold(resolvedLoc.Host, origLoc.Host) || !strings.EqualFold(resolvedLoc.Scheme, origLoc.Scheme)
	return SubjectBoardResult{
		BoardKey: boardKey,
		Threads:  threads,
		BuildThreadURL: func(key string) (string, bool) {
			key = strings.TrimSpace(key)
			if !isValidSegment(key) {
				return "", false
			}
			if moved {
				return resolvedLoc.ThreadURL(key), true
			}
			return ThreadURL(threadURL, key)
		},
	}, nil
}

// fetchSubjectAt は解決済みの板 location から始める、FetchSubject の
// 5ch フロー。
func (s *Service) fetchSubjectAt(ctx context.Context, origLoc Location) ([]SubjectThread, error) {
	threads, _, err := s.fetchSubjectResolvedAt(ctx, origLoc)
	return threads, err
}

func (s *Service) fetchSubjectResolvedAt(ctx context.Context, origLoc Location) ([]SubjectThread, Location, error) {
	var client *http.Client
	userAgent := ""
	if s.Fetcher != nil {
		client = s.Fetcher.Client
		userAgent = s.Fetcher.userAgent()
	}
	var threads []SubjectThread
	resolvedLoc := origLoc
	err := s.Fetcher.withBoardRelocation(ctx, origLoc, subjectBudget, func(target Location, _ bool) error {
		t, ferr := FetchSubject(ctx, client, userAgent, target)
		if ferr == nil {
			threads = t
			resolvedLoc = target
		}
		return ferr
	})
	return threads, resolvedLoc, err
}
