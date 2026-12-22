// Package llm は OpenAI 互換 chat completions API へ接続する専用クライアントや。
//
// 既存の safehttp はプライベート IP を全遮断するため、自宅 LAN 上のローカル
// LLM へは到達できへん。ここでは安全条件を「管理者が環境変数 LLM_BASE_URL
// で指定したホスト（実効ポート含む）のみ許可・他ホストへのリダイレクト禁止・
// プロキシ環境変数無効」に絞って専用トランスポートを組み立てるで。
// safehttp の AllowPrivate は一切使わへん。
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultTimeout は LLM 呼び出し1回の全体タイムアウト上限や。
	DefaultTimeout = 120 * time.Second
	// MaxResponseBytes は LLM 応答ボディの読み取り上限や。
	MaxResponseBytes = 2 << 20
	// MaxPostBodyRunes は1レスあたりの本文上限や（長文コピペ等で
	// コンテキストを食い潰さへんための切り詰め上限）。
	MaxPostBodyRunes = 2000
	// maxRedirects は同一ホスト内でのリダイレクト許容回数や。
	maxRedirects = 3
)

// ErrBlockedDestination は許可ホスト外や不正スキームへの接続・リダイレクトを拒否したときのエラーや。
var ErrBlockedDestination = errors.New("llm: blocked destination")

// Config は LLM クライアントの接続設定や。
type Config struct {
	BaseURL string
	APIKey  string
	Model   string
	Timeout time.Duration
}

// PostInput は要約対象レス1件分のプレーンテキスト表現や。
type PostInput struct {
	Number int
	Name   string
	Body   string
}

// SummarizeMode は要約対象の範囲を表すモードや。
type SummarizeMode string

const (
	// SummarizeModeUnread は未読分だけを要約するモードや（既定）。
	SummarizeModeUnread SummarizeMode = "unread"
	// SummarizeModeAll はスレ全体（先頭から末尾まで）を要約するモードや。
	SummarizeModeAll SummarizeMode = "all"
)

// NormalizeSummarizeMode は未指定（空文字）を未読モードに正規化するで。
func NormalizeSummarizeMode(mode SummarizeMode) SummarizeMode {
	if mode == SummarizeModeAll {
		return SummarizeModeAll
	}
	return SummarizeModeUnread
}

// SummarizeInput は要約リクエストの入力や。
type SummarizeInput struct {
	ThreadTitle string
	Mode        SummarizeMode
	Posts       []PostInput
}

// Client は管理者が設定した単一ホストの OpenAI 互換 API にだけ接続するクライアントや。
type Client struct {
	endpoint *url.URL
	apiKey   string
	model    string
	timeout  time.Duration
	http     *http.Client
}

// NewClient は Config から専用クライアントを組み立てるで。
// BaseURL が空のときは (nil, nil) を返す（機能無効扱い）。
func NewClient(cfg Config) (*Client, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		return nil, nil
	}
	u, err := url.Parse(rawBase)
	if err != nil {
		return nil, fmt.Errorf("llm: invalid base URL: %w", err)
	}
	if err := validateBaseURL(u); err != nil {
		return nil, err
	}

	endpoint := *u
	endpoint.Path = strings.TrimRight(u.Path, "/") + "/chat/completions"
	endpoint.RawPath = ""

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout: 10 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		// ローカル LLM の prefill は時間がかかることがあるから、応答ヘッダ待ちは
		// 個別に切らず全体タイムアウト (context) で制御するで。
		ResponseHeaderTimeout: 0,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          4,
		// プロキシ環境変数は無効化して接続先制限の迂回を防ぐで。
		Proxy: nil,
	}

	client := &http.Client{
		Transport: &pinnedHostTransport{
			base:    transport,
			allowed: &endpoint,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("%w: too many redirects", ErrBlockedDestination)
			}
			if err := validateAllowedURL(req.URL, &endpoint); err != nil {
				return err
			}
			if endpoint.Scheme == "https" && !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("%w: https downgrade rejected", ErrBlockedDestination)
			}
			return nil
		},
	}

	return &Client{
		endpoint: &endpoint,
		apiKey:   strings.TrimSpace(cfg.APIKey),
		model:    strings.TrimSpace(cfg.Model),
		timeout:  timeout,
		http:     client,
	}, nil
}

func validateBaseURL(u *url.URL) error {
	if u == nil {
		return fmt.Errorf("%w: nil url", ErrBlockedDestination)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: scheme %q", ErrBlockedDestination, u.Scheme)
	}
	if u.Hostname() == "" {
		return fmt.Errorf("%w: empty host", ErrBlockedDestination)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo not allowed", ErrBlockedDestination)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: query or fragment not allowed in base URL", ErrBlockedDestination)
	}
	return nil
}

func validateAllowedURL(u *url.URL, allowed *url.URL) error {
	if u == nil || allowed == nil {
		return fmt.Errorf("%w: nil url", ErrBlockedDestination)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: scheme %q", ErrBlockedDestination, u.Scheme)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo not allowed", ErrBlockedDestination)
	}
	if !sameHostPort(u, allowed) {
		return fmt.Errorf("%w: host mismatch", ErrBlockedDestination)
	}
	return nil
}

func sameHostPort(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	ha, hb := a.Hostname(), b.Hostname()
	if ha == "" || hb == "" || !strings.EqualFold(ha, hb) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

type pinnedHostTransport struct {
	base    http.RoundTripper
	allowed *url.URL
}

func (t *pinnedHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil request", ErrBlockedDestination)
	}
	if err := validateAllowedURL(req.URL, t.allowed); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

const (
	systemPromptUnread = "あなたは掲示板のスレッド未読レスを要約するアシスタントです。与えられたタイトルとレス群の内容だけを根拠に、日本語で要点を簡潔な箇条書きにまとめてください。主な話題・展開・結論や合意事項があれば整理して示し、推測や創作は避けてください。前置きや挨拶は省き、箇条書きのみを出力してください。"
	systemPromptAll    = "あなたは掲示板のスレッド全体を要約するアシスタントです。与えられたタイトルとレス群の内容だけを根拠に、日本語で要点を簡潔な箇条書きにまとめてください。主な話題・展開・結論や合意事項があれば整理して示し、推測や創作は避けてください。前置きや挨拶は省き、箇条書きのみを出力してください。"
)

// SystemPrompt はモードに応じたシステムプロンプトを返すで。
func SystemPrompt(mode SummarizeMode) string {
	if NormalizeSummarizeMode(mode) == SummarizeModeAll {
		return systemPromptAll
	}
	return systemPromptUnread
}

// BuildUserPrompt はタイトルとレス列から LLM へ渡すユーザープロンプトを作るで。
func BuildUserPrompt(input SummarizeInput) string {
	var b strings.Builder
	b.WriteString("スレッドタイトル: ")
	b.WriteString(strings.TrimSpace(input.ThreadTitle))
	if NormalizeSummarizeMode(input.Mode) == SummarizeModeAll {
		b.WriteString("\n\nレス一覧:\n")
	} else {
		b.WriteString("\n\n未読レス一覧:\n")
	}
	for _, p := range input.Posts {
		b.WriteString("\n>>")
		b.WriteString(strconv.Itoa(p.Number))
		name := strings.TrimSpace(p.Name)
		if name != "" {
			b.WriteByte(' ')
			b.WriteString(name)
		}
		b.WriteByte('\n')
		b.WriteString(truncateRunes(p.Body, MaxPostBodyRunes))
		b.WriteByte('\n')
	}
	return b.String()
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == max {
			return s[:i] + "…"
		}
		count++
	}
	return s
}

// Summarize は対象レスを OpenAI 互換 chat completions へ送って要約本文を返すで。
// 返り値のエラー文言には API キーや LLM 応答本文を含めへん。
func (c *Client) Summarize(ctx context.Context, input SummarizeInput) (string, error) {
	if c == nil {
		return "", errors.New("要約機能が設定されとらんで")
	}
	if len(input.Posts) == 0 {
		return "", errors.New("要約対象のレスがあらへんで")
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	payload := chatRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: SystemPrompt(input.Mode)},
			{Role: "user", Content: BuildUserPrompt(input)},
		},
		Stream: false,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("リクエストの作成に失敗したで: %w", err)
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.endpoint.String(), bytes.NewReader(encoded))
	if err != nil {
		return "", fmt.Errorf("リクエストの作成に失敗したで: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, ErrBlockedDestination) {
			return "", fmt.Errorf("%w: 許可されとらん接続先へのリダイレクトを拒否したで", err)
		}
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("LLM の応答がタイムアウトしたで（%s）: %w", c.timeout, context.DeadlineExceeded)
		}
		if errors.Is(reqCtx.Err(), context.Canceled) {
			return "", context.Canceled
		}
		return "", errors.New("LLM サーバーに接続できへんかったわ")
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("LLM API がエラーを返したで（HTTP %d）", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("LLM の応答がタイムアウトしたで（%s）: %w", c.timeout, context.DeadlineExceeded)
		}
		return "", errors.New("LLM の応答を読み取れへんかったわ")
	}
	if len(body) > MaxResponseBytes {
		return "", errors.New("LLM の応答が大きすぎるで")
	}

	var parsed chatResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", errors.New("LLM の応答形式を解釈できへんかったわ")
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("LLM の応答が空やったで")
	}
	summary := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if summary == "" {
		return "", errors.New("LLM の応答が空やったで")
	}
	return summary, nil
}
