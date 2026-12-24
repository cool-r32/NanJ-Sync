package post

import (
	"context"
	"fmt"
	"html"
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
// newThreadInfo は classify/storePending/Confirm へ新規スレ立て送信を伝える構造体や。
type newThreadInfo struct {
	boardURL string // 板トップ URL (https://<host>/<board>/)
	board    string // 板ディレクトリ
	subject  string // スレタイ
}

var newThreadLinkRegexp = regexp.MustCompile(`(?i)/test/read\.cgi/([a-zA-Z0-9_-]+)/(\d{9,})/`)

// CreateThread は板に新しいスレッドを立てるやつや。
func (s *Service) CreateThread(ctx context.Context, boardURL, subject, name, mail, message string, opts PostOptions) (*Result, error) {
	loc, ok := dat.ParseBoardURL(boardURL)
	if !ok || dat.IsShitarabaURL(boardURL) || dat.IsShitarabaHost(boardURL) {
		return nil, fmt.Errorf("board URL %q is not a 5ch board this module can create threads on", boardURL)
	}
	if strings.TrimSpace(subject) == "" {
		return nil, fmt.Errorf("thread subject must not be empty")
	}
	if strings.TrimSpace(message) == "" {
		return nil, fmt.Errorf("thread message must not be empty")
	}
	// 3段階の外部通信が http.Server.WriteTimeout (15s) を大きく超過せんよう
	// CreateThread 全体で共通のデッドラインを共有するで。
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()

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

// resolveNewThreadResult は、新規スレ立ての成功結果で新しいスレの
// URL がまだ板 URL のままやったら、subject.txt でタイトル一致の
// 最新スレを探して埋めるやつや (WishList 16)。見つからへんかったら
// 立てたはずやのに場所が分からん旨のエラーにするんや — 黙って
// 重複投稿するより、板の一覧で確認してもらう方がええからな。
func (s *Service) resolveNewThreadResult(ctx context.Context, nt *newThreadInfo, result *Result) *Result {
	if result.Kind != KindSuccess || result.ThreadURL != nt.boardURL {
		return result
	}
	if resolved, err := s.resolveNewThreadSubject(ctx, nt); err == nil {
		result.ThreadURL = resolved
		result.Subject = nt.subject
		return result
	} else {
		return &Result{Kind: KindError, ThreadURL: nt.boardURL, Message: "スレは立てたはずやのに、新しいスレの場所が分からへんかったわ。板の一覧でタイトルを確認してや", Detail: err.Error()}
	}
}

func (s *Service) fetchNewThreadForm(ctx context.Context, boardURL, subject, name, mail, message string) (string, []formField, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	raw, err := s.getBoundedPage(ctx, boardURL, "board page")
	if err != nil {
		return "", nil, err
	}
	return extractNewThreadForm(dat.DecodeSJIS(raw), boardURL, subject, name, mail, message)
}

func extractNewThreadForm(page, boardURL, subject, name, mail, message string) (string, []formField, error) {
	base, err := url.Parse(boardURL)
	if err != nil {
		return "", nil, fmt.Errorf("parse board URL: %w", err)
	}
	for _, form := range extractHTMLForms(page) {
		hasSubject := false
		for _, field := range form.fields {
			if field.Name == "subject" {
				hasSubject = true
				break
			}
		}
		if !hasSubject {
			continue
		}
		action, ok := validateSameHostAction(base, form.action, isBBSCGIPath)
		if !ok {
			continue
		}
		fields := append([]formField(nil), form.fields...)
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
	return "", nil, fmt.Errorf("board page has no new-thread form")
}

func extractNewThreadLink(page, target, board string) string {
	var match string
	for _, m := range newThreadLinkRegexp.FindAllStringSubmatch(page, -1) {
		if strings.EqualFold(m[1], board) {
			match = m[0]
			break
		}
	}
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
	raw, err := s.getBoundedPage(ctx, loc.SubjectURL(), "subject.txt")
	if err != nil {
		return "", err
	}
	// 5ch は送信時に SJIS 変換（〜→～、非対応文字→&#...;）と前後空白の正規化を
	// 行うため、比較側も同じラウンドトリップ正規化で照合するで。
	wantSubject := strings.TrimSpace(nt.subject)
	wantNormalized := wantSubject
	if enc, err := EncodeSJIS(wantSubject); err == nil {
		wantNormalized = strings.TrimSpace(html.UnescapeString(dat.DecodeSJIS(enc)))
	}
	var bestKey string
	var bestNum int64 = -1
	for _, thread := range dat.ParseSubject(raw) {
		gotTitle := strings.TrimSpace(thread.Title)
		if gotTitle != wantSubject && gotTitle != wantNormalized {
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
