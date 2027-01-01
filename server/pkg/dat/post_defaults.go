package dat

import (
	"fmt"
	neturl "net/url"
	"strings"
)

// BoardIdentityInfo は投稿デフォルト等の板単位設定で使う正規化板キーと表示情報。
type BoardIdentityInfo struct {
	Key      string
	Label    string
	BoardURL string
}

// ParseShitarabaBoardURL はしたらばの板トップ URL 等からカテゴリと板 ID を抽出する。
func ParseShitarabaBoardURL(rawURL string) (ShitarabaLocation, bool) {
	parsed, err := neturl.Parse(strings.TrimSpace(rawURL))
	if err != nil || !isValidHTTPURL(parsed) || parsed.RawQuery != "" || parsed.Fragment != "" {
		return ShitarabaLocation{}, false
	}
	if !strings.EqualFold(parsed.Hostname(), ShitarabaHost) {
		return ShitarabaLocation{}, false
	}
	trimmed := strings.Trim(parsed.Path, "/")
	if trimmed == "" {
		return ShitarabaLocation{}, false
	}
	parts := strings.Split(trimmed, "/")
	var category, board string
	switch len(parts) {
	case 2:
		category, board = parts[0], parts[1]
	case 3:
		if parts[2] != "subject.txt" && parts[2] != "index.html" {
			return ShitarabaLocation{}, false
		}
		category, board = parts[0], parts[1]
	case 4:
		if parts[0] != "bbs" || parts[1] != "subject.cgi" {
			return ShitarabaLocation{}, false
		}
		category, board = parts[2], parts[3]
	default:
		return ShitarabaLocation{}, false
	}
	if !isValidSegment(category) || !isAllDigits(board) {
		return ShitarabaLocation{}, false
	}
	return ShitarabaLocation{
		Scheme:   parsed.Scheme,
		Host:     strings.ToLower(parsed.Host),
		Category: category,
		Board:    board,
	}, true
}

// ResolveBoardIdentity は板トップ URL またはスレ URL から正規化板キー・表示ラベル・板 URL を返す。
// 5ch 本家ネットワーク（5ch.net / 5ch.io / 2ch.net）と BBSPINK（bbspink.com）は同名板衝突を防ぐため分離する。
func ResolveBoardIdentity(rawURL string) (BoardIdentityInfo, bool) {
	if sloc, ok := ParseShitarabaURL(rawURL); ok {
		host := strings.ToLower(sloc.Host)
		return BoardIdentityInfo{
			Key:      "jbbs:" + host + "/" + sloc.Category + "/" + sloc.Board,
			Label:    sloc.Category + "/" + sloc.Board + " (" + host + ")",
			BoardURL: fmt.Sprintf("%s://%s/%s/%s/", sloc.Scheme, host, sloc.Category, sloc.Board),
		}, true
	}
	if sloc, ok := ParseShitarabaBoardURL(rawURL); ok {
		host := strings.ToLower(sloc.Host)
		return BoardIdentityInfo{
			Key:      "jbbs:" + host + "/" + sloc.Category + "/" + sloc.Board,
			Label:    sloc.Category + "/" + sloc.Board + " (" + host + ")",
			BoardURL: fmt.Sprintf("%s://%s/%s/%s/", sloc.Scheme, host, sloc.Category, sloc.Board),
		}, true
	}
	if IsShitarabaHost(rawURL) {
		return BoardIdentityInfo{}, false
	}

	loc, ok := ParseThreadURL(rawURL)
	if !ok {
		loc, ok = ParseBoardURL(rawURL)
		if !ok {
			return BoardIdentityInfo{}, false
		}
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(loc.Host), "."))
	fam := hostFamily(host)
	var key string
	switch fam {
	case "5ch":
		key = "5ch:" + loc.Board
	case "bbspink.com":
		key = "bbspink:" + loc.Board
	default:
		key = "bbs:" + host + "/" + loc.Board
	}
	loc.Host = host
	return BoardIdentityInfo{
		Key:      key,
		Label:    loc.Board + " (" + host + ")",
		BoardURL: loc.BoardURL(),
	}, true
}

// CanonicalBoardIdentity は板トップ URL またはスレ URL に対応する正規化板キーを返す。
func CanonicalBoardIdentity(rawURL string) string {
	info, ok := ResolveBoardIdentity(rawURL)
	if !ok {
		return ""
	}
	return info.Key
}

// ResolveThreadIdentity は有効なスレ URL（5ch 系・互換板・したらば）から正規化スレキーを返す。
// 既存の CanonicalThreadIdentity と一致するキーを返すため、完全削除時の連動掃除と整合する。
func ResolveThreadIdentity(rawURL string) (string, bool) {
	if IsShitarabaURL(rawURL) {
		return CanonicalThreadIdentity(rawURL), true
	}
	if IsShitarabaHost(rawURL) {
		return "", false
	}
	if _, ok := ParseThreadURL(rawURL); !ok {
		return "", false
	}
	return CanonicalThreadIdentity(rawURL), true
}
