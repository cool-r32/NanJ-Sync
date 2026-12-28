package dat

import (
	"html"
	"regexp"
	"strings"
)

// ヘッダの構造化（計画の H4）と投稿者の抽出（WishList 03）。
//
// DAT のレスの3番目のフィールドは合体ヘッダである：日付と時刻、
// その後に投稿者の識別子 —「ID:xxx」トークンか、表示する板では
// 代わりにワッチョイコード — が付き、板によってはさらに別の
// トークン（BE ポイント値やホスト）も付く。このフィールドは
// そのまま保存されてそのまま表示される（Post.Date）が、抽出には
// 識別子だけが要るため、SplitHeader が保存形式には手を付けずに
// 識別子だけ取り出す。

// HeaderParts はレスのヘッダ（Post.Date）を抽出用に分解したもの：
// 識別子トークン単体と、そのトークンを取り除いた残りのフィールド。
type HeaderParts struct {
	Main    string // ID / watchoi トークンを除いたフィールド。空白は正規化済み
	ID      string // "ID:" の後の値。レスに無ければ ""
	Watchoi string // ワッチョイコード。レスに無ければ ""
}

var (
	// ID トークン：" ID:AbCdEf12" — 値は次の空白まで続く。
	// ID の中に空白は入らない。
	headerIDPattern = regexp.MustCompile(`(?:^|\s)ID:(\S+)`)
	// ワッチョイトークン：" ﾜｯﾁｮｲW ab12-cd34"（半角、DAT の
	// 形式）または " ワッチョイW …"（全角）。W サフィックスは
	// マーカーの一部であって、コードの一部ではない。
	headerWatchoiPattern = regexp.MustCompile(`(?:^|\s)(?:ﾜｯﾁｮｲ|ワッチョイ)[WＷ]?\s+([0-9A-Za-z\-/+]+)`)
)

// SplitHeader はレスの日付/ID フィールドを分解する。識別子以外の
// トークン（日付そのもの、BE 値、ホスト）は順番どおり Main に残る。
func SplitHeader(date string) HeaderParts {
	parts := HeaderParts{Main: date}
	rest := date
	if m := headerIDPattern.FindStringSubmatchIndex(rest); m != nil {
		parts.ID = rest[m[2]:m[3]]
		rest = rest[:m[0]] + rest[m[1]:]
	}
	if m := headerWatchoiPattern.FindStringSubmatchIndex(rest); m != nil {
		parts.Watchoi = rest[m[2]:m[3]]
		rest = rest[:m[0]] + rest[m[1]:]
	}
	parts.Main = strings.Join(strings.Fields(rest), " ")
	return parts
}

// SplitNameField は名前フィールドを名前部分とトリップ部分
// （◆…）に分ける (WishList 11)。名前・トリップ・ID・
// ワッチョイは個別クリック・個別抽出のため、名前とトリップは
// 別項目として扱う：途中からコテハンを付ける投稿者がいる
// ため、名前クリックは名前のみ、トリップクリックはトリップの
// みで抽出する。分割はタグの外にある最後の ◆ で行う
// （トリップは名前の末尾に付く）。トリップが無い、
// ◆ の後ろが空、のときは tripRaw は "" で、フィールド
// 全体が名前部分となる。どんぐり装飾（[Lv.1][新][苗] 等）は
// 剥がさない (2026-12-12 運用者判断) — レベルが変わったら名前
// 抽出が分裂するのは許容する。
func SplitNameField(name string) (nameRaw, tripRaw string) {
	idx := -1
	for i := 0; i < len(name); {
		switch {
		case name[i] == '<':
			// タグの中の ◆ はトリップではない。タグごと飛ばす。
			end := strings.IndexByte(name[i:], '>')
			if end < 0 {
				i = len(name)
			} else {
				i += end + 1
			}
		case strings.HasPrefix(name[i:], "◆"):
			idx = i
			i += len("◆")
		default:
			i++
		}
	}
	if idx < 0 || strings.TrimSpace(plainNameText(name[idx+len("◆"):])) == "" {
		return name, ""
	}
	return name[:idx], name[idx:]
}

// plainNameText は名前フィールド（またはその断片）をプレーン
// テキストに落とす：BBS の装飾マークアップ（RenderName
// が通すホワイトリスト入りの <b>/<span> バッジ）は剥がし、
// エンティティはアンエスケープし、両端はトリムする。
func plainNameText(raw string) string {
	return strings.TrimSpace(html.UnescapeString(htmlTagPattern.ReplaceAllString(raw, "")))
}

// NameKey は名前フィルタがマッチさせる同一性キー：名前
// フィールドの名前部分だけをプレーンテキストに落としたもの
// (WishList 11)。トリップは含まない — トリップ付きと
// 付いていない同名レスは、名前抽出では同じ人に数える。
func NameKey(name string) string {
	nameRaw, _ := SplitNameField(name)
	return plainNameText(nameRaw)
}

// TripKey はトリップフィルタがマッチさせる同一性キー：
// ◆ から始まるトリップ部分をプレーンテキストに落としたもの
// (WishList 11)。トリップが無いレスは ""。
func TripKey(name string) string {
	_, tripRaw := SplitNameField(name)
	if tripRaw == "" {
		return ""
	}
	return plainNameText(tripRaw)
}
