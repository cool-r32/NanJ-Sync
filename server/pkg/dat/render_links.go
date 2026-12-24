package dat

import (
	"html"
	"net/url"
	"strconv"
	"strings"
)

// readcgiPostNumber は read.cgi リンクが特定のレス番号を指しとるときだけ
// そのレス番号を返すんや。スレッド自体を指す URL (read.cgi/board/key/) の
// スレキーをレス番号と誤認せんよう、board/key の後ろのセグメントだけを見るで。
func readcgiPostNumber(href string) (string, int, bool) {
	if !strings.Contains(href, "read.cgi") {
		return "", 0, false
	}
	path := href
	if u, err := url.Parse(href); err == nil {
		path = u.Path
	}
	segments, idx, ok := readcgiSegments(path)
	if !ok {
		return "", 0, false
	}
	postIdx := idx + 3
	if idx >= 1 && segments[idx-1] == "bbs" {
		postIdx = idx + 4
	}
	if postIdx >= len(segments) {
		return "", 0, false
	}
	rawNum := segments[postIdx]
	if !isAllDigits(rawNum) {
		return "", 0, false
	}
	n, err := strconv.Atoi(rawNum)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return rawNum, n, true
}

func isAllowedInternalBoard(host, board string, opts RenderOptions) bool {
	if Is5chHost(host) {
		return true
	}
	if len(opts.AllowedBoards) > 0 && opts.AllowedBoards[BoardKey(host, board)] {
		return true
	}
	return false
}

func isSameThreadLocation(target, current Location) bool {
	if current.Key == "" || target.Board != current.Board || target.Key != current.Key {
		return false
	}
	if strings.EqualFold(target.Host, current.Host) {
		return true
	}
	return Is5chHost(target.Host) && Is5chHost(current.Host)
}

func isSameShitarabaLocation(target, current ShitarabaLocation) bool {
	return current.Key != "" &&
		strings.EqualFold(target.Host, current.Host) &&
		target.Category == current.Category &&
		target.Board == current.Board &&
		target.Key == current.Key
}

func resolveInternalAbsoluteURL(rawHref string, opts RenderOptions) (string, bool) {
	if !opts.InternalLinks {
		return "", false
	}
	// したらばは板 URL の形式が異なるため内部リンク化の対象外や。
	// ただし自スレの特定レスを指す read.cgi リンクだけはスレ内ジャンプにするで。
	if IsShitarabaHost(rawHref) {
		if sloc, ok := ParseShitarabaURL(rawHref); ok && isSameShitarabaLocation(sloc, opts.CurrentShitaraba) {
			if numStr, _, hasNum := readcgiPostNumber(rawHref); hasNum {
				return "#res" + numStr, true
			}
		}
		return "", false
	}
	if loc, ok := ParseThreadURL(rawHref); ok {
		if !isAllowedInternalBoard(loc.Host, loc.Board, opts) {
			return "", false
		}
		numStr, _, hasNum := readcgiPostNumber(rawHref)
		canonURL, okCanon := ThreadURL(rawHref, loc.Key)
		if !okCanon {
			canonURL = loc.ThreadURL(loc.Key)
		}
		if isSameThreadLocation(loc, opts.CurrentThread) {
			if hasNum {
				return "#res" + numStr, true
			}
			return buildInternalThreadHref(canonURL, "", opts) + "#top", true
		}
		return buildInternalThreadHref(canonURL, numStr, opts), true
	}
	if loc, ok := ParseBoardURL(rawHref); ok {
		if !isAllowedInternalBoard(loc.Host, loc.Board, opts) {
			return "", false
		}
		return "/board?boardurl=" + url.QueryEscape(loc.BoardURL()), true
	}
	return "", false
}

func resolveRelativeReadcgi(href string, opts RenderOptions) (string, bool) {
	numStr, _, hasNum := readcgiPostNumber(href)
	if !hasNum {
		return "", false
	}
	if !opts.InternalLinks {
		return "#res" + numStr, true
	}
	pathStr := href
	if u, err := url.Parse(href); err == nil {
		pathStr = u.Path
	}
	segments, idx, ok := readcgiSegments(pathStr)
	if !ok {
		return "", false
	}
	if idx >= 1 && segments[idx-1] == "bbs" && idx+3 < len(segments) {
		cat, board, key := segments[idx+1], segments[idx+2], segments[idx+3]
		if opts.CurrentThread.Key != "" {
			return "", false
		}
		if opts.CurrentShitaraba.Key == "" ||
			(opts.CurrentShitaraba.Category == cat && opts.CurrentShitaraba.Board == board && opts.CurrentShitaraba.Key == key) {
			return "#res" + numStr, true
		}
		return "", false
	}
	board, key := segments[idx+1], segments[idx+2]
	if !isValidSegment(board) || !isValidSegment(key) {
		return "", false
	}
	if opts.CurrentThread.Key == "" {
		return "#res" + numStr, true
	}
	if opts.CurrentThread.Board == board && opts.CurrentThread.Key == key {
		return "#res" + numStr, true
	}
	if opts.CurrentThread.Scheme != "" && opts.CurrentThread.Host != "" &&
		isAllowedInternalBoard(opts.CurrentThread.Host, board, opts) {
		other := Location{
			Scheme: opts.CurrentThread.Scheme,
			Host:   opts.CurrentThread.Host,
			Board:  board,
			Key:    key,
		}
		return buildInternalThreadHref(other.ThreadURL(key), numStr, opts), true
	}
	return "", false
}

func buildInternalThreadHref(canonURL, postNum string, opts RenderOptions) string {
	target := "/thread?url=" + url.QueryEscape(canonURL)
	if opts.SignThreadLink != nil {
		if sig := strings.TrimSpace(opts.SignThreadLink(canonURL)); sig != "" {
			target += "&sig=" + url.QueryEscape(sig)
		}
	}
	if postNum != "" {
		target += "#res" + postNum
	}
	return target
}

func renderAnchor(href, inner string, opts RenderOptions) string {
	href = html.UnescapeString(strings.TrimSpace(href))
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		if opts.InternalLinks {
			if internalHref, ok := resolveInternalAbsoluteURL(href, opts); ok {
				return `<a href="` + html.EscapeString(internalHref) + `">` + html.EscapeString(html.UnescapeString(inner)) + `</a>`
			}
		} else if numStr, _, ok := readcgiPostNumber(href); ok {
			return `<a href="#res` + numStr + `">` + html.EscapeString(html.UnescapeString(inner)) + `</a>`
		}
		// 入れ子 <a> を防ぐため内側テキストはプレーンエスケープにし、
		// サムネイルは外側リンクの直後に1つだけ出すで (WishList 13)。
		link := `<a href="` + html.EscapeString(href) + `" rel="noopener noreferrer" target="_blank">` + html.EscapeString(html.UnescapeString(inner)) + `</a>`
		if opts.Thumbs && IsImageURL(href) {
			link += thumbHTML(href, opts.Mosaic)
		}
		return link
	}
	if internalHref, ok := resolveRelativeReadcgi(href, opts); ok {
		return `<a href="` + html.EscapeString(internalHref) + `">` + html.EscapeString(html.UnescapeString(inner)) + `</a>`
	}
	return renderText(inner, opts)
}
