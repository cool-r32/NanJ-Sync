package dat

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SubjectThread は板の subject.txt の1行分や：板におる現行スレで、
// 板自身の（活動）順やで。
type SubjectThread struct {
	Key   string // DAT キー（スレ id）や。スレの開始時刻（Unix 秒）でもあるで
	Title string
	Count int64 // subject.txt からのレス数や。行に無かったら 0 や
}

// CreatedAt はキーから導いたスレの開始時刻を返すやつや
// （5ch のスレキーはスレが立てられた Unix 時刻や）。
// もっともらしいタイムスタンプやないキーでは ok は false やで。
func (t SubjectThread) CreatedAt() (time.Time, bool) {
	sec, err := strconv.ParseInt(strings.TrimSpace(t.Key), 10, 64)
	if err != nil || sec <= 0 {
		return time.Time{}, false
	}
	return time.Unix(sec, 0), true
}

// Momentum は1日あたりのレス数（レス/日）でのスレの投稿
// レートや。専用 5ch ブラウザの標準の勢いやで。キーが
// タイムスタンプやなかったら ok は false や。
func (t SubjectThread) Momentum(now time.Time) (float64, bool) {
	created, ok := t.CreatedAt()
	if !ok {
		return 0, false
	}
	ageDays := now.Sub(created).Hours() / 24
	if ageDays <= 0 {
		// 立てられたばかり（か時計がずれた）スレや：レートは
		// 少なくとも今までの件数以上やで。
		return float64(t.Count), true
	}
	return float64(t.Count) / ageDays, true
}

// ParseSubject は生の subject.txt（Shift_JIS バイト列）を板の
// スレ一覧にデコードするやつや。
//
// 形式や：1行に1スレ、"{key}.dat<>{title} ({count})" やで。
// タイトル自体が "<>" や括弧を含むことがあるから、分割は
// 最初の "<>" だけで行うんや。件数は末尾の " (NNN)" から取るで —
// それ以外は Count を 0（不明）のままにして、残り全部をタイトルとして
// 保持するんや。"<>" 区切りが無い行はスキップするで。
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
		key := strings.TrimSuffix(strings.TrimSpace(keyPart), ".dat")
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
		// subject.txt のタイトルは HTML エンティティを含むで
		// （&gt; や、Shift_JIS に無い絵文字の &#128566; みたいな
		// 数値文字参照や）。表示側のテンプレートが再エスケープ
		// するから、ここで1回だけ戻すんや。
		threads = append(threads, SubjectThread{Key: key, Title: html.UnescapeString(title), Count: count})
	}
	return threads
}

// subjectBudget は subject.txt 取得1回の上限や。ファイルは小さい
// （数十 KB）から、これは HTTP サーバの 15s WriteTimeout の内側に
// 収まる範囲で余裕を持たせとるで。
const subjectBudget = 10 * time.Second

// maxSubjectSize は subject.txt ダウンロードの上限や。現行スレが
// 千件ある板でも数百 KB しかあらへんで。
const maxSubjectSize = 8 << 20

// FetchSubject は loc が属する板の subject.txt を取ってきて
// パースするやつや。素の一発 GET やで — DAT ファイルと違って
// subject.txt は小さくて、板ページは新鮮なやつを欲しがるから、
// キャッシュは関与せんのや。nil の client は http.DefaultClient を
// 使い、空の userAgent は DefaultUserAgent を使うで。HTTP 403/404 は
// DAT フェッチャと同じく ErrForbidden/ErrNotFound に対応するんや。
func FetchSubject(ctx context.Context, client *http.Client, userAgent string, loc Location) ([]SubjectThread, error) {
	return getSubject(ctx, client, userAgent, loc.SubjectURL(), ParseSubject)
}

// FetchShitarabaSubject は したらば 板向けの FetchSubject や：
// subject.txt は違う URL 形式の場所におって
// （ShitarabaLocation.SubjectURL を見てや）、JBBS 独自の行形式やから、
// 取得は共有しつつパーサは したらば のやつを使うんや。
func FetchShitarabaSubject(ctx context.Context, client *http.Client, userAgent string, loc ShitarabaLocation) ([]SubjectThread, error) {
	return getSubject(ctx, client, userAgent, loc.SubjectURL(), ParseShitarabaSubject)
}

// getSubject は subject.txt URL を1件取ってきて、指定された
// ネットワークのパーサでパースするやつや。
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

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubjectSize+1))
	if err != nil {
		return nil, fmt.Errorf("read subject body: %w", err)
	}
	if len(body) > maxSubjectSize {
		return nil, fmt.Errorf("subject body exceeds %d bytes", maxSubjectSize)
	}
	return parse(body), nil
}

// FetchSubject はスレ URL をその板に解決して、フェッチャの
// client と user agent を使って板の subject.txt を取るやつや。
// 移転した板は DAT フェッチャとまったく同じように追うで
// （bbsmenu.go を見てや）：覚えとる移転はそのまま使って、保存済み
// URL のホストで subject.txt が 404 になったら移転を1回解決して、
// 板の現在のホームで取得をやり直すんや — 保存済みのお気に入りの
// 下から板が移転したってだけで板ページが壊れたらあかんのや。
func (s *Service) FetchSubject(ctx context.Context, threadURL string) ([]SubjectThread, error) {
	// したらば 板には独自の subject.txt の場所があるんや；下の
	// 板移転の仕組みは 5ch 専用で、ここには絶対に適用されへん。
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
// 取るやつや。これはメニューブラウザ（WishList 05）のためにあるんや、
// そいつはスレ URL やのうて BBS メニューからの板 location を
// 持っとるからや；移転への追従は FetchSubject とまったく同じやで。
func (s *Service) FetchSubjectForBoard(ctx context.Context, loc Location) ([]SubjectThread, error) {
	return s.fetchSubjectAt(ctx, loc)
}

// fetchSubjectAt は解決済みの板 location から始める、FetchSubject の
// 5ch フローや。
func (s *Service) fetchSubjectAt(ctx context.Context, origLoc Location) ([]SubjectThread, error) {
	var client *http.Client
	userAgent := ""
	loc := origLoc
	usedMemory := false
	if s.Fetcher != nil {
		client = s.Fetcher.Client
		userAgent = s.Fetcher.userAgent()
		if moved, ok := s.Fetcher.rememberedLocation(origLoc); ok {
			loc = moved
			usedMemory = true
		}
	}
	threads, err := FetchSubject(ctx, client, userAgent, loc)
	if err != nil && errors.Is(err, ErrNotFound) && s.Fetcher != nil {
		excludeHost := ""
		if usedMemory {
			s.Fetcher.forgetLocation(origLoc)
			excludeHost = loc.Host
		}
		resolveCtx, cancel := context.WithTimeout(ctx, subjectBudget)
		moved, ok := s.Fetcher.resolveBoardFrom(resolveCtx, origLoc, excludeHost)
		cancel()
		if ok && moved.Host != loc.Host {
			retried, rerr := FetchSubject(ctx, client, userAgent, moved)
			if rerr == nil {
				s.Fetcher.rememberLocation(origLoc, moved)
				return retried, nil
			}
			if errors.Is(rerr, ErrForbidden) {
				return nil, rerr
			}
		}
	}
	return threads, err
}
