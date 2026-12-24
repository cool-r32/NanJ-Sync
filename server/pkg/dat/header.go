package dat

import (
	"html"
	"regexp"
	"strings"
)

// ヘッダの構造化（計画の H4）と投稿者の抽出（WishList 03）や。
//
// DAT のレスの3番目のフィールドは合体ヘッダや：日付と時刻、
// その後に投稿者の識別子 —「ID:xxx」トークンか、表示する板では
// 代わりにワッちょいコード — が付いて、板によってはさらに別の
// トークン（BE ポイント値やホスト）も付くんや。このフィールドは
// そのまま保存されてそのまま表示される（Post.Date）けど、抽出には
// 識別子だけが要るから、SplitHeader が保存形式には手ぇ付けずに
// 識別子だけ引っこ抜くんやで。

// HeaderParts はレスのヘッダ（Post.Date）を抽出用にバラしたやつや：
// 識別子トークン単体と、そのトークンを取り除いた残りのフィールドやで。
type HeaderParts struct {
	Main    string // ID / watchoi トークンを除いたフィールドや。空白は正規化済みやで
	ID      string // "ID:" の後の値や。レスに無かったら "" や
	Watchoi string // ワッちょいコードや。レスに無かったら "" や
}

var (
	// ID トークンや：" ID:AbCdEf12" — 値は次の空白まで続くで。
	// ID の中に空白は入らへん。
	headerIDPattern = regexp.MustCompile(`(?:^|\s)ID:(\S+)`)
	// ワッチョイトークンや：" ﾜｯﾁｮｲW ab12-cd34"（半角、DAT の
	// 形式）か " ワッチョイW …"（全角）やで。W サフィックスは
	// マーカーの一部であって、コードの一部やあらへん。
	headerWatchoiPattern = regexp.MustCompile(`(?:^|\s)(?:ﾜｯﾁｮｲ|ワッチョイ)[WＷ]?\s+([0-9A-Za-z\-/+]+)`)
)

// SplitHeader はレスの日付/ID フィールドをバラすやつや。識別子以外の
// トークン（日付そのもの、BE 値、ホスト）は順番どおり Main に残るで。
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
// （◆…）に分けるやつや (WishList 11)。名前・トリップ・ID・
// ワッちょいは個別クリック・個別抽出やから、名前とトリップは
// 別項目として扱うんや：途中からコテハンを付ける投稿者がおる
// から、名前クリックは名前のみ、トリップクリックはトリップの
// みで抽出するで。分割はタグの外にある最後の ◆ で行う
// （トリップは名前の末尾に付くもんや）。トリップが無い、
// ◆ の後ろが空っぽ、のときは tripRaw は "" で、フィールド
// 全体が名前部分や。どんぐり装飾（[Lv.1][新][苗] 等）は
// 剥がさへん (2026-12-12 運用者判断) — レベルが変わったら名前
// 抽出が分裂するのは許容するんや。
func SplitNameField(name string) (nameRaw, tripRaw string) {
	idx := -1
	for i := 0; i < len(name); {
		switch {
		case name[i] == '<':
			// タグの中の ◆ はトリップやあらへん。タグごと飛ばすで。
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

// plainNameText は名前フィールド（かその断片）をプレーン
// テキストに落とすやつや：BBS の装飾マークアップ（RenderName
// が通すホワイトリスト入りの <b>/<span> バッジ）は剥がして、
// エンティティはアンエスケープして、両端はトリムするで。
func plainNameText(raw string) string {
	return strings.TrimSpace(html.UnescapeString(htmlTagPattern.ReplaceAllString(raw, "")))
}

// NameKey は名前フィルタがマッチさせる同一性キーや：名前
// フィールドの名前部分だけをプレーンテキストに落としたやつ
// やで (WishList 11)。トリップは含まへん — トリップ付きと
// 付いてへん同名レスは、名前抽出では同じ人に数えるんや。
func NameKey(name string) string {
	nameRaw, _ := SplitNameField(name)
	return plainNameText(nameRaw)
}

// TripKey はトリップフィルタがマッチさせる同一性キーや：
// ◆ から始まるトリップ部分をプレーンテキストに落としたやつ
// やで (WishList 11)。トリップが無いレスは "" や。
func TripKey(name string) string {
	_, tripRaw := SplitNameField(name)
	if tripRaw == "" {
		return ""
	}
	return plainNameText(tripRaw)
}
