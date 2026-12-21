package dat

import (
	"fmt"
	neturl "net/url"
	"strings"
)

func isValidHTTPURL(u *neturl.URL) bool {
	if u == nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func isValidSegment(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func hasUnsafePathSegment(segments []string) bool {
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "?#\\ \t\r\n") {
			return true
		}
	}
	return false
}

// Location は 5ch スレを特定するやつや：そのスレがおる板と、
// スレキー（read.cgi URL の中にある数値 id）やで。
type Location struct {
	Scheme string
	Host   string
	Board  string
	Key    string
}

// ParseThreadURL は read.cgi スレ URL、たとえば
// "https://egg.5ch.io/test/read.cgi/software/1740123456/"
// みたいなやつから板とスレキーを取り出すやつや。
// read.cgi の形をしとらん URL では ok は false やで；そういうやつからは
// DAT URL を導き出せへん。
func ParseThreadURL(threadURL string) (Location, bool) {
	parsed, err := neturl.Parse(strings.TrimSpace(threadURL))
	if err != nil || !isValidHTTPURL(parsed) {
		return Location{}, false
	}
	segments, idx, ok := readcgiSegments(parsed.Path)
	if !ok {
		return Location{}, false
	}
	board := segments[idx+1]
	key := segments[idx+2]
	if !isValidSegment(board) || !isValidSegment(key) {
		return Location{}, false
	}
	return Location{Scheme: parsed.Scheme, Host: parsed.Host, Board: board, Key: key}, true
}

// readcgiSegments は URL パスを分割して "read.cgi" セグメントを
// 探すやつや。その後に板とキーが少なくともある read.cgi セグメントが
// パスに無かったら ok は false やで。パスを検索する（固定位置を
// 決め打ちせん）おかげで、パースはプレフィックス（"/test" とか）に
// 依存せんのや。
func readcgiSegments(path string) (segments []string, idx int, ok bool) {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil, 0, false
	}
	segments = strings.Split(trimmed, "/")
	for i, segment := range segments {
		if segment != "read.cgi" {
			continue
		}
		if i+2 >= len(segments) {
			return nil, 0, false
		}
		return segments, i, true
	}
	return nil, 0, false
}

// ThreadURL は sourceThreadURL と同じ板にある、指定キーのスレの
// 正規 read.cgi URL を組み立てるやつや。ソースのスキーム、ホスト、
// パスプレフィックス（"/test" とか）は保持するで：ChMate みたいな
// クライアント自身が使う URL 形式や、末尾のスラッシュ込みや。
// sourceThreadURL が read.cgi の形をしとらんかったら ok は false やで。
func ThreadURL(sourceThreadURL, key string) (string, bool) {
	key = strings.TrimSpace(key)
	if !isValidSegment(key) {
		return "", false
	}
	parsed, err := neturl.Parse(strings.TrimSpace(sourceThreadURL))
	if err != nil || !isValidHTTPURL(parsed) {
		return "", false
	}
	segments, idx, ok := readcgiSegments(parsed.Path)
	if !ok || !isValidSegment(segments[idx+1]) || hasUnsafePathSegment(segments[:idx]) {
		return "", false
	}
	// 板までを全部保持して、その後に新しいキーを付けるで — ソース URL が
	// 自分のキーの後に付けてたもん（"/l50" 表示サフィックスとかレス範囲）は
	// 正規形式の一部やあらへん。
	segments = append(append([]string{}, segments[:idx+2]...), key)
	return fmt.Sprintf("%s://%s/%s/", parsed.Scheme, parsed.Host, strings.Join(segments, "/")), true
}

// BBSCGIURL はスレ URL に対する板の書き込みエンドポイントや：
// read.cgi パスプレフィックスのスクリプト名を差し替えたやつやで、たとえば
// "https://egg.5ch.io/test/read.cgi/software/1740123456/" →
// "https://egg.5ch.io/test/bbs.cgi" みたいにな。
// read.cgi の形をしとらん URL では ok は false やで。
func BBSCGIURL(threadURL string) (string, bool) {
	parsed, err := neturl.Parse(strings.TrimSpace(threadURL))
	if err != nil || !isValidHTTPURL(parsed) {
		return "", false
	}
	segments, idx, ok := readcgiSegments(parsed.Path)
	if !ok || !isValidSegment(segments[idx+1]) || !isValidSegment(segments[idx+2]) || hasUnsafePathSegment(segments[:idx]) {
		return "", false
	}
	parts := append(append([]string{}, segments[:idx]...), "bbs.cgi")
	return fmt.Sprintf("%s://%s/%s", parsed.Scheme, parsed.Host, strings.Join(parts, "/")), true
}

// ThreadURL はこの location の板にある、指定キーのスレの正規
// read.cgi URL を組み立てるやつや。両方の 5ch ネットワークが使う
// 標準形式やで：
// "{scheme}://{host}/test/read.cgi/{board}/{key}/"。
// これは、その板のスレ URL やのうて裸の板 location を持っとる
// 呼び出し側のためにあるんや — メニューブラウザ（WishList 05）やな、
// その板は BBS メニューの板トップ URL から来てて、自分自身の
// read.cgi プレフィックスを持っとらんのや；"/test" はこれらの
// ネットワークの全板が read.cgi を配信するプレフィックスやで。
func (l Location) ThreadURL(key string) string {
	return fmt.Sprintf("%s://%s/test/read.cgi/%s/%s/", l.Scheme, l.Host, l.Board, key)
}

// DatURL はそのスレの現行 DAT ファイルや：
// "https://{host}/{board}/dat/{key}.dat".
func (l Location) DatURL() string {
	return fmt.Sprintf("%s://%s/%s/dat/%s.dat", l.Scheme, l.Host, l.Board, l.Key)
}

// BoardURL は板のトップページや："https://{host}/{board}/"。
// BBS メニューで板の場所が分からんとき、板移転の解決がこれを
// 参照するんや（bbsmenu.go を見てや）。
func (l Location) BoardURL() string {
	return fmt.Sprintf("%s://%s/%s/", l.Scheme, l.Host, l.Board)
}

// SubjectURL は板のスレ一覧や：
// "https://{host}/{board}/subject.txt".
func (l Location) SubjectURL() string {
	return fmt.Sprintf("%s://%s/%s/subject.txt", l.Scheme, l.Host, l.Board)
}

// OysterURL はアーカイブ（DAT落ち）側の場所や：
// "https://{host}/{board}/oyster/{キーの先頭4文字}/{key}.dat".
func (l Location) OysterURL() string {
	prefix := l.Key
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	return fmt.Sprintf("%s://%s/%s/oyster/%s/%s.dat", l.Scheme, l.Host, l.Board, prefix, l.Key)
}
