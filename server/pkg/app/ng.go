package app

import (
	"log"
	"net/http"
	neturl "net/url"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

// postMatchesNG はレスが NGルールに1つでも当てはまるかどうかを返す
// (WishList 22)。種類ごとの判定は：
//   - ワード: タグ除去後の本文に部分一致 (名前は見ない — 名前は
//     NGネームで別々に管理する)
//   - ID: 日付欄の ID と完全一致
//   - ネーム: 名前の正規化 (抽出と同じ NameKey) と完全一致
//   - ワッチョイ: 日付欄のワッチョイと完全一致 (WishList 25)
func postMatchesNG(post dat.Post, rules []store.NGRule) bool {
	if len(rules) == 0 {
		return false
	}
	var plain string
	plainDone := false
	var header dat.HeaderParts
	headerDone := false
	for _, rule := range rules {
		switch rule.Kind {
		case store.NGRuleKindWord:
			if !plainDone {
				plain = dat.PlainBodyText(post.Body)
				plainDone = true
			}
			if strings.Contains(plain, rule.Value) {
				return true
			}
		case store.NGRuleKindID:
			if !headerDone {
				header = dat.SplitHeader(post.Date)
				headerDone = true
			}
			if header.ID != "" && header.ID == rule.Value {
				return true
			}
		case store.NGRuleKindName:
			if dat.NameKey(post.Name) == rule.Value {
				return true
			}
		case store.NGRuleKindWatchoi:
			if !headerDone {
				header = dat.SplitHeader(post.Date)
				headerDone = true
			}
			if header.Watchoi != "" && header.Watchoi == rule.Value {
				return true
			}
		}
	}
	return false
}

// ngIDCountMinActiveThreshold は ID 回数による自動あぼーんが有効になる最小閾値。
// 1 以下（既定 0 および 1）は全レスあぼーん事故を防ぐため無効扱いとする。
const ngIDCountMinActiveThreshold = 2

// computeAboonSet はあぼーん (非表示) にするレス番号の集合を返す
// (WishList 22)。まずルールに直接当てはまるレスを集め、
// 連鎖が ON なら親が隠れている子孫も集める。親は最初のアンカー
// のみ (ツリー表示と同じルール)。アンカー先は必ず小さい番号
// のため、辿れば必ず終わる — それでも後ろ向きのアンカーには
// 辿らないようにしている。
func computeAboonSet(posts []dat.Post, rules []store.NGRule, chain bool) map[int]bool {
	return computeAboonSetWithIDThreshold(posts, rules, chain, threadIDCounts{}, 0)
}

// computeAboonSetWithIDThreshold は NG ルールと ID 回数閾値（スレ全体合計）の
// 和集合を直接ヒットとして集め、連鎖が ON なら両方の子孫もあぼーん対象に含める。
// ID の無いレス（ワッチョイのみ含む）は自動あぼーんの対象外。
func computeAboonSetWithIDThreshold(posts []dat.Post, rules []store.NGRule, chain bool, idCounts threadIDCounts, idThreshold int) map[int]bool {
	autoAboonActive := idThreshold >= ngIDCountMinActiveThreshold
	hidden := make(map[int]bool, len(posts))
	byNumber := make(map[int]dat.Post, len(posts))
	for _, post := range posts {
		if _, dup := byNumber[post.Number]; dup {
			continue
		}
		byNumber[post.Number] = post
		if postMatchesNG(post, rules) {
			hidden[post.Number] = true
		} else if autoAboonActive {
			if id := dat.SplitHeader(post.Date).ID; id != "" && idCounts.totalForID(id) >= idThreshold {
				hidden[post.Number] = true
			}
		}
	}
	if !chain {
		return hidden
	}
	seenChain := make(map[int]bool, len(byNumber))
	for _, post := range posts {
		if seenChain[post.Number] {
			continue
		}
		seenChain[post.Number] = true
		if hidden[post.Number] {
			continue
		}
		target := dat.FirstAnchor(post.Body)
		for steps := 0; target >= 1 && target < post.Number && steps < len(byNumber); steps++ {
			if hidden[target] {
				hidden[post.Number] = true
				break
			}
			parent, ok := byNumber[target]
			if !ok {
				break
			}
			next := dat.FirstAnchor(parent.Body)
			if next >= target {
				break
			}
			target = next
		}
	}
	return hidden
}

// aboonViewerPost はあぼーん表示のプレースホルダ: Aboon だけ立てて
// 内容はそのまま残す。内容はテンプレート側で hidden の div に入れ、
// 「あぼーんやで」をタップしたら表示できる。Depth (ツリーの
// インデント) と Context (文脈コピー) は保つ。
// 注意：内容はページの HTML に残る (表示は隠れるだけ) —
// ソースを見れば読めてしまう。タップ表示のための代償である。
func aboonViewerPost(vp viewerPost) viewerPost {
	vp.Aboon = true
	return vp
}

// applyAboon は表示用レス一覧のうち隠す番号をあぼーん表示に
// 置き換える。隠した件数も返す。
func applyAboon(posts []viewerPost, hidden map[int]bool) ([]viewerPost, int) {
	count := 0
	for i := range posts {
		if hidden[posts[i].Number] {
			posts[i] = aboonViewerPost(posts[i])
			if !posts[i].Context {
				count++
			}
		}
	}
	return posts, count
}

// handleNGAdd は NGルールを1件追加する (POST /settings/ng/add)。
func (s *Server) handleNGAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	kind := r.FormValue("kind")
	// 制御文字チェックより前に TrimSpace しない（先頭・末尾の \v/\f 等も Store 側で拒否させる）。
	value := r.FormValue("value")
	message := "NGルールを追加したで"
	addErr := s.store.AddNGRule(r.Context(), username, kind, value)
	if addErr != nil {
		log.Printf("NGルール追加できんかったわ: %v", addErr)
		message = "NGルールを追加できへんかったわ"
	}
	// 返信ポップアップ (WishList 25) からの追加は、スレに戻る。
	// return_to はスレの URL だけ受け付ける (他サイトへの
	// リダイレクトには使えない)。追加に失敗したときは、成功と
	// 見分けが付くようメッセージを付けて戻る (200件上限や
	// 空値・不正 kind のとき)。フラグメント (#resN) の前に
	// 差し込む — 後ろに付けるとフラグメントの一部になるため。
	// スレ画面は message を注意バナーで出す。
	if returnTo := strings.TrimSpace(r.FormValue("return_to")); returnTo != "" {
		if u, err := neturl.Parse(returnTo); err == nil &&
			u.Scheme == "" && u.Host == "" && u.User == nil && u.Opaque == "" &&
			u.Path == "/thread" && u.Query().Get("url") != "" {
			q := u.Query()
			q.Del("message")
			// url パラメータを先頭に保ち、失敗時の message は末尾に付ける。
			threadURLVal := q.Get("url")
			q.Del("url")
			parts := []string{"url=" + neturl.QueryEscape(threadURLVal)}
			if rest := q.Encode(); rest != "" {
				parts = append(parts, rest)
			}
			if addErr != nil {
				parts = append(parts, "message="+neturl.QueryEscape(message))
			}
			u.RawQuery = strings.Join(parts, "&")
			http.Redirect(w, r, u.String(), http.StatusSeeOther)
			return
		}
	}
	redirectWithFlash(w, r, "/settings", "message", message)
}

// handleNGDelete は NGルールを1件削除する (POST /settings/ng/delete)。
func (s *Server) handleNGDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	kind := r.FormValue("kind")
	value := r.FormValue("value")
	if err := s.store.DeleteNGRule(r.Context(), username, kind, value); err != nil {
		log.Printf("NGルール削除できんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	redirectWithFlash(w, r, "/settings", "message", "NGルールを消したで")
}
