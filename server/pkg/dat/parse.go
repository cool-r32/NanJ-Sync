package dat

import (
	"bytes"
	"html"
	"strings"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

// Post はスレのレス1件。Number は1始まりのレス番号、
// つまり DAT の行番号である。
type Post struct {
	Number int
	Name   string
	Mail   string
	Date   string // 日付 + ID フィールド。そのまま保持する
	Body   string // 生の本文テキスト。<br> や <a> のマークアップを含むことがある
}

// Thread はパース済みの DAT ファイル。
type Thread struct {
	Title string
	Posts []Post
}

// LastPostNumber はレス番号単位でのスレの総数：最後のレスの
// 番号。5ch の DAT ではこれは常に len(Posts) と一致する。
// DAT は削除されたレスにもプレースホルダ行を残すためである。一方、
// 生形式が削除レスの行を丸ごと落とす板（したらば の rawmode）では、
// 生き残ったレスは板自身の番号を持ち続けるため、行数ではなく
// 最後の番号こそが、板の subject.txt の件数やクライアントが
// 同期する Count/Read の単位と一致する総数になる。空のスレでは 0。
func (t *Thread) LastPostNumber() int {
	last := 0
	for _, post := range t.Posts {
		if post.Number > last {
			last = post.Number
		}
	}
	return last
}

// DecodeSJIS は Shift_JIS（MS932）バイト列を UTF-8 テキストに変換する。
// おかしなシーケンスは失敗にせず U+FFFD に置き換える：実際の DAT
// ファイルには厳密な JIS X 0208 の外にある機種依存文字が入っているためである。
func DecodeSJIS(raw []byte) string {
	decoded, _, err := transform.String(japanese.ShiftJIS.NewDecoder(), string(raw))
	if err != nil {
		// x/text の Shift_JIS デコーダは実際には失敗しない
		// （U+FFFD に置き換えるため）が、ここでは絶対にエラーを
		// 伝播させてはならない：生バイト列をそのまま解釈してフォールバックする。
		return string(raw)
	}
	return decoded
}

// DecodeEUCJP は EUC-JP バイト列を UTF-8 テキストに変換する。
// DecodeSJIS と同じ「絶対に失敗しない」契約である。これは したらば
// （JBBS）エンドポイントのためにある：rawmode.cgi と subject.txt は
// EUC-JP で配信されている。5ch の全ファイルが使う Shift_JIS ではない。
// そのため したらば のパーサは DecodeSJIS を通してはならない —
// ASCII のフィールド区切りはその取り違えでも生き残るが、
// 日本語テキストは全部文字化けしてしまう。
func DecodeEUCJP(raw []byte) string {
	decoded, _, err := transform.String(japanese.EUCJP.NewDecoder(), string(raw))
	if err != nil {
		return string(raw)
	}
	return decoded
}

// Parse は生の DAT ファイル（Shift_JIS バイト列）を Thread にデコードする。
//
// DAT の形式：1行に1レス、フィールドは "<>" 区切り：
//
//	名前<>メール欄<>日付 ID:xxx<>本文<>スレタイ (タイトルフィールド、1行目だけ)
func Parse(raw []byte) *Thread {
	text := DecodeSJIS(raw)
	thread := &Thread{}
	number := 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		number++
		post := Post{Number: number}
		parts := strings.Split(line, "<>")
		if len(parts) > 0 {
			post.Name = parts[0]
		}
		if len(parts) > 1 {
			post.Mail = parts[1]
		}
		if len(parts) > 2 {
			post.Date = parts[2]
		}
		if len(parts) > 3 {
			rest := parts[3:]
			if len(rest) > 1 {
				last := rest[len(rest)-1]
				switch {
				case number == 1:
					// 1行目：最後のフィールドがスレタイ。
					// subject.txt と同じく HTML エンティティを
					// 含むため、ここで1回だけ戻す。
					thread.Title = html.UnescapeString(last)
					rest = rest[:len(rest)-1]
				case last == "":
					// 末尾の正規の "<>"：空のタイトルスロットで、
					// 本文の一部ではない。
					rest = rest[:len(rest)-1]
				}
			}
			post.Body = strings.Join(rest, "<>")
		}
		thread.Posts = append(thread.Posts, post)
	}
	return thread
}

// CountPosts は生の DAT ファイルを全部デコードせずレス数を返す。
// DAT の行は改行終端で、Shift_JIS はマルチバイトシーケンスの中で 0x0A を
// 使わないため、改行バイトを数える（末尾の未終端行も足す）だけで正確である。
func CountPosts(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	count := 0
	for _, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) > 0 {
			count++
		}
	}
	return count
}
