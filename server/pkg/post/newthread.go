package post

import (
	"context"
	"fmt"
	"html"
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
// 新規スレッド作成フォーム (site/bbs/time/cert) を取る必要がある
// (2026-12-17 のスパイクで生の板ページから確認済み)。フォーム
// の欄は配信された順序のまま、タイトル/名前/メール/本文だけ
// 読み手の値で差し替えて bbs.cgi へ送る。成功の応答は
// 返信と同じ「書きこみました」かスレへのリダイレクトで、新しい
// スレの URL はその応答 (リダイレクト先かページ内のリンク)
// から抜く。抜けなければ subject.txt でタイトル一致の
// 最新スレを探す。UPLIFT・どんぐりの選択は返信と同じ
// PostOptions で運ぶ。したらばは対象外 (16 は 5ch だけ)。
// newThreadInfo は classify/storePending/Confirm へ新規スレ立て送信を伝える構造体。
type newThreadInfo struct {
	boardURL string // 板トップ URL (https://<host>/<board>/)
	board    string // 板ディレクトリ
	subject  string // スレタイ
}

var newThreadLinkRegexp = regexp.MustCompile(`(?i)/test/read\.cgi/([a-zA-Z0-9_-]+)/(\d{9,})/`)

// CreateThread は板に新しいスレッドを立てる。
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
	// 3段階の外部通信が http.Server.WriteTimeout (15s) を大きく超過しないよう
	// CreateThread 全体で共通のデッドラインを共有する。
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()

	var eph ephemeralState
	if s.ephemeral || opts.StrictCredentials {
		eph = ephemeralState{active: true, jar: newEphemeralJar()}
	}
	bbsURL, fields, err := s.fetchNewThreadForm(ctx, eph.jar, boardURL, subject, name, mail, message)
	if err != nil {
		return nil, err
	}
	nt := &newThreadInfo{boardURL: boardURL, board: loc.Board, subject: subject}
	meta := submittedMeta{name: name, mail: mail, boardURL: boardURL, defaultAction: opts.DefaultAction}
	result, err := s.doSubmitWithState(ctx, boardURL, bbsURL, boardURL, fields, opts, nt, eph, meta, false)
	if err != nil {
		return nil, err
	}
	result = s.resolveNewThreadResult(ctx, nt, result, eph.jar)
	applySubmittedMeta(result, meta)
	return result, nil
}

// resolveNewThreadResult は、新規スレ立ての成功結果で新しいスレの
// URL がまだ板 URL のままなら、subject.txt でタイトル一致の
// 最新スレを探して埋める (WishList 16)。見つからなければ
// 立てたはずなのに場所が分からない旨のエラーにする — 黙って
// 重複投稿するより、板の一覧で確認してもらう方がよいため。
func (s *Service) resolveNewThreadResult(ctx context.Context, nt *newThreadInfo, result *Result, jar http.CookieJar) *Result {
	if result.Kind != KindSuccess || result.ThreadURL != nt.boardURL {
		return result
	}
	if resolved, err := s.resolveNewThreadSubject(ctx, jar, nt); err == nil {
		result.ThreadURL = resolved
		result.Subject = nt.subject
		return result
	} else {
		return &Result{Kind: KindError, ThreadURL: nt.boardURL, Message: "スレは立てたはずやのに、新しいスレの場所が分からへんかったわ。板の一覧でタイトルを確認してや", Detail: err.Error()}
	}
}

func (s *Service) fetchNewThreadForm(ctx context.Context, jar http.CookieJar, boardURL, subject, name, mail, message string) (string, []formField, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	raw, err := s.getBoundedPageWithJar(ctx, jar, boardURL, "board page")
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
// 取れなかったとき、subject.txt でタイトル一致の最新スレを
// 探す。キーは unix タイムスタンプのため、最大のキーが
// 一番新しいスレ。
func (s *Service) resolveNewThreadSubject(ctx context.Context, jar http.CookieJar, nt *newThreadInfo) (string, error) {
	loc, ok := dat.ParseBoardURL(nt.boardURL)
	if !ok {
		return "", fmt.Errorf("cannot derive board from %q", nt.boardURL)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	raw, err := s.getBoundedPageWithJar(ctx, jar, loc.SubjectURL(), "subject.txt")
	if err != nil {
		return "", err
	}
	// 5ch は送信時に SJIS 変換（〜→～、非対応文字→&#...;）と前後空白の正規化を
	// 行うため、比較側も同じラウンドトリップ正規化で照合する。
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
