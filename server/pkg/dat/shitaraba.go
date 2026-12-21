package dat

import (
	"fmt"
	"html"
	neturl "net/url"
	"strconv"
	"strings"
)

// したらば (JBBS) 対応や。
//
// したらば は 5ch とは別のネットワークで、独自の URL 文法を
// 持っとるんや：
//
//	thread: https://jbbs.shitaraba.net/bbs/read.cgi/<category>/<board id>/<key>/
//	raw:    https://jbbs.shitaraba.net/bbs/rawmode.cgi/<category>/<board id>/<key>/
//	subject: https://jbbs.shitaraba.net/<category>/<board id>/subject.txt
//
// read.cgi の形は 5ch に対して「ずれとる」んや：余分なカテゴリ
// セグメントが read.cgi と板の間に座っとるから、汎用の
// ParseThreadURL はカテゴリを板として、板 id をキーとして
// 読んでまう。やから したらば は全部ここにある専用パースを
// 通るんや。フェッチャは 5ch の導出より前にそいつで振り分けるで。
// 板移転の解決（bbsmenu）は 5ch の仕組みやから、したらば 板には
// 絶対に適用されへん。
//
// ワイヤエンコーディングも違うんや：JBBS は rawmode.cgi と
// subject.txt を EUC-JP で配信する。5ch が Shift_JIS を使うのとは
// 違うで。このパスのデコードは全部 DecodeEUCJP を通るんや；
// これらのバイト列を SJIS デコーダに通したら ASCII 構造は無事でも、
// 日本語テキストは全部文字化けしてまうで。

// ShitarabaHost は したらば 形式が認識される唯一のホストや。
// ネットワークは丸ごとこの1ホストの上に住んどるんや；他の場所で
// その形を受け入れたら、他の板の URL を誤読してまうで。
const ShitarabaHost = "jbbs.shitaraba.net"

// ShitarabaLocation は したらば スレを特定するやつや：カテゴリ
// （最上位のグループ分け、たとえば "computer"）、その中にある
// 数値の板 id、ほんでスレキーやで。
type ShitarabaLocation struct {
	Scheme   string
	Host     string
	Category string
	Board    string // 数値の板 id や。URL に現れるまま保持しとるで
	Key      string
}

// ParseShitarabaURL は したらば read.cgi スレ URL、たとえば
// "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"
// みたいなやつからカテゴリ、板 id、スレキーを取り出すやつや。
// それ以外の URL では ok は false やで、5ch URL も含むで。板 id と
// キーは全部数字でなあかん — 形だけでは不十分なんや、カテゴリ
// セグメントはフリーテキストやからな。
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

// IsShitarabaURL はスレ URL が したらば 形式かどうかを報告する
// やつや（ParseShitarabaURL を見てや）。
func IsShitarabaURL(threadURL string) bool {
	_, ok := ParseShitarabaURL(threadURL)
	return ok
}

// IsShitarabaHost は URL のホストが したらば (jbbs.shitaraba.net) かどうかを
// 返すやつや。板トップ URL を 5ch 新規スレ立て等から確実に弾くために使うで。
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

// RawmodeURL はスレの生データエンドポイントや：read.cgi URL の
// スクリプト名を rawmode.cgi に差し替えたやつやで。
func (l ShitarabaLocation) RawmodeURL() string {
	return fmt.Sprintf("%s://%s/bbs/rawmode.cgi/%s/%s/%s/", l.Scheme, l.Host, l.Category, l.Board, l.Key)
}

// SubjectURL は板のスレ一覧や。JBBS は subject.txt を板トップから
// 配信するけど、独自の行形式でや — "{key}.cgi,{title}({count})"、
// カンマ区切りで件数は末尾の括弧の中や — 5ch のやつやあらへん；
// ParseShitarabaSubject を見てや。
func (l ShitarabaLocation) SubjectURL() string {
	return fmt.Sprintf("%s://%s/%s/%s/subject.txt", l.Scheme, l.Host, l.Category, l.Board)
}

// ThreadURL はこの location の板にある、指定キーのスレの正規
// read.cgi URL を組み立てるやつや。
func (l ShitarabaLocation) ThreadURL(key string) string {
	return fmt.Sprintf("%s://%s/bbs/read.cgi/%s/%s/%s/", l.Scheme, l.Host, l.Category, l.Board, key)
}

// ShitarabaThreadURL は sourceThreadURL と同じ板にある、指定
// キーのスレの正規 したらば read.cgi URL を組み立てるやつや。
// ソースが したらば スレ URL やないときか、キーが空のときは
// ok は false やで。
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
// Thread にデコードするやつや。
//
// rawmode の形式や：1行に1レス、"<>" 区切りの7フィールドやで：
//
//	レス番号<>名前<>メール<>日付<>本文<>スレタイ<>ID
//
// 5ch DAT との違いや。パイプラインの残りが普通の Thread を
// 見られるよう、ここで吸収しとるで：
//
//   - 全行が自身のレス番号を持っとって、その番号が権威や —
//     削除レスにもプレースホルダ行を残す 5ch DAT と違って、
//     rawmode は削除レスの行を丸ごと落とすから、生き残った行の
//     番号には欠番があるんや（板の subject.txt の件数は最後の
//     レスの番号であって、行数やあらへん。JBBS スレに対する
//     ChMate の Count/Read も同じ単位や）。やから Post.Number は
//     行自身の番号フィールドであって、その位置やあらへん：位置で
//     番号付けしたらストアの max-merge で単位が混ざってまう —
//     ここで最後まで読んだスレでも ChMate では幻の未読が
//     それでも表示されるんや（Count は板の最後の番号のままで、
//     Read は行数で止まるからや）、ほんで欠番を越えた >> アンカーは
//     間違ったレスに着地してまうで。下流は全部番号キーや
//     （#resN の id、ツリービルダー、表示済みレスのトラッカー、
//     Thread.LastPostNumber 経由の新着チェックの総数）、やから
//     欠番は安全に流れていくんや：削除された番号へのアンカーには
//     ただレスが無いだけや。
//   - タイトルスロットは全行にあるけど、埋まっとるのは
//     レス1の行だけや。
//   - 最後のスロットは投稿者の ID — か、表示するよう設定された
//     板ではその人のホスト — で、空のこともあるんや。これは
//     Date フィールドに " ID:xxx" として折り込まれるで。5ch DAT が
//     運んでビューアが表示する形や。専用ブラウザが JBBS ログに
//     適用するのと同じ変換やで。
//
// 本文自体が "<>" を含むこともあるんや：末尾の2スロットは
// そのときもそれでもタイトルと ID で、その間のフィールドは本文に
// 再結合するで。Parse が余分なフィールドを扱う方法を真似とるんや。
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
		// レス行は自身の（正の）レス番号で始まるんや；それ以外 —
		// ERROR 報告行、壊れた行 — はレスやあらへんからスキップや。
		// 番号はレス自身のやつや：上の番号付けの注記を見てや。
		// 異常に大きいレス番号が下流の配列確保や表示を破壊せんよう上限を設けるで。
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
			// 本文フィールド、次にタイトルスロット、次に ID スロットや。
			id = rest[len(rest)-1]
			if number == 1 {
				thread.Title = html.UnescapeString(rest[len(rest)-2])
			}
			rest = rest[:len(rest)-2]
		case len(rest) == 2:
			// 末尾スロット1つが丸ごと省略されとる。レス1は残った
			// スロットにタイトルを保持するんや；他のレスには
			// タイトルが無いから、そいつのは ID でしかありえへん。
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
// バイト列）を板のスレ一覧にデコードするやつや。
//
// 形式は 5ch のやつやあらへん：1行に1スレ、
//
//	{key}.cgi,{title}({count})
//
// — カンマがキーとタイトルを分けるんや（キー自身がカンマを
// 含むことは絶対にあらへんから、分割は最初のカンマでやる）、
// キーは ".dat" やのうて ".cgi" サフィックスを持っとる、ほんで
// 件数は前に空白無しで末尾の括弧の中に座っとる。その件数は
// そのスレに対する板の最後のレス番号や。ParseShitaraba の番号と
// 同じ単位やで。タイトル自体がカンマや括弧を含むことがあるから、
// 件数は、行が ")" で終わって中身が数字としてパースできるときに、
// 最後の "(" から取るんや；それ以外は Count を 0（不明）のままに
// して、残り全部をタイトルとして保持するで。ParseSubject が
// 見せるのと同じ寛容さや。カンマが無い行か、数字やないキーの
// 行はスキップするで。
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
// 1つかどうかを報告するやつや（"ERROR:THREAD NOT FOUND"、
// "ERROR:STORAGE IN"、…）。rawmode はこれらを HTTP ステータスや
// のうてプレーンテキストとして届けるから、200 応答でもそれでも
// 失敗のことがあるんや。本物のレス行は常にその番号で始まるから、
// "ERROR" で始まる本文がスレになることは絶対にあらへん。
func isShitarabaErrorBody(body []byte) bool {
	return strings.HasPrefix(strings.TrimSpace(DecodeEUCJP(body)), "ERROR")
}
