package dat

import (
	"fmt"
	"html"
	neturl "net/url"
	"strconv"
	"strings"
)

// したらば (JBBS) 対応。
//
// したらばは 5ch とは別のネットワークで、独自の URL 文法を
// 持っている：
//
//	thread: https://jbbs.shitaraba.net/bbs/read.cgi/<category>/<board id>/<key>/
//	raw:    https://jbbs.shitaraba.net/bbs/rawmode.cgi/<category>/<board id>/<key>/
//	subject: https://jbbs.shitaraba.net/<category>/<board id>/subject.txt
//
// read.cgi の形は 5ch に対して「ずれている」：余分なカテゴリ
// セグメントが read.cgi と板の間に位置するため、汎用の
// ParseThreadURL はカテゴリを板として、板 id をキーとして
// 読んでしまう。そのためしたらばはすべてここにある専用パースを
// 通る。フェッチャは 5ch の導出より前にそれで振り分ける。
// 板移転の解決（bbsmenu）は 5ch の仕組みのため、したらば板には
// 絶対に適用されない。
//
// ワイヤエンコーディングも異なる：JBBS は rawmode.cgi と
// subject.txt を EUC-JP で配信する。5ch が Shift_JIS を使うのとは
// 異なる。このパスのデコードはすべて DecodeEUCJP を通る；
// これらのバイト列を SJIS デコーダに通すと ASCII 構造は無事でも、
// 日本語テキストはすべて文字化けしてしまう。

// ShitarabaHost はしたらば形式が認識される唯一のホスト。
// ネットワークはこの1ホスト上に収まっている；他の場所で
// その形を受け入れると、他の板の URL を誤読してしまう。
const ShitarabaHost = "jbbs.shitaraba.net"

// ShitarabaLocation はしたらばスレを特定する：カテゴリ
// （最上位のグループ分け、たとえば "computer"）、その中にある
// 数値の板 id、およびスレキー。
type ShitarabaLocation struct {
	Scheme   string
	Host     string
	Category string
	Board    string // 数値の板 id。URL に現れるまま保持する
	Key      string
}

// ParseShitarabaURL はしたらば read.cgi スレ URL、たとえば
// "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"
// のようなものからカテゴリ、板 id、スレキーを取り出す。
// それ以外の URL では ok は false（5ch URL も含む）。板 id と
// キーはすべて数字でなければならない — 形だけでは不十分で、カテゴリ
// セグメントはフリーテキストのためである。
func ParseShitarabaURL(threadURL string) (ShitarabaLocation, bool) {
	parsed, err := neturl.Parse(strings.TrimSpace(threadURL))
	if err != nil || !isValidHTTPURL(parsed) {
		return ShitarabaLocation{}, false
	}
	if !strings.EqualFold(parsed.Host, ShitarabaHost) {
		return ShitarabaLocation{}, false
	}
	segments, idx, ok := readcgiSegments(parsed.Path)
	if !ok || idx < 1 || segments[idx-1] != "bbs" || idx+3 >= len(segments) {
		return ShitarabaLocation{}, false
	}
	category, board, key := segments[idx+1], segments[idx+2], segments[idx+3]
	if !isValidSegment(category) || !isAllDigits(board) || !isAllDigits(key) {
		return ShitarabaLocation{}, false
	}
	return ShitarabaLocation{
		Scheme:   parsed.Scheme,
		Host:     parsed.Host,
		Category: category,
		Board:    board,
		Key:      key,
	}, true
}

// IsShitarabaURL はスレ URL がしたらば形式かどうかを報告する
// （ParseShitarabaURL を参照）。
func IsShitarabaURL(threadURL string) bool {
	_, ok := ParseShitarabaURL(threadURL)
	return ok
}

// IsShitarabaHost は URL のホストがしたらば (jbbs.shitaraba.net) かどうかを
// 返す。板トップ URL を 5ch 新規スレ立て等から確実に弾くために使う。
func IsShitarabaHost(rawURL string) bool {
	parsed, err := neturl.Parse(strings.TrimSpace(rawURL))
	if err != nil || !isValidHTTPURL(parsed) {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), ShitarabaHost)
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// RawmodeURL はスレの生データエンドポイント：read.cgi URL の
// スクリプト名を rawmode.cgi に差し替えたもの。
func (l ShitarabaLocation) RawmodeURL() string {
	return fmt.Sprintf("%s://%s/bbs/rawmode.cgi/%s/%s/%s/", l.Scheme, l.Host, l.Category, l.Board, l.Key)
}

// SubjectURL は板のスレ一覧。JBBS は subject.txt を板トップから
// 配信するが、独自の行形式である — "{key}.cgi,{title}({count})"、
// カンマ区切りで件数は末尾の括弧の中 — 5ch のものではない；
// ParseShitarabaSubject を参照。
func (l ShitarabaLocation) SubjectURL() string {
	return fmt.Sprintf("%s://%s/%s/%s/subject.txt", l.Scheme, l.Host, l.Category, l.Board)
}

// ThreadURL はこの location の板にある、指定キーのスレの正規
// read.cgi URL を組み立てる。
func (l ShitarabaLocation) ThreadURL(key string) string {
	return fmt.Sprintf("%s://%s/bbs/read.cgi/%s/%s/%s/", l.Scheme, l.Host, l.Category, l.Board, key)
}

// ShitarabaThreadURL は sourceThreadURL と同じ板にある、指定
// キーのスレの正規したらば read.cgi URL を組み立てる。
// ソースがしたらばスレ URL でないときか、キーが空のときは
// ok は false。
func ShitarabaThreadURL(sourceThreadURL, key string) (string, bool) {
	key = strings.TrimSpace(key)
	if !isAllDigits(key) {
		return "", false
	}
	loc, ok := ParseShitarabaURL(sourceThreadURL)
	if !ok {
		return "", false
	}
	return loc.ThreadURL(key), true
}

// ParseShitaraba は rawmode.cgi 応答（EUC-JP バイト列）を
// Thread にデコードする。
//
// rawmode の形式：1行に1レス、"<>" 区切りの7フィールド：
//
//	レス番号<>名前<>メール<>日付<>本文<>スレタイ<>ID
//
// 5ch DAT との違い。パイプラインの残りが普通の Thread を
// 見られるよう、ここで吸収している：
//
//   - 全行が自身のレス番号を持っており、その番号が正である —
//     削除レスにもプレースホルダ行を残す 5ch DAT と違って、
//     rawmode は削除レスの行を丸ごと落とすため、生き残った行の
//     番号には欠番がある（板の subject.txt の件数は最後の
//     レスの番号であって、行数ではない。JBBS スレに対する
//     ChMate の Count/Read も同じ単位である）。そのため Post.Number は
//     行自身の番号フィールドであって、その位置ではない：位置で
//     番号付けするとストアの max-merge で単位が混ざってしまう —
//     ここで最後まで読んだスレでも ChMate では幻の未読が
//     表示されてしまう（Count は板の最後の番号のままで、
//     Read は行数で止まるため）。また欠番を越えた >> アンカーは
//     間違ったレスに着地してしまう。下流はすべて番号キーである
//     （#resN の id、ツリービルダー、表示済みレスのトラッカー、
//     Thread.LastPostNumber 経由の新着チェックの総数）。そのため
//     欠番は安全に流れていく：削除された番号へのアンカーには
//     ただレスが無いだけである。
//   - タイトルスロットは全行にあるが、埋まっているのは
//     レス1の行だけ。
//   - 最後のスロットは投稿者の ID — または、表示するよう設定された
//     板ではその人のホスト — で、空のこともある。これは
//     Date フィールドに " ID:xxx" として折り込まれる。5ch DAT が
//     運んでビューアが表示する形である。専用ブラウザが JBBS ログに
//     適用するのと同じ変換。
//
// 本文自体が "<>" を含むこともある：末尾の2スロットは
// その場合もタイトルと ID で、その間のフィールドは本文に
// 再結合する。Parse が余分なフィールドを扱う方法を模倣している。
func ParseShitaraba(raw []byte) *Thread {
	text := DecodeEUCJP(raw)
	thread := &Thread{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.Split(line, "<>")
		if len(parts) < 5 {
			continue
		}
		// レス行は自身の（正の）レス番号で始まる；それ以外 —
		// ERROR 報告行、壊れた行 — はレスではないためスキップする。
		// 番号はレス自身のもの：上の番号付けの注記を参照。
		// 異常に大きいレス番号が下流の配列確保や表示を破壊しないよう上限を設ける。
		const maxShitarabaPostNumber = 100000
		field, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil || field <= 0 || field > maxShitarabaPostNumber {
			continue
		}
		number := field
		post := Post{Number: number, Name: parts[1], Mail: parts[2]}
		date := parts[3]
		rest := parts[4:]
		var id string
		switch {
		case len(rest) >= 3:
			// 本文フィールド、次にタイトルスロット、次に ID スロット。
			id = rest[len(rest)-1]
			if number == 1 {
				thread.Title = html.UnescapeString(rest[len(rest)-2])
			}
			rest = rest[:len(rest)-2]
		case len(rest) == 2:
			// 末尾スロット1つが丸ごと省略されている。レス1は残った
			// スロットにタイトルを保持する；他のレスには
			// タイトルが無いため、それは ID でしかありえない。
			if number == 1 {
				thread.Title = html.UnescapeString(rest[1])
				rest = rest[:1]
			} else {
				id = rest[1]
				rest = rest[:1]
			}
		}
		if id != "" {
			date += " ID:" + id
		}
		post.Date = date
		post.Body = strings.Join(rest, "<>")
		thread.Posts = append(thread.Posts, post)
	}
	return thread
}

// ParseShitarabaSubject は JBBS の subject.txt（EUC-JP
// バイト列）を板のスレ一覧にデコードする。
//
// 形式は 5ch のものではない：1行に1スレ、
//
//	{key}.cgi,{title}({count})
//
// — カンマがキーとタイトルを分ける（キー自身がカンマを
// 含むことは絶対にないため、分割は最初のカンマで行う）、
// キーは ".dat" ではなく ".cgi" サフィックスを持ち、そして
// 件数は前に空白無しで末尾の括弧の中にある。その件数は
// そのスレに対する板の最後のレス番号である。ParseShitaraba の番号と
// 同じ単位。タイトル自体がカンマや括弧を含むことがあるため、
// 件数は、行が ")" で終わって中身が数字としてパースできるときに、
// 最後の "(" から取る；それ以外は Count を 0（不明）のままに
// し、残り全部をタイトルとして保持する。ParseSubject が
// 見せるのと同じ寛容さ。カンマが無い行か、数字でないキーの
// 行はスキップする。
func ParseShitarabaSubject(raw []byte) []SubjectThread {
	text := DecodeEUCJP(raw)
	threads := make([]SubjectThread, 0, 256)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		keyPart, rest, found := strings.Cut(line, ",")
		if !found {
			continue
		}
		key := strings.TrimSuffix(strings.TrimSpace(keyPart), ".cgi")
		if !isAllDigits(key) {
			continue
		}
		title := rest
		var count int64
		if open := strings.LastIndex(rest, "("); open >= 0 && strings.HasSuffix(rest, ")") {
			if n, err := strconv.ParseInt(rest[open+1:len(rest)-1], 10, 64); err == nil && n >= 0 {
				title = rest[:open]
				count = n
			}
		}
		threads = append(threads, SubjectThread{Key: key, Title: html.UnescapeString(title), Count: count})
	}
	return threads
}

// isShitarabaErrorBody は rawmode 応答本文がそのエラー報告の
// 1つかどうかを報告する（"ERROR:THREAD NOT FOUND"、
// "ERROR:STORAGE IN"、…）。rawmode はこれらを HTTP ステータスでは
// なくプレーンテキストとして届けるため、200 応答でも
// 失敗のことがある。本物のレス行は常にその番号で始まるため、
// "ERROR" で始まる本文がスレになることは絶対にない。
func isShitarabaErrorBody(body []byte) bool {
	return strings.HasPrefix(strings.TrimSpace(DecodeEUCJP(body)), "ERROR")
}
