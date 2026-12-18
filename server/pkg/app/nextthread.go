package app

import (
	"context"
	"log"
	"regexp"
	"strconv"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
)

// 次スレ (WishList 17) の下書きや。元スレのタイトルを 1 つ進めて、
// >>1 をコピーして、末尾に元スレのタイトルと URL を付けるで
// (ChMate と同じ形)。フォームは編集できるままや。

// nextTitleMarkerRe はタイトル中の番号マーカーや: Part/その/第/
// vol/スレ + 数字。マーカーの直後の数字だけが対象で、数字の
// 前にある文字は見へんのや。
var nextTitleMarkerRe = regexp.MustCompile(`(?i:part|vol\.?|その|第|スレ)[ 　]*([0-9０-９]+)`)

// nextTitleTrailingRe は末尾の裸の数字や (マーカーが無いときの
// 対象)。末尾の空白は許すで。
var nextTitleTrailingRe = regexp.MustCompile(`([0-9０-９]+)[ 　]*$`)

// nextThreadTitle はタイトル中のいちばん後ろの番号を 1 つ進める
// やつや。マーカー付きの数字か末尾の裸の数字のうち、後ろにある
// 方の数字を進めるで。全角数字もそのまま全角で進める。番号が
// 無かったら " Part2" を付けるで。
func nextThreadTitle(title string) string {
	bestStart, bestEnd := -1, -1
	for _, m := range nextTitleMarkerRe.FindAllStringSubmatchIndex(title, -1) {
		ds, de := m[2], m[3]
		if ds >= bestStart {
			bestStart, bestEnd = ds, de
		}
	}
	if m := nextTitleTrailingRe.FindStringSubmatchIndex(title); m != nil {
		ds, de := m[2], m[3]
		if ds >= bestStart {
			bestStart, bestEnd = ds, de
		}
	}
	if bestStart < 0 {
		return title + " Part2"
	}
	return title[:bestStart] + incrementDigits(title[bestStart:bestEnd]) + title[bestEnd:]
}

// incrementDigits は数字だけの文字列を 1 つ進めるやつや。半角は
// 半角のまま、全角は全角のままや ("９" → "１０" みたいにな)。
func incrementDigits(s string) string {
	wide := false
	n := 0
	for _, r := range s {
		d := r
		if d >= '０' && d <= '９' {
			wide = true
			d = d - '０' + '0'
		}
		n = n*10 + int(d-'0')
	}
	n++
	out := strconv.Itoa(n)
	if !wide {
		return out
	}
	var b strings.Builder
	for _, r := range out {
		b.WriteRune(r - '0' + '０')
	}
	return b.String()
}

// nextThreadPrefill は次スレ用の下書き (タイトル・本文・注意) を
// 作るやつや。元スレがお気に入りに無かったら下書きは作らへん
// (フォームは普通に開く)。>>1 が取れへんかったらタイトルだけ
// 入れて、そのことを notice で返すで。
func (s *Server) nextThreadPrefill(ctx context.Context, username, threadURL string) (subject, message, notice string) {
	record, found, err := s.store.GetThread(ctx, username, threadURL)
	if err != nil {
		log.Printf("次スレの下書き作れんかったわ %s: %v", threadURL, err)
		return "", "", "元のスレが取れへんかったわ。下書きは入れへんかったで"
	}
	if !found {
		return "", "", "元のスレがお気に入りにあらへんから、下書きは入れへんかったで"
	}
	subject = nextThreadTitle(record.Title)
	if s.dat == nil {
		return subject, "", ">>1 が取れへんかったわ。タイトルだけ入れとるで"
	}
	// >>1 は変わらへんから、保存しとる dat があればそれでええ。
	// 無かったら普通の Fetch に落とすで (viewer の OFF 時と同じ
	// 扱いや。開いたときの新着チェック設定とは関係あらへん —
	// 差分を取りに行くんやなく、>>1 だけ要るんやからな)。
	var result *dat.Result
	if cached, found, ferr := s.dat.FetchCached(ctx, threadURL); ferr == nil && found {
		result = cached
	}
	if result == nil {
		var ferr error
		result, ferr = s.dat.Fetch(ctx, threadURL)
		if ferr != nil {
			log.Printf("次スレの >>1 取れんかったわ %s: %v", threadURL, ferr)
			return subject, "", ">>1 が取れへんかったわ。タイトルだけ入れとるで"
		}
	}
	first := firstPost(result.Thread)
	if first == nil {
		return subject, "", ">>1 が取れへんかったわ。タイトルだけ入れとるで"
	}
	// >>1 のコピー (dat の <br> を改行に、実体参照を戻す)、
	// 空行、元スレのタイトル、元スレの URL — ChMate と同じ並びや。
	message = dat.PlainBodyText(first.Body) + "\n\n" + record.Title + "\n" + threadURL
	return subject, message, ""
}

// firstPost はスレの >>1 を返すやつや。番号 1 のレスを探して、
// 無かったら先頭のレスを返すで。
func firstPost(th *dat.Thread) *dat.Post {
	if th == nil {
		return nil
	}
	for i := range th.Posts {
		if th.Posts[i].Number == 1 {
			return &th.Posts[i]
		}
	}
	if len(th.Posts) > 0 {
		return &th.Posts[0]
	}
	return nil
}
