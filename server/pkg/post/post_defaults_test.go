package post

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
)

func makeResponse(status int, body []byte, loc string) *http.Response {
	h := make(http.Header)
	if loc != "" {
		h.Set("Location", loc)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func sjisBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("sjis encode: %v", err)
	}
	return b
}

func eucBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := japanese.EUCJP.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("euc encode: %v", err)
	}
	return b
}

func TestPostDefaultMetaAcrossConfirmation5ch(t *testing.T) {
	step := 0
	svc := NewEphemeralService()
	svc.Client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			step++
			if step == 1 {
				page := `<html><head><title>■ 書き込み確認 ■</title></head><body>` +
					`<form method="post" action="https://eagle.5ch.io/test/bbs.cgi">` +
					`<input type="hidden" name="FROM" value="コテハン">` +
					`<input type="hidden" name="mail" value="sage">` +
					`<input type="hidden" name="MESSAGE" value="本文やで">` +
					`<input type="submit" name="submit" value="書き込む">` +
					`</form></body></html>`
				return makeResponse(http.StatusOK, sjisBytes(t, page), ""), nil
			}
			return makeResponse(http.StatusOK, sjisBytes(t, `<html><head><title>書きこみました</title></head><body>書きこみました。</body></html>`), ""), nil
		}),
	}

	ctx := context.Background()
	res1, err := svc.PostWithOptions(ctx, "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/", "コテハン", "sage", "本文やで", PostOptions{
		StrictCredentials: true,
		NoUplift:          true,
		NoDonguri:         true,
		DefaultAction:     "save_thread",
	})
	if err != nil {
		t.Fatalf("PostWithOptions: %v", err)
	}
	if res1.Kind != KindConfirmation || res1.Confirmation == nil {
		t.Fatalf("expected KindConfirmation, got %+v", res1)
	}
	if res1.PostedName != "コテハン" || res1.PostedMail != "sage" || res1.DefaultAction != "save_thread" {
		t.Fatalf("confirm meta mismatch: %+v", res1)
	}

	res2, err := svc.ConfirmPost(ctx, res1.Confirmation.Token)
	if err != nil {
		t.Fatalf("ConfirmPost: %v", err)
	}
	if res2.Kind != KindSuccess {
		t.Fatalf("expected KindSuccess, got %+v", res2)
	}
	if res2.PostedName != "コテハン" || res2.PostedMail != "sage" || res2.DefaultAction != "save_thread" {
		t.Fatalf("confirmed meta mismatch: %+v", res2)
	}
}

func TestPostDefaultMetaAcrossConfirmationJBBS(t *testing.T) {
	step := 0
	svc := NewEphemeralService()
	svc.Client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			step++
			if step == 1 {
				page := `<html><head><title>書き込み確認</title></head><body><!-- 2ch_X:cookie -->` +
					`<form method="post" action="https://jbbs.shitaraba.net/bbs/write.cgi/sports/12345/1700000002/">` +
					`<input type="hidden" name="NAME" value="JBBS名">` +
					`<input type="hidden" name="MAIL" value="sage">` +
					`<input type="hidden" name="MESSAGE" value="本文やで">` +
					`<input type="submit" name="submit" value="書き込む">` +
					`</form></body></html>`
				return makeResponse(http.StatusOK, eucBytes(t, page), ""), nil
			}
			return makeResponse(http.StatusOK, eucBytes(t, `<html><head><title>書きこみました</title></head><body><!-- 2ch_X:true -->書きこみました</body></html>`), ""), nil
		}),
	}

	ctx := context.Background()
	res1, err := svc.PostWithOptions(ctx, "https://jbbs.shitaraba.net/bbs/read.cgi/sports/12345/1700000002/", "JBBS名", "sage", "本文やで", PostOptions{
		DefaultAction: "save_board",
	})
	if err != nil {
		t.Fatalf("PostWithOptions JBBS: %v", err)
	}
	if res1.Kind != KindConfirmation || res1.Confirmation == nil {
		t.Fatalf("expected JBBS KindConfirmation, got %+v", res1)
	}
	res2, err := svc.ConfirmPost(ctx, res1.Confirmation.Token)
	if err != nil {
		t.Fatalf("ConfirmPost JBBS: %v", err)
	}
	if res2.Kind != KindSuccess {
		t.Fatalf("expected JBBS KindSuccess, got %+v", res2)
	}
	if res2.PostedName != "JBBS名" || res2.PostedMail != "sage" || res2.DefaultAction != "save_board" {
		t.Fatalf("JBBS confirmed meta mismatch: %+v", res2)
	}
}

func TestPostDefaultMetaAcrossConfirmationNewThread(t *testing.T) {
	step := 0
	const boardURL = "https://eagle.5ch.io/livejupiter/"
	const newThreadURL = "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000999/"
	svc := NewEphemeralService()
	svc.Client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			step++
			switch step {
			case 1:
				page := `<html><body><form method="post" action="https://eagle.5ch.io/test/bbs.cgi">` +
					`<input type="text" name="subject"><input type="text" name="FROM"><input type="text" name="mail">` +
					`<textarea name="MESSAGE"></textarea><input type="submit" name="submit" value="新規スレッド作成">` +
					`</form></body></html>`
				return makeResponse(http.StatusOK, sjisBytes(t, page), ""), nil
			case 2:
				page := `<html><head><title>■ 書き込み確認 ■</title></head><body>` +
					`<form method="post" action="https://eagle.5ch.io/test/bbs.cgi">` +
					`<input type="hidden" name="subject" value="新スレ">` +
					`<input type="hidden" name="FROM" value="スレ主">` +
					`<input type="hidden" name="mail" value="">` +
					`<input type="hidden" name="MESSAGE" value=">>1本文">` +
					`<input type="submit" name="submit" value="書き込む">` +
					`</form></body></html>`
				return makeResponse(http.StatusOK, sjisBytes(t, page), ""), nil
			default:
				page := `<html><head><title>書きこみました</title></head><body>書きこみました <a href="/test/read.cgi/livejupiter/1700000999/">スレ</a></body></html>`
				return makeResponse(http.StatusOK, sjisBytes(t, page), ""), nil
			}
		}),
	}

	ctx := context.Background()
	res1, err := svc.CreateThread(ctx, boardURL, "新スレ", "スレ主", "", ">>1本文", PostOptions{
		StrictCredentials: true,
		NoUplift:          true,
		NoDonguri:         true,
		DefaultAction:     "save_thread",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if res1.Kind != KindConfirmation || res1.Confirmation == nil {
		t.Fatalf("expected KindConfirmation, got %+v", res1)
	}
	res2, err := svc.ConfirmNewThread(ctx, res1.Confirmation.Token)
	if err != nil {
		t.Fatalf("ConfirmNewThread: %v", err)
	}
	if res2.Kind != KindSuccess || !strings.HasPrefix(res2.ThreadURL, newThreadURL) {
		t.Fatalf("unexpected ConfirmNewThread result: %+v", res2)
	}
	if res2.PostedName != "スレ主" || res2.PostedMail != "" || res2.BoardURL != boardURL || res2.DefaultAction != "save_thread" {
		t.Fatalf("newthread confirmed meta mismatch: %+v", res2)
	}
}
