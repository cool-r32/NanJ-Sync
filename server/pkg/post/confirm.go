package post

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// pendingPost は読者のボタン押下を待っとる確認やで。フォームの action とフィールドは bbs.cgi が配信した
// とおりそのままや。単回使用トークンの後ろでサーバー側に保持しとるんや。jbbs は
// したらば確認をマークするんや。その再送信は bbs.cgi（Shift_JIS）やなくて write.cgi 経路（EUC-JP）を通るんやで。
// noUplift は最初の送信の投稿ごとの UPLIFT
// 選択を運ぶんや（WishList 08）。noDonguri は同じくどんぐりの
// 選択や（WishList 12）。再送信は同じ投稿やから、
// 同じ選択で送るんやで。
type pendingPost struct {
	threadURL string
	action    string
	fields    []formField
	jbbs      bool
	noUplift  bool
	noDonguri bool
	newThread bool
	subject   string
	expires   time.Time
}

type extractedConfirmation struct {
	action      string
	fields      []formField
	bodyHTML    string
	submitLabel string
}

func (s *Service) storePending(threadURL string, extracted *extractedConfirmation, jbbs bool, noUplift, noDonguri bool, nt *newThreadInfo) (string, error) {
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
		threadURL: threadURL,
		action:    extracted.action,
		fields:    extracted.fields,
		jbbs:      jbbs,
		noUplift:  noUplift,
		noDonguri: noDonguri,
		expires:   now.Add(confirmTTL),
	}
	if nt != nil {
		pending.newThread = true
		pending.subject = nt.subject
	}
	s.pending[token] = pending
	return token, nil
}

// takePending は token 向けの保留中投稿を取り除いて返すんやで。
// expectNewThread が非 nil のときは種別不一致のトークンを拒否する（消費もせえへん）。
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

func (s *Service) buildConfirmationResult(threadURL string, extracted *extractedConfirmation, jbbs, noUplift, noDonguri bool, nt *newThreadInfo, prompt string) *Result {
	token, err := s.storePending(threadURL, extracted, jbbs, noUplift, noDonguri, nt)
	if err != nil {
		// トークンが無かったら確認は中継できんのやで。
		// 読者の投稿を黙って落とすんやなく、エラーとして報告するためにフォールスルーするんや。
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

// extractConfirmation は確認ページ内の bbs.cgi フォームを見つけて、中継に要る部品へ分割するんやで。解決済みの
// フォーム action、ボタン押下が送信するはずの順序付きフィールド
// （配信順の hidden/data フィールドで、押された submit 自身の名前/値がその位置にあるんや）、フォームコントロールを取り除いた表示用のボディ内容や。
// ページが bbs.cgi フォームを載せてへんかったら ok は false や。つまり確認
// ページやあらへんってことやで。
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

// confirmationBody は表示用にページのボディ内容を抽出するんやで。
// 文言 ― 投稿プレビュー、注意事項や ― は配信されたとおりそのまま残すんや（避けられん SJIS→UTF-8 デコードの後やけどな）。
// HTML5 パーサによるホワイトリスト再シリアライズ（htmlutil.go の sanitizeConfirmationHTML）を通して
// スクリプト・イベントハンドラ・外部メディア・フォームコントロールをすべて除去し、
// 中継ページで生きとるコントロールは WebUI 自身の確認ボタンだけにするで。
func confirmationBody(page string) string {
	return sanitizeConfirmationHTML(page)
}
