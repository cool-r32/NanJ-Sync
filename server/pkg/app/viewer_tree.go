package app

import (
	"html"
	"html/template"
	neturl "net/url"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

// buildTreeViewPosts はツリー表示のレスリストを、ChMate が
// 新着のあるスレを出すやり方で組み立てるやつや:
//
//   - 既読部分 (oldRead までのレス番号) は dat.BuildTree の
//     素の返信ツリーを、確立したルール (レスの親はその最初の
//     アンカーや) の下で保つ。既読レスの親は常にその前に
//     来るから、既読部分はそれだけで完全なツリーや。
//   - 新着 (oldRead を越えた番号) はそのツリーには入らへん
//     — 入ったら、新しい返信は親がおる場所に埋もれてしまう。
//     代わりに既読部分の後ろに、自分らの
//     森として続く。同じ親ルールを新着だけに絞って作るんや:
//     最初のアンカーが別の新着を指す新着は、その本物のレスの
//     下に巣食うから、新着同士で返信構造を保つ。
//   - 最初のアンカーが既読部分のレスを指す新着は巣食えへん
//     (親が森の外におる)、せやから森のルートになって、その
//     既読レスがグレー表示の文脈コピーとして直前に付く。
//     何への返信かが新着自身の位置で見えるようにな; ルートと
//     その部分木全体は1段深く出て、コピーの下にその返信として
//     ぶら下がる。コピーは Context マーク付きや: テンプレートは
//     それに id を付けへん (本物が唯一の #resN を保持するから、
//     ジャンプと表示済みレス追跡は影響を受けへん) し、深さ 0 に
//     座る。アンカーが無い、不正、存在せえへんレスを指す新着は、
//     コピー無しの深さ 0 の素のルートや。
//
// 前の位置が無い (初読) か新着が無い場合、結果は全レスへの素の
// BuildTree で、前とまったく同じや — 初読は1つのツリーや
// (全レスに新着マークは付くけどな)
func buildTreeViewPosts(all []dat.Post, oldRead int64, markNew bool, threadURL, linkSig string, renderOpts dat.RenderOptions) []viewerPost {
	plain := func() []viewerPost {
		entries := dat.BuildTree(all)
		posts := make([]viewerPost, 0, len(entries))
		for _, entry := range entries {
			post := makeViewerPost(entry.Post, oldRead, markNew, threadURL, linkSig, renderOpts)
			post.Depth = entry.Depth
			posts = append(posts, post)
		}
		return posts
	}
	if !markNew || oldRead < 1 {
		return plain()
	}

	// レスを既読境界で分ける。重複した番号は先勝ちで解決する。
	// BuildTree が適用するのと同じルールやから、下の検索マップは
	// ツリー自身の見方と一致するで
	byNumber := make(map[int]dat.Post, len(all))
	readPosts := make([]dat.Post, 0, len(all))
	var newPosts []dat.Post
	for _, post := range all {
		if _, dup := byNumber[post.Number]; dup {
			continue
		}
		byNumber[post.Number] = post
		if int64(post.Number) > oldRead {
			newPosts = append(newPosts, post)
		} else {
			readPosts = append(readPosts, post)
		}
	}
	if len(newPosts) == 0 {
		return plain()
	}

	posts := make([]viewerPost, 0, len(all)+len(newPosts))
	for _, entry := range dat.BuildTree(readPosts) {
		post := makeViewerPost(entry.Post, oldRead, markNew, threadURL, linkSig, renderOpts)
		post.Depth = entry.Depth
		posts = append(posts, post)
	}
	// 新着は自分らの森を作る: 新着だけへの BuildTree は確立した
	// 親ルールをブロック内に適用するから、別の新着にアンカーした
	// 新着はその本物のレスの下に巣食って、コピーは作られへん。
	// 既読部分にアンカーした新着はこの森のルートとして出てくる
	// (対象が集合の外におる); 最初のアンカーで識別されて、既読の
	// 対象が文脈コピーとして前に付き、ルートはその部分木全体と
	// 一緒に1段深くずれる。エントリは前順やから、ルートの部分木は
	// 次の深さ 0 エントリまでのエントリの並びで、1つのシフト値が
	// それをカバーするで
	shift := 0
	for _, entry := range dat.BuildTree(newPosts) {
		if entry.Depth == 0 {
			shift = 0
			if target := dat.FirstAnchor(entry.Post.Body); target >= 1 && target < entry.Post.Number && int64(target) <= oldRead {
				if targetPost, ok := byNumber[target]; ok {
					contextCopy := makeViewerPost(targetPost, oldRead, markNew, threadURL, linkSig, renderOpts)
					contextCopy.IsNew = false
					contextCopy.Context = true
					posts = append(posts, contextCopy)
					shift = 1
				}
			}
		}
		post := makeViewerPost(entry.Post, oldRead, markNew, threadURL, linkSig, renderOpts)
		depth := entry.Depth + shift
		if depth > dat.MaxTreeDepth {
			depth = dat.MaxTreeDepth
		}
		post.Depth = depth
		posts = append(posts, post)
	}
	return posts
}

// makeViewerPost はパースしたレス1件をそのビューモデルに変換
// するやつや。oldRead はこの表示の書き戻し前の既読位置で、
// 新着マークを決める。threadURL はスレ自身の URL で、ヘッダの
// 抽出リンク (WishList 03) はそれに対して作られるで
func makeViewerPost(post dat.Post, oldRead int64, markNew bool, threadURL, linkSig string, renderOpts dat.RenderOptions) viewerPost {
	// 名前とトリップは別項目や (WishList 11)：名前部分と
	// トリップ部分を分けて描いて、それぞれ単体の抽出リンクを
	// 付けるで。分割は dat.SplitNameField が生フィールドで
	// 行い、各断片は RenderName のホワイトリストを通るから、
	// 安全設計は緩まへんで
	nameRaw, tripRaw := dat.SplitNameField(post.Name)
	header := dat.SplitHeader(post.Date)
	vp := viewerPost{
		Number:    post.Number,
		NameHTML:  template.HTML(dat.RenderName(strings.TrimRight(nameRaw, " "))),
		NameLink:  filterURL(threadURL, linkSig, "name", dat.NameKey(post.Name)),
		Mail:      post.Mail,
		DateHTML:  renderDateHeader(post.Date, threadURL, linkSig),
		BodyHTML:  template.HTML(dat.RenderBodyWithOptions(post.Body, renderOpts)),
		IsNew:     markNew && int64(post.Number) > oldRead,
		NGName:    dat.NameKey(post.Name),
		NGID:      header.ID,
		NGWatchoi: header.Watchoi,
	}
	if tripRaw != "" {
		vp.TripHTML = template.HTML(dat.RenderName(tripRaw))
		vp.TripLink = filterURL(threadURL, linkSig, "trip", dat.TripKey(post.Name))
	}
	return vp
}

func filterURL(threadURL, linkSig, kind, value string) string {
	if value == "" {
		return ""
	}
	query := neturl.Values{}
	query.Set("url", threadURL)
	if linkSig != "" {
		query.Set("sig", linkSig)
	}
	query.Set("filter", kind)
	query.Set("fv", value)
	return "/thread?" + query.Encode()
}

// renderDateHeader はレスの日付/ID 欄をヘッダ行用に描くやつや。
// ID と ワッちょい のトークンは抽出リンクになる。どっちの
// トークンも無い欄は verbatim (エスケープ済み) で描かれる。
// 抽出が存在する前の素の欄とまったく同じや; トークンがある
// 場合は、行は分解された部分から再組み立てされる — 日付
// テキスト (と他のトークン。例: BE 値。それらは主要部に
// 残る)、次にリンクされた識別子やで
func renderDateHeader(date, threadURL, linkSig string) template.HTML {
	parts := dat.SplitHeader(date)
	if parts.ID == "" && parts.Watchoi == "" {
		return template.HTML(html.EscapeString(date))
	}
	var b strings.Builder
	b.WriteString(html.EscapeString(parts.Main))
	if parts.ID != "" {
		b.WriteString(" ID:")
		b.WriteString(filterLinkHTML(filterURL(threadURL, linkSig, "id", parts.ID), parts.ID))
	}
	if parts.Watchoi != "" {
		b.WriteString(" ﾜｯﾁｮｲ ")
		b.WriteString(filterLinkHTML(filterURL(threadURL, linkSig, "watchoi", parts.Watchoi), parts.Watchoi))
	}
	return template.HTML(b.String())
}

func filterLinkHTML(href, text string) string {
	return `<a class="filter-link" href="` + html.EscapeString(href) + `">` + html.EscapeString(text) + `</a>`
}

func postMatchesFilter(post dat.Post, kind, value string) bool {
	switch kind {
	case "id":
		return dat.SplitHeader(post.Date).ID == value
	case "watchoi":
		return dat.SplitHeader(post.Date).Watchoi == value
	case "name":
		return dat.NameKey(post.Name) == value
	case "trip":
		return dat.TripKey(post.Name) == value
	}
	return false
}

func filterLabel(kind, value string) string {
	switch kind {
	case "id":
		return "ID: " + value
	case "watchoi":
		return "ﾜｯﾁｮｲ " + value
	case "name":
		return "名前: " + value
	case "trip":
		return "トリップ: " + value
	}
	return value
}

// findUnreadNeighbors は、currentURL の前後でまだ未読レスのある
// 一番近いスレを返すやつや。お気に入りを管理リストの表示順
// (sortThreadsForDisplay: 星ランクグループ、次にタイトル) で
// 歩くから、前/次リンクはリストページが出すのと同じ順序で
// 未読スレをたどる。今のスレ自身は絶対返されへんし、その側に
// 未読スレが存在せえへん場合 (か currentURL がリストに
// まったく無い場合) はどっちの結果も nil やで
func findUnreadNeighbors(threads []store.ThreadRecord, currentURL string) (prev, next *store.ThreadRecord) {
	return findUnreadNeighborsFiltered(threads, currentURL, true)
}

func findUnreadNeighborsFiltered(threads []store.ThreadRecord, currentURL string, showArchived bool) (prev, next *store.ThreadRecord) {
	ordered := make([]store.ThreadRecord, len(threads))
	copy(ordered, threads)
	sortThreadsForDisplay(ordered)

	index := -1
	for i, record := range ordered {
		if record.URL == currentURL {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, nil
	}
	for i := index - 1; i >= 0; i-- {
		if !showArchived && ordered[i].IsDead() {
			continue
		}
		if ordered[i].Unread() > 0 {
			prev = &ordered[i]
			break
		}
	}
	for i := index + 1; i < len(ordered); i++ {
		if !showArchived && ordered[i].IsDead() {
			continue
		}
		if ordered[i].Unread() > 0 {
			next = &ordered[i]
			break
		}
	}
	return prev, next
}
