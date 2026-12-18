package post

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
)

// WishList 16: 新規スレ立て (5ch)。
//
// スレ立ては返信と違って、まず板ページを読んで板が出した
// 新規スレッド作成フォーム (site/bbs/time/cert) を取らなあかん
// (2026-12-17 のスパイクで生の板ページから確認済み)。フォーム
// の欄は配信された順序のまま、タイトル/名前/メール/本文だけ
// 読み手の値で差し替えて bbs.cgi へ送るんや。成功の答えは
// 返信と同じ「書きこみました」かスレへのリダイレクトで、新しい
// スレの URL はその応答 (リダイレクト先かページ内のリンク)
// から抜く。抜けへんかったら subject.txt でタイトル一致の
// 最新スレを探すんや。UPLIFT・どんぐりの選択は返信と同じ
// PostOptions で運ぶで。したらばは対象外や (16 は 5ch だけ)。

// newThreadInfo は、classify/storePending/Confirm へ「これは
// 新規スレ立ての送信や」と伝えるためのもんや。
type newThreadInfo struct {
	boardURL string // 板トップ URL (https://<host>/<board>/)
	board    string // 板ディレクトリ
	subject  string // スレタイ
}

// CreateThread は板に新しいスレッドを立てるやつや。boardURL は
// 板トップ URL、subject はスレタイ、message は >>1 の本文や。
// 成功したら Result.ThreadURL は新しいスレの URL になるで。
func (s *Service) CreateThread(ctx context.Context, boardURL, subject, name, mail, message string, opts PostOptions) (*Result, error) {
	loc, ok := dat.ParseBoardURL(boardURL)
	if !ok || dat.IsShitarabaURL(boardURL) {
		return nil, fmt.Errorf("board URL %q is not a 5ch board this module can create threads on", boardURL)
	}
	if strings.TrimSpace(subject) == "" {
		return nil, fmt.Errorf("thread subject must not be empty")
	}
	if strings.TrimSpace(message) == "" {
		return nil, fmt.Errorf("thread message must not be empty")
	}
	bbsURL, fields, err := s.fetchNewThreadForm(ctx, boardURL, subject, name, mail, message)
	if err != nil {
		return nil, err
	}
	nt := &newThreadInfo{boardURL: boardURL, board: loc.Board, subject: subject}
	result, err := s.doSubmit(ctx, boardURL, bbsURL, boardURL, fields, opts.NoUplift, opts.NoDonguri, nt)
	if err != nil {
		return nil, err
	}
	return s.resolveNewThreadResult(ctx, nt, result), nil
}

// fetchNewThreadForm は板ページを読んで、板が出した新規スレッド
// 作成フォームを bbs.cgi の URL と欄の並びごと取るやつや。
// 欄は配信された順序のまま、タイトル/名前/メール/本文だけ
// 読み手の値で差し替えるんや。
func (s *Service) fetchNewThreadForm(ctx context.Context, boardURL, subject, name, mail, message string) (string, []formField, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, boardURL, nil)
	if err != nil {
		return "", nil, fmt.Errorf("build board request: %w", err)
	}
	req.Header.Set("User-Agent", s.userAgent())
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("fetch board page: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("fetch board page: status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return "", nil, fmt.Errorf("read board page: %w", err)
	}
	if len(raw) > maxResponseSize {
		return "", nil, fmt.Errorf("board page exceeds %d bytes", maxResponseSize)
	}
	return extractNewThreadForm(dat.DecodeSJIS(raw), boardURL, subject, name, mail, message)
}

var textareaTagPattern = quotedTagPattern("textarea")

// extractNewThreadForm は板ページの HTML から新規スレッド作成
// フォームを抜くやつや。subject 欄を持つ最初の <form> を
// 対象にする (確認フォームと違って action が bbs.cgi やない
// フォームは跳ばすんや)。欄は inputPattern と textarea を
// 文書順に辿って、配信された順序のまま返す。タイトル/名前/
// メール/本文は読み手の値で差し替えるんや。
func extractNewThreadForm(page, boardURL, subject, name, mail, message string) (string, []formField, error) {
	base, err := url.Parse(boardURL)
	if err != nil {
		return "", nil, fmt.Errorf("parse board URL: %w", err)
	}
	var action string
	formOpenEnd := -1
	for _, loc := range formTagPattern.FindAllStringIndex(page, -1) {
		tag := page[loc[0]:loc[1]]
		if strings.HasPrefix(strings.ToLower(tag), "</") {
			continue
		}
		region := page[loc[1]:]
		if end := formTagPattern.FindStringIndex(region); end != nil &&
			strings.HasPrefix(strings.ToLower(region[end[0]:end[1]]), "</") {
			region = region[:end[0]]
		}
		if !strings.Contains(strings.ToLower(region), `name="subject"`) &&
			!strings.Contains(strings.ToLower(region), `name='subject'`) {
			continue
		}
		resolved, err := resolveAction(base, parseAttrs(tag)["action"])
		if err != nil || !strings.Contains(resolved, "bbs.cgi") {
			continue
		}
		action, formOpenEnd = resolved, loc[1]
		break
	}
	if formOpenEnd < 0 {
		return "", nil, fmt.Errorf("board page has no new-thread form")
	}
	region := page[formOpenEnd:]
	if end := formTagPattern.FindStringIndex(region); end != nil &&
		strings.HasPrefix(strings.ToLower(region[end[0]:end[1]]), "</") {
		region = region[:end[0]]
	}
	// MESSAGE は textarea や (inputPattern だけやと拾えへん)。
	// 配信フォームでは最後尾やから、input の並びの後ろに足すんや。
	fields, _ := extractFormFields(region)
	messageSeen := false
	for _, field := range fields {
		if field.Name == "MESSAGE" {
			messageSeen = true
		}
	}
	if !messageSeen {
		for _, loc := range textareaTagPattern.FindAllStringIndex(region, -1) {
			tag := region[loc[0]:loc[1]]
			if strings.HasPrefix(strings.ToLower(tag), "</") {
				continue
			}
			if parseAttrs(tag)["name"] == "MESSAGE" {
				fields = append(fields, formField{Name: "MESSAGE", Value: ""})
				break
			}
		}
	}
	for i := range fields {
		switch fields[i].Name {
		case "subject":
			fields[i].Value = subject
		case "FROM":
			fields[i].Value = name
		case "mail":
			fields[i].Value = mail
		case "MESSAGE":
			fields[i].Value = message
		}
	}
	return action, fields, nil
}

// newThreadLinkPattern は成功ページから新しいスレへのリンクを
// 抜くためのもんや。板ディレクトリと 9 桁以上のスレキーで絞るんや。
func newThreadLinkPattern(board string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)/test/read\.cgi/` + regexp.QuoteMeta(board) + `/(\d{9,})/`)
}

// extractNewThreadLink は成功ページから新しいスレの URL を抜く
// やつや。href の相対リンクは bbs.cgi の URL に対して解決するんや。
// 見つからへんかったら "" や。
func extractNewThreadLink(page, target, board string) string {
	match := newThreadLinkPattern(board).FindString(page)
	if match == "" {
		return ""
	}
	base, err := url.Parse(target)
	if err != nil {
		return ""
	}
	resolved, err := resolveAction(base, match)
	if err != nil {
		return ""
	}
	return resolved
}

// resolveNewThreadSubject は、立てたはずのスレの URL が応答から
// 取れへんかったとき、subject.txt でタイトル一致の最新スレを
// 探すやつや。キーは unix タイムスタンプやから、最大のキーが
// 一番新しいスレやで。
func (s *Service) resolveNewThreadSubject(ctx context.Context, nt *newThreadInfo) (string, error) {
	loc, ok := dat.ParseBoardURL(nt.boardURL)
	if !ok {
		return "", fmt.Errorf("cannot derive board from %q", nt.boardURL)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc.SubjectURL(), nil)
	if err != nil {
		return "", fmt.Errorf("build subject request: %w", err)
	}
	req.Header.Set("User-Agent", s.userAgent())
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch subject.txt: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch subject.txt: status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return "", fmt.Errorf("read subject.txt: %w", err)
	}
	if len(raw) > maxResponseSize {
		return "", fmt.Errorf("subject.txt exceeds %d bytes", maxResponseSize)
	}
	var bestKey string
	var bestNum int64 = -1
	for _, thread := range dat.ParseSubject(raw) {
		if thread.Title != nt.subject {
			continue
		}
		num, err := strconv.ParseInt(thread.Key, 10, 64)
		if err != nil {
			continue
		}
		if num > bestNum {
			bestNum, bestKey = num, thread.Key
		}
	}
	if bestKey == "" {
		return "", fmt.Errorf("subject.txt has no thread titled %q", nt.subject)
	}
	return loc.ThreadURL(bestKey), nil
}
