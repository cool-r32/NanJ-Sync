package post

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ephemeralState は確認画面中継にのみ引き継ぐメモリ限定状態。
// 平文のメールアドレス・パスワードは絶対に保持しない。
type ephemeralState struct {
	active bool
	sid    string
	acorn  string
	jar    http.CookieJar
}

// pendingPost は読者のボタン押下を待っている確認である。フォームの action とフィールドは bbs.cgi が配信した
// とおりそのまま。単回使用トークンの後ろでサーバー側に保持している。jbbs は
// したらば確認をマークする。その再送信は bbs.cgi（Shift_JIS）ではなく write.cgi 経路（EUC-JP）を通る。
// noUplift は最初の送信の投稿ごとの UPLIFT
// 選択を運ぶ（WishList 08）。noDonguri は同じくどんぐりの
// 選択（WishList 12）。再送信は同じ投稿のため、
// 同じ選択で送る。
// submittedMeta は確認画面中継をまたいで保持する公開フォームメタ情報。
// UPLIFT・どんぐりの認証情報はいかなる場合もここへ含めない。
type submittedMeta struct {
	name          string
	mail          string
	boardURL      string
	defaultAction string
}

func applySubmittedMeta(result *Result, meta submittedMeta) {
	if result == nil {
		return
	}
	result.PostedName = meta.name
	result.PostedMail = meta.mail
	result.BoardURL = meta.boardURL
	result.DefaultAction = meta.defaultAction
}

type pendingPost struct {
	threadURL      string
	action         string
	fields         []formField
	jbbs           bool
	noUplift       bool
	noDonguri      bool
	ephemeral      bool
	ephemeralSID   string
	ephemeralAcorn string
	ephemeralJar   http.CookieJar
	meta           submittedMeta
	newThread      bool
	subject        string
	expires        time.Time
}

type extractedConfirmation struct {
	action      string
	fields      []formField
	bodyHTML    string
	submitLabel string
}

func (s *Service) storePending(threadURL string, extracted *extractedConfirmation, jbbs bool, noUplift, noDonguri bool, nt *newThreadInfo) (string, error) {
	return s.storePendingWithState(threadURL, extracted, jbbs, noUplift, noDonguri, nt, ephemeralState{})
}

func (s *Service) storePendingWithState(threadURL string, extracted *extractedConfirmation, jbbs bool, noUplift, noDonguri bool, nt *newThreadInfo, eph ephemeralState) (string, error) {
	return s.storePendingWithMeta(threadURL, extracted, jbbs, noUplift, noDonguri, nt, eph, submittedMeta{})
}

func (s *Service) storePendingWithMeta(threadURL string, extracted *extractedConfirmation, jbbs bool, noUplift, noDonguri bool, nt *newThreadInfo, eph ephemeralState, meta submittedMeta) (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate confirm token: %w", err)
	}
	token := hex.EncodeToString(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = make(map[string]*pendingPost)
	}
	now := time.Now()
	for key, pending := range s.pending {
		if now.After(pending.expires) {
			delete(s.pending, key)
		}
	}
	for len(s.pending) >= maxPendingConfirmations {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range s.pending {
			if oldestKey == "" || v.expires.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expires
			}
		}
		if oldestKey == "" {
			break
		}
		delete(s.pending, oldestKey)
	}
	pending := &pendingPost{
		threadURL:      threadURL,
		action:         extracted.action,
		fields:         extracted.fields,
		jbbs:           jbbs,
		noUplift:       noUplift,
		noDonguri:      noDonguri,
		ephemeral:      eph.active,
		ephemeralSID:   eph.sid,
		ephemeralAcorn: eph.acorn,
		ephemeralJar:   eph.jar,
		meta:           meta,
		expires:        now.Add(confirmTTL),
	}
	if nt != nil {
		pending.newThread = true
		pending.subject = nt.subject
	}
	s.pending[token] = pending
	return token, nil
}

// takePending は token 向けの保留中投稿を取り除いて返す。
// expectNewThread が非 nil のときは種別不一致のトークンを拒否する（消費もしない）。
func (s *Service) takePending(token string, expectNewThread *bool) *pendingPost {
	if token == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, ok := s.pending[token]
	if !ok {
		return nil
	}
	if time.Now().After(pending.expires) {
		delete(s.pending, token)
		return nil
	}
	if expectNewThread != nil && pending.newThread != *expectNewThread {
		return nil
	}
	delete(s.pending, token)
	return pending
}

func (s *Service) buildConfirmationResult(threadURL string, extracted *extractedConfirmation, jbbs, noUplift, noDonguri bool, nt *newThreadInfo, eph ephemeralState, prompt string) *Result {
	return s.buildConfirmationResultWithMeta(threadURL, extracted, jbbs, noUplift, noDonguri, nt, eph, submittedMeta{}, prompt)
}

func (s *Service) buildConfirmationResultWithMeta(threadURL string, extracted *extractedConfirmation, jbbs, noUplift, noDonguri bool, nt *newThreadInfo, eph ephemeralState, meta submittedMeta, prompt string) *Result {
	token, err := s.storePendingWithMeta(threadURL, extracted, jbbs, noUplift, noDonguri, nt, eph, meta)
	if err != nil {
		// トークンが無かったら確認は中継できない。
		// 読者の投稿を黙って落とすのではなく、エラーとして報告するためにフォールスルーする。
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "確認画面を中継できんかったわ。もう一回やってや"}
	}
	res := &Result{
		Kind:      KindConfirmation,
		ThreadURL: threadURL,
		Message:   prompt,
		Confirmation: &Confirmation{
			Token:       token,
			BodyHTML:    extracted.bodyHTML,
			SubmitLabel: extracted.submitLabel,
		},
	}
	if nt != nil {
		res.Subject = nt.subject
	}
	return res
}

func isBBSCGIPath(p string) bool {
	return strings.HasSuffix(strings.ToLower(p), "/bbs.cgi")
}

func extractConfirmationForm(page, baseURL string, matchPath func(string) bool) (*extractedConfirmation, bool) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, false
	}
	for _, form := range extractHTMLForms(page) {
		action, ok := validateSameHostAction(base, form.action, matchPath)
		if !ok {
			continue
		}
		return &extractedConfirmation{
			action:      action,
			fields:      form.fields,
			bodyHTML:    confirmationBody(page),
			submitLabel: form.submitLabel,
		}, true
	}
	return nil, false
}

// extractConfirmation は確認ページ内の bbs.cgi フォームを見つけて、中継に要る部品へ分割する。解決済みの
// フォーム action、ボタン押下が送信するはずの順序付きフィールド
// （配信順の hidden/data フィールドで、押された submit 自身の名前/値がその位置にある）、フォームコントロールを取り除いた表示用のボディ内容。
// ページが bbs.cgi フォームを載せていなければ ok は false。つまり確認
// ページではないということ。
func extractConfirmation(page, baseURL string) (*extractedConfirmation, bool) {
	return extractConfirmationForm(page, baseURL, isBBSCGIPath)
}

func resolveAction(base *url.URL, action string) (string, error) {
	if strings.TrimSpace(action) == "" {
		return base.String(), nil
	}
	ref, err := url.Parse(strings.TrimSpace(action))
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

// confirmationBody は表示用にページのボディ内容を抽出する。
// 文言 ― 投稿プレビュー、注意事項など ― は配信されたとおりそのまま残す（避けられない SJIS→UTF-8 デコードの後ではあるが）。
// HTML5 パーサによるホワイトリスト再シリアライズ（htmlutil.go の sanitizeConfirmationHTML）を通して
// スクリプト・イベントハンドラ・外部メディア・フォームコントロールをすべて除去し、
// 中継ページで生きているコントロールは WebUI 自身の確認ボタンだけにする。
func confirmationBody(page string) string {
	return sanitizeConfirmationHTML(page)
}
