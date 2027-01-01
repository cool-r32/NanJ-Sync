package mailer

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestBuildMessagesAndGuideURL(t *testing.T) {
	if got := GuideURL(false, "example.local:8081", "/signup/verify"); got != "http://example.local:8081/signup/verify" {
		t.Errorf("GuideURL(http) = %q", got)
	}
	if got := GuideURL(true, "example.com", "/signup/verify"); got != "https://example.com/signup/verify" {
		t.Errorf("GuideURL(https) = %q", got)
	}
	for _, bad := range []string{"", "a\r\nb", "evil.example/foo", "host name", "evil.example?a=1", "evil.example#frag"} {
		if got := GuideURL(false, bad, "/signup/verify"); got != "" {
			t.Errorf("GuideURL(%q) = %q, want empty", bad, got)
		}
	}

	signupMsg := BuildSignupCodeMessage("alice@example.com", "123456", "http://example.local/signup/verify")
	if signupMsg.Subject != SubjectSignupCode {
		t.Errorf("signup subject = %q", signupMsg.Subject)
	}
	for _, want := range []string{"123456", "30分", "http://example.local/signup/verify", "無視"} {
		if !strings.Contains(signupMsg.Body, want) {
			t.Errorf("signup body missing %q: %s", want, signupMsg.Body)
		}
	}
	if strings.Contains(signupMsg.Body, "/signup/verify?code=") {
		t.Errorf("signup URL must not include code")
	}

	resetMsg := BuildPasswordResetCodeMessage("alice@example.com", "654321")
	if resetMsg.Subject != SubjectVerifyCode {
		t.Errorf("reset subject = %q", resetMsg.Subject)
	}
	for _, want := range []string{"654321", "30分", "無視"} {
		if !strings.Contains(resetMsg.Body, want) {
			t.Errorf("reset body missing %q", want)
		}
	}

	changeMsg := BuildEmailChangeCodeMessage("new@example.com", "111222")
	if changeMsg.Subject != SubjectVerifyCode {
		t.Errorf("change subject = %q", changeMsg.Subject)
	}
	for _, want := range []string{"111222", "30分", "無視"} {
		if !strings.Contains(changeMsg.Body, want) {
			t.Errorf("change body missing %q", want)
		}
	}

	noticeMsg := BuildEmailChangedNoticeMessage("old@example.com")
	if noticeMsg.Subject != SubjectEmailChangedNotice {
		t.Errorf("notice subject = %q", noticeMsg.Subject)
	}
	if strings.Contains(noticeMsg.Body, "コード") {
		t.Errorf("email-changed notice must not mention a code: %s", noticeMsg.Body)
	}

	confirmURL := WithdrawConfirmURL(true, "example.com", "abcdef0123456789")
	if confirmURL != "https://example.com/withdraw/confirm?token=abcdef0123456789" {
		t.Errorf("WithdrawConfirmURL = %q", confirmURL)
	}
	for _, bad := range []string{"", "tok\r\nb", "tok&x=1", "tok/path"} {
		if got := WithdrawConfirmURL(true, "example.com", bad); got != "" {
			t.Errorf("WithdrawConfirmURL(%q) = %q, want empty", bad, got)
		}
	}
	withdrawMsg := BuildWithdrawConfirmMessage("alice@example.com", "alice", confirmURL)
	if withdrawMsg.Subject != SubjectWithdrawConfirm {
		t.Errorf("withdraw subject = %q", withdrawMsg.Subject)
	}
	for _, want := range []string{"alice", "30分", confirmURL, "開いただけでは退会は確定せえへん", "ログとして残るで", "無視"} {
		if !strings.Contains(withdrawMsg.Body, want) {
			t.Errorf("withdraw body missing %q: %s", want, withdrawMsg.Body)
		}
	}
}

func TestBuildRawMessageRejectsHeaderInjection(t *testing.T) {
	if _, _, err := buildRawMessage("from@example.com", Message{
		To:      "to@example.com\r\nBcc: evil@example.com",
		Subject: "ok",
		Body:    "hello",
	}); err == nil {
		t.Fatal("expected error on CR/LF in To header")
	}
	if _, _, err := buildRawMessage("from@example.com", Message{
		To:      "to@example.com",
		Subject: "sub\nInjected: yes",
		Body:    "hello",
	}); err == nil {
		t.Fatal("expected error on LF in Subject header")
	}
}

func selfSignedTLSConfig(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return &tls.Config{Certificates: []tls.Certificate{cert}}, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"}
}

func TestSMTPSenderSTARTTLSAndAuth(t *testing.T) {
	serverTLS, clientTLS := selfSignedTLSConfig(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	type captured struct {
		startTLS bool
		authLine string
		mailFrom string
		rcptTo   string
		data     string
	}
	done := make(chan captured, 1)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var cap captured
		rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
		writeLine := func(s string) {
			_, _ = rw.WriteString(s + "\r\n")
			_ = rw.Flush()
		}
		writeLine("220 localhost ESMTP test")
		for {
			line, err := rw.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			upper := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(upper, "EHLO "):
				if !cap.startTLS {
					writeLine("250-localhost")
					writeLine("250 STARTTLS")
				} else {
					writeLine("250-localhost")
					writeLine("250 AUTH PLAIN")
				}
			case upper == "STARTTLS":
				writeLine("220 Ready to start TLS")
				tlsConn := tls.Server(conn, serverTLS)
				if err := tlsConn.Handshake(); err != nil {
					return
				}
				conn = tlsConn
				rw = bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
				cap.startTLS = true
			case strings.HasPrefix(upper, "AUTH PLAIN "):
				cap.authLine = line[len("AUTH PLAIN "):]
				writeLine("235 Authentication succeeded")
			case strings.HasPrefix(upper, "MAIL FROM:"):
				cap.mailFrom = line
				writeLine("250 OK")
			case strings.HasPrefix(upper, "RCPT TO:"):
				cap.rcptTo = line
				writeLine("250 OK")
			case upper == "DATA":
				writeLine("354 End data with <CR><LF>.<CR><LF>")
				var body strings.Builder
				for {
					dl, err := rw.ReadString('\n')
					if err != nil {
						return
					}
					if dl == ".\r\n" {
						break
					}
					body.WriteString(dl)
				}
				cap.data = body.String()
				writeLine("250 OK")
			case upper == "QUIT":
				writeLine("221 Bye")
				done <- cap
				return
			default:
				writeLine("500 Unrecognized")
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := net.LookupPort("tcp", portStr)
	sender, err := NewSMTPSender(SMTPConfig{
		Host:      host,
		Port:      port,
		User:      "noreply@example.com",
		Password:  "app-secret-pass",
		From:      "noreply@example.com",
		TLSConfig: clientTLS,
	})
	if err != nil {
		t.Fatalf("NewSMTPSender: %v", err)
	}

	msg := BuildSignupCodeMessage("alice@example.com", "778899", "http://example.local/signup/verify")
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}

	got := <-done
	if !got.startTLS {
		t.Fatal("STARTTLS was not used")
	}
	wantAuth := base64.StdEncoding.EncodeToString([]byte("\x00noreply@example.com\x00app-secret-pass"))
	if got.authLine != wantAuth {
		t.Errorf("AUTH PLAIN = %q, want %q", got.authLine, wantAuth)
	}
	if !strings.Contains(got.mailFrom, "noreply@example.com") {
		t.Errorf("MAIL FROM = %q", got.mailFrom)
	}
	if !strings.Contains(got.rcptTo, "alice@example.com") {
		t.Errorf("RCPT TO = %q", got.rcptTo)
	}

	parsed, err := mail.ReadMessage(strings.NewReader(got.data))
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	dec := new(mime.WordDecoder)
	subj, err := dec.DecodeHeader(parsed.Header.Get("Subject"))
	if err != nil || subj != SubjectSignupCode {
		t.Errorf("decoded Subject = %q (err=%v), want %q", subj, err, SubjectSignupCode)
	}
	bodyBytes, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	if err != nil {
		t.Fatalf("decode qp body: %v", err)
	}
	if !strings.Contains(string(bodyBytes), "778899") {
		t.Errorf("decoded body missing code: %s", string(bodyBytes))
	}
}

func startFakeSMTPWithFailure(t *testing.T, serverTLS *tls.Config, failAt, failLine string) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
		writeLine := func(s string) {
			_, _ = rw.WriteString(s + "\r\n")
			_ = rw.Flush()
		}
		startedTLS := false
		writeLine("220 localhost ESMTP test")
		for {
			line, err := rw.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			upper := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(upper, "EHLO "):
				if !startedTLS {
					writeLine("250-localhost")
					writeLine("250 STARTTLS")
				} else {
					writeLine("250-localhost")
					writeLine("250 AUTH PLAIN")
				}
			case upper == "STARTTLS":
				writeLine("220 Ready to start TLS")
				tlsConn := tls.Server(conn, serverTLS)
				if err := tlsConn.Handshake(); err != nil {
					return
				}
				conn = tlsConn
				rw = bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
				startedTLS = true
			case strings.HasPrefix(upper, "AUTH PLAIN "):
				if failAt == "auth" {
					writeLine(failLine)
					return
				}
				writeLine("235 Authentication succeeded")
			case strings.HasPrefix(upper, "MAIL FROM:"):
				if failAt == "mail" {
					writeLine(failLine)
					return
				}
				writeLine("250 OK")
			case strings.HasPrefix(upper, "RCPT TO:"):
				if failAt == "rcpt" {
					writeLine(failLine)
					return
				}
				writeLine("250 OK")
			case upper == "DATA":
				if failAt == "data" {
					writeLine(failLine)
					return
				}
				writeLine("354 End data with <CR><LF>.<CR><LF>")
				for {
					dl, err := rw.ReadString('\n')
					if err != nil {
						return
					}
					if dl == ".\r\n" {
						break
					}
				}
				if failAt == "close_data" {
					writeLine(failLine)
					return
				}
				writeLine("250 OK")
			case upper == "QUIT":
				writeLine("221 Bye")
				return
			default:
				writeLine("500 Unrecognized")
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := net.LookupPort("tcp", portStr)
	return host, port
}

func TestSMTPSenderSanitizesSMTPErrors(t *testing.T) {
	serverTLS, clientTLS := selfSignedTLSConfig(t)
	cases := []struct {
		name      string
		failAt    string
		failLine  string
		wantParts []string
		noLeak    []string
	}{
		{
			name:      "auth failure omits sender address and message",
			failAt:    "auth",
			failLine:  "535 5.7.8 Bad credentials for noreply@example.com",
			wantParts: []string{"smtp auth", "smtp status 535"},
			noLeak:    []string{"noreply@example.com", "Bad credentials"},
		},
		{
			name:      "mail from failure omits sender address and message",
			failAt:    "mail",
			failLine:  "553 <noreply@example.com> sender rejected",
			wantParts: []string{"mail from", "smtp status 553"},
			noLeak:    []string{"noreply@example.com", "sender rejected"},
		},
		{
			name:      "rcpt to failure omits recipient address and message",
			failAt:    "rcpt",
			failLine:  "550 5.1.1 <secret-recipient@example.com>: User unknown",
			wantParts: []string{"rcpt to", "smtp status 550"},
			noLeak:    []string{"secret-recipient@example.com", "User unknown"},
		},
		{
			name:      "data failure omits recipient address and message",
			failAt:    "data",
			failLine:  "554 Transaction failed for secret-recipient@example.com",
			wantParts: []string{"data", "smtp status 554"},
			noLeak:    []string{"secret-recipient@example.com", "Transaction failed"},
		},
		{
			name:      "close data failure omits recipient address and message",
			failAt:    "close_data",
			failLine:  "554 5.7.1 Message to secret-recipient@example.com rejected",
			wantParts: []string{"close data", "smtp status 554"},
			noLeak:    []string{"secret-recipient@example.com", "rejected"},
		},
		{
			name:      "malformed protocol line omits raw line",
			failAt:    "rcpt",
			failLine:  "MALFORMED secret-recipient@example.com",
			wantParts: []string{"rcpt to", "smtp protocol error"},
			noLeak:    []string{"secret-recipient@example.com", "MALFORMED"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host, port := startFakeSMTPWithFailure(t, serverTLS, tc.failAt, tc.failLine)
			sender, err := NewSMTPSender(SMTPConfig{
				Host:      host,
				Port:      port,
				User:      "noreply@example.com",
				Password:  "app-secret-pass",
				From:      "noreply@example.com",
				TLSConfig: clientTLS,
			})
			if err != nil {
				t.Fatalf("NewSMTPSender: %v", err)
			}
			msg := BuildSignupCodeMessage("secret-recipient@example.com", "123456", "http://example.local/signup/verify")
			err = sender.Send(context.Background(), msg)
			if err == nil {
				t.Fatalf("expected error for failAt=%s", tc.failAt)
			}
			errStr := err.Error()
			for _, want := range tc.wantParts {
				if !strings.Contains(errStr, want) {
					t.Errorf("error %q missing %q", errStr, want)
				}
			}
			for _, leak := range tc.noLeak {
				if strings.Contains(errStr, leak) {
					t.Errorf("error %q leaked %q", errStr, leak)
				}
			}
		})
	}
}

func TestSanitizeStageErrorKinds(t *testing.T) {
	if sanitizeStageError("rcpt to", nil) != nil {
		t.Fatal("nil error must stay nil")
	}
	if err := sanitizeStageError("dial smtp", context.Canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled error = %v, want errors.Is(context.Canceled)", err)
	}
	if err := sanitizeStageError("dial smtp", context.DeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("deadline error = %v, want errors.Is(context.DeadlineExceeded)", err)
	}
	if err := sanitizeStageError("rcpt to", io.EOF); err.Error() != "mailer: rcpt to: connection closed" {
		t.Errorf("EOF error = %q", err.Error())
	}
	if err := sanitizeStageError("starttls", tls.AlertError(42)); err.Error() != "mailer: starttls: tls error" {
		t.Errorf("tls alert error = %q", err.Error())
	}
	if err := sanitizeStageError("starttls", x509.UnknownAuthorityError{}); err.Error() != "mailer: starttls: tls error" {
		t.Errorf("x509 error = %q", err.Error())
	}
	opErr := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("refused secret@example.com")}
	if err := sanitizeStageError("dial smtp", opErr); err.Error() != "mailer: dial smtp: network error" {
		t.Errorf("net.OpError = %q", err.Error())
	}
	tpErr := &textproto.Error{Code: 550, Msg: "5.1.1 <secret@example.com> no such user"}
	if err := sanitizeStageError("rcpt to", tpErr); err.Error() != "mailer: rcpt to: smtp status 550" {
		t.Errorf("textproto.Error = %q", err.Error())
	}
	rawErr := errors.New("leak secret@example.com")
	if err := sanitizeStageError("rcpt to", rawErr); err.Error() != "mailer: rcpt to: smtp error" {
		t.Errorf("raw fallback error = %q", err.Error())
	}
}
