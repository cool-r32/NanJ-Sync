package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

const (
	SubjectSignupCode         = "なんJ Sync の招待コードやで"
	SubjectVerifyCode         = "なんJ Sync の確認コードやで"
	SubjectEmailChangedNotice = "なんJ Sync のメールアドレス変更やで"
	SubjectWithdrawConfirm    = "なんJ Sync の退会確認やで"

	defaultDialTimeout = 15 * time.Second
)

// Message は送信するプレーンテキストメール 1 通分。
type Message struct {
	To      string
	Subject string
	Body    string
}

// Sender はメール送信処理のインターフェース。テストでは記録用の偽物に差し替える。
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// SMTPConfig は STARTTLS 送信に使う接続設定。
type SMTPConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
	Timeout  time.Duration
	// TLSConfig はテスト用に自己署名証明書等を差し込む場合だけ使う（通常 nil）。
	TLSConfig *tls.Config
}

// SMTPSender は STARTTLS + AUTH PLAIN でメールを送信する実装。
type SMTPSender struct {
	host      string
	port      int
	user      string
	password  string
	from      string
	timeout   time.Duration
	tlsConfig *tls.Config
}

// NewSMTPSender は SMTPConfig を検証して SMTPSender を返す。
func NewSMTPSender(cfg SMTPConfig) (*SMTPSender, error) {
	host := strings.TrimSpace(cfg.Host)
	user := strings.TrimSpace(cfg.User)
	from := strings.TrimSpace(cfg.From)
	if from == "" {
		from = user
	}
	if host == "" || cfg.Port < 1 || cfg.Port > 65535 || user == "" || cfg.Password == "" || from == "" {
		return nil, errors.New("mailer: incomplete SMTP configuration")
	}
	if strings.ContainsAny(host+user+from, "\r\n") {
		return nil, errors.New("mailer: CR/LF not allowed in SMTP settings")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultDialTimeout
	}
	return &SMTPSender{
		host:      host,
		port:      cfg.Port,
		user:      user,
		password:  cfg.Password,
		from:      from,
		timeout:   timeout,
		tlsConfig: cfg.TLSConfig,
	}, nil
}

// sanitizeStageError は SMTP 応答文（宛先アドレス等を含み得る）や生エラー文言を落とし、
// 段階名とエラー種別・数値ステータスコードだけを含むエラーを返す。
func sanitizeStageError(stage string, err error) error {
	if err == nil {
		return nil
	}
	var tpErr *textproto.Error
	if errors.As(err, &tpErr) {
		return fmt.Errorf("mailer: %s: smtp status %d", stage, tpErr.Code)
	}
	var protoErr textproto.ProtocolError
	if errors.As(err, &protoErr) {
		return fmt.Errorf("mailer: %s: smtp protocol error", stage)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("mailer: %s: %w", stage, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("mailer: %s: %w", stage, context.DeadlineExceeded)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("mailer: %s: network timeout", stage)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("mailer: %s: connection closed", stage)
	}
	var (
		recordErr   tls.RecordHeaderError
		alertErr    tls.AlertError
		unknownAuth x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		certInvalid x509.CertificateInvalidError
		sysRoots    x509.SystemRootsError
	)
	if errors.As(err, &recordErr) ||
		errors.As(err, &alertErr) ||
		errors.As(err, &unknownAuth) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &sysRoots) {
		return fmt.Errorf("mailer: %s: tls error", stage)
	}
	var opErr *net.OpError
	var dnsErr *net.DNSError
	if errors.As(err, &opErr) || errors.As(err, &dnsErr) {
		return fmt.Errorf("mailer: %s: network error", stage)
	}
	return fmt.Errorf("mailer: %s: smtp error", stage)
}

// Send は STARTTLS を必須としてメールを 1 通送信する。
func (s *SMTPSender) Send(ctx context.Context, msg Message) error {
	if s == nil {
		return errors.New("mailer: nil sender")
	}
	raw, to, err := buildRawMessage(s.from, msg)
	if err != nil {
		return err
	}

	dialCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	addr := net.JoinHostPort(s.host, strconv.Itoa(s.port))
	dialer := &net.Dialer{Timeout: s.timeout}
	conn, err := dialer.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return sanitizeStageError("dial smtp", err)
	}
	if deadline, ok := dialCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		_ = conn.Close()
		return sanitizeStageError("new smtp client", err)
	}
	defer client.Close()

	ok, _ := client.Extension("STARTTLS")
	if !ok {
		return errors.New("mailer: server does not support STARTTLS")
	}
	tlsCfg := s.tlsConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{
			ServerName: s.host,
			MinVersion: tls.VersionTLS12,
		}
	} else {
		tlsCfg = tlsCfg.Clone()
		if tlsCfg.ServerName == "" {
			tlsCfg.ServerName = s.host
		}
		if tlsCfg.MinVersion == 0 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
	}
	if err := client.StartTLS(tlsCfg); err != nil {
		return sanitizeStageError("starttls", err)
	}

	auth := smtp.PlainAuth("", s.user, s.password, s.host)
	if err := client.Auth(auth); err != nil {
		return sanitizeStageError("smtp auth", err)
	}
	if err := client.Mail(s.from); err != nil {
		return sanitizeStageError("mail from", err)
	}
	if err := client.Rcpt(to); err != nil {
		return sanitizeStageError("rcpt to", err)
	}
	w, err := client.Data()
	if err != nil {
		return sanitizeStageError("data", err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return sanitizeStageError("write body", err)
	}
	if err := w.Close(); err != nil {
		return sanitizeStageError("close data", err)
	}
	if err := client.Quit(); err != nil {
		return sanitizeStageError("quit", err)
	}
	return nil
}

func buildRawMessage(from string, msg Message) ([]byte, string, error) {
	to := strings.TrimSpace(msg.To)
	if from == "" || to == "" || msg.Subject == "" {
		return nil, "", errors.New("mailer: from, to, and subject are required")
	}
	if strings.ContainsAny(from+to+msg.Subject, "\r\n") {
		return nil, "", errors.New("mailer: CR/LF not allowed in mail headers")
	}

	var buf bytes.Buffer
	buf.WriteString("From: ")
	buf.WriteString(from)
	buf.WriteString("\r\n")
	buf.WriteString("To: ")
	buf.WriteString(to)
	buf.WriteString("\r\n")
	buf.WriteString("Subject: ")
	buf.WriteString(mime.BEncoding.Encode("utf-8", msg.Subject))
	buf.WriteString("\r\n")
	buf.WriteString("MIME-Version: 1.0\r\n")
	buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	buf.WriteString("Content-Transfer-Encoding: quoted-printable\r\n")
	buf.WriteString("\r\n")

	normalizedBody := strings.ReplaceAll(strings.ReplaceAll(msg.Body, "\r\n", "\n"), "\r", "\n")
	qp := quotedprintable.NewWriter(&buf)
	if _, err := qp.Write([]byte(normalizedBody)); err != nil {
		return nil, "", errors.New("mailer: encode body failed")
	}
	if err := qp.Close(); err != nil {
		return nil, "", errors.New("mailer: close body encoder failed")
	}
	return buf.Bytes(), to, nil
}

// GuideURL はリクエストの TLS 有無と Host から案内 URL を組み立てる。
// クエリやコードは含めず、指定パスだけを付ける。Host に改行や空白が混じっていれば空を返す。
func GuideURL(isTLS bool, host, path string) string {
	h := strings.TrimSpace(host)
	if h == "" || strings.ContainsAny(h, " \t\r\n/@\\?#") {
		return ""
	}
	scheme := "http"
	if isTLS {
		scheme = "https"
	}
	return scheme + "://" + h + path
}

// BuildSignupCodeMessage は招待コードメール（プレーンテキスト）を組み立てる。
func BuildSignupCodeMessage(to, code, verifyURL string) Message {
	var b strings.Builder
	b.WriteString("なんJ Sync の新規登録用の招待コードやで。\n\n")
	b.WriteString("招待コード: ")
	b.WriteString(code)
	b.WriteString("\n有効期限: 30分\n")
	if verifyURL != "" {
		b.WriteString("\n入力画面:\n")
		b.WriteString(verifyURL)
		b.WriteString("\n")
	}
	b.WriteString("\nこのコードを請求したのと同じ端末・回線から入力してや。\n")
	b.WriteString("心当たりがなければこのメールは無視してや。\n")
	return Message{
		To:      to,
		Subject: SubjectSignupCode,
		Body:    b.String(),
	}
}

// BuildPasswordResetCodeMessage はパスワード再設定の確認コードメールを組み立てる。
func BuildPasswordResetCodeMessage(to, code string) Message {
	body := fmt.Sprintf(
		"なんJ Sync のパスワード再設定用の確認コードやで。\n\n確認コード: %s\n有効期限: 30分\n\n心当たりがなければこのメールは無視してや。\n",
		code,
	)
	return Message{
		To:      to,
		Subject: SubjectVerifyCode,
		Body:    body,
	}
}

// BuildEmailChangeCodeMessage はメールアドレス変更の確認コードメールを組み立てる。
func BuildEmailChangeCodeMessage(to, code string) Message {
	body := fmt.Sprintf(
		"なんJ Sync のメールアドレス変更用の確認コードやで。\n\n確認コード: %s\n有効期限: 30分\n\n心当たりがなければこのメールは無視してや。\n",
		code,
	)
	return Message{
		To:      to,
		Subject: SubjectVerifyCode,
		Body:    body,
	}
}

// BuildEmailChangedNoticeMessage はメールアドレス変更完了後に旧アドレスへ送る通知メール。
// 変更があった事実だけを伝え、コードは入れない。
func BuildEmailChangedNoticeMessage(to string) Message {
	return Message{
		To:      to,
		Subject: SubjectEmailChangedNotice,
		Body:    "なんJ Sync に登録されとるメールアドレスが変更されたで。\n",
	}
}

// WithdrawConfirmURL はセルフ退会確認画面の URL を組み立てる。
// トークンに改行や空白が混入していないことも検査し、不正なら空を返す。
func WithdrawConfirmURL(isTLS bool, host, rawToken string) string {
	tok := strings.TrimSpace(rawToken)
	if tok == "" || strings.ContainsAny(tok, " \t\r\n&?#/") {
		return ""
	}
	base := GuideURL(isTLS, host, "/withdraw/confirm")
	if base == "" {
		return ""
	}
	return base + "?token=" + tok
}

// BuildWithdrawConfirmMessage はセルフ退会確認 URL を含むメール（プレーンテキスト）を組み立てる。
func BuildWithdrawConfirmMessage(to, username, confirmURL string) Message {
	var b strings.Builder
	b.WriteString("なんJ Sync のセルフ退会（アカウント削除）確認メールやで。\n\n")
	if username != "" {
		b.WriteString("対象ユーザー: ")
		b.WriteString(username)
		b.WriteString("\n")
	}
	b.WriteString("有効期限: 30分\n")
	if confirmURL != "" {
		b.WriteString("\n退会を確定する確認画面:\n")
		b.WriteString(confirmURL)
		b.WriteString("\n")
	}
	b.WriteString("\nURL を開いただけでは退会は確定せえへん。確認画面で確定ボタンを押したときだけ実行されるで。\n")
	b.WriteString("退会しても、退会前に記録された読み込み履歴・書き込み履歴・同期ログはサーバー側のログとして残るで。\n")
	b.WriteString("心当たりがなければこのメールは無視してや。\n")
	return Message{
		To:      to,
		Subject: SubjectWithdrawConfirm,
		Body:    b.String(),
	}
}
