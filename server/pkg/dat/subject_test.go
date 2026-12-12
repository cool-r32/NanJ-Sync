package dat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLocationSubjectURL(t *testing.T) {
	loc, ok := ParseThreadURL("https://egg.5ch.io/test/read.cgi/software/1740123456/")
	if !ok {
		t.Fatal("ParseThreadURL should succeed for a read.cgi URL")
	}
	if got := loc.SubjectURL(); got != "https://egg.5ch.io/software/subject.txt" {
		t.Fatalf("SubjectURL = %q", got)
	}
}

func TestThreadURLBuildsCanonicalForm(t *testing.T) {
	got, ok := ThreadURL("https://egg.5ch.io/test/read.cgi/software/1740123456/", "1740999999")
	if !ok {
		t.Fatal("ThreadURL should succeed for a read.cgi source URL")
	}
	// プレフィックス（/test）はソース URL から継承されて、正規形式は
	// スラッシュで終わるんや — ChMate が送る形やで。
	if got != "https://egg.5ch.io/test/read.cgi/software/1740999999/" {
		t.Fatalf("ThreadURL = %q", got)
	}

	// 末尾スラッシュの無いソース URL でも同じように動くで。
	got, ok = ThreadURL("https://egg.5ch.io/test/read.cgi/software/1740123456", "1740999999")
	if !ok || got != "https://egg.5ch.io/test/read.cgi/software/1740999999/" {
		t.Fatalf("ThreadURL (no trailing slash) = %q, ok=%v", got, ok)
	}

	// ソースキーの後の表示サフィックス（"/l50"）は引き継がれへん：
	// 正規形式はキーで終わるんや。
	got, ok = ThreadURL("https://egg.5ch.io/test/read.cgi/software/1740123456/l50", "1740999999")
	if !ok || got != "https://egg.5ch.io/test/read.cgi/software/1740999999/" {
		t.Fatalf("ThreadURL (with suffix) = %q, ok=%v", got, ok)
	}

	if _, ok := ThreadURL("https://example.com/not-a-thread", "123"); ok {
		t.Fatal("ThreadURL should fail for a non read.cgi URL")
	}
	if _, ok := ThreadURL("https://egg.5ch.io/test/read.cgi/software/1740123456/", ""); ok {
		t.Fatal("ThreadURL should fail for an empty key")
	}
}

func TestParseSubject(t *testing.T) {
	raw := toSJIS(t, "1740123456.dat<>普通のスレタイ (512)\r\n"+
		"1740200000.dat<>括弧（全角）と (半角) を含むスレ (42)\n"+
		"1740300000.dat<>区切り<>を含むスレタイ (7)\n"+
		"1740400000.dat<>レス数が取れないスレ\n"+
		"1740500000.dat<>末尾が数字でない括弧 (abc)\n"+
		"区切りなしの壊れた行\n"+
		"\n")

	threads := ParseSubject(raw)
	if len(threads) != 5 {
		t.Fatalf("threads = %d, want 5 (broken line skipped): %+v", len(threads), threads)
	}

	if threads[0].Key != "1740123456" || threads[0].Title != "普通のスレタイ" || threads[0].Count != 512 {
		t.Fatalf("thread[0] = %+v, want key/title/count parsed", threads[0])
	}
	// 件数は末尾の " (NNN)" だけや；タイトル内の括弧は生き残るで。
	if threads[1].Title != "括弧（全角）と (半角) を含むスレ" || threads[1].Count != 42 {
		t.Fatalf("thread[1] = %+v, want inner parens kept in the title", threads[1])
	}
	// タイトル内の "<>" は生き残るで：分割は最初の区切りだけや。
	if threads[2].Title != "区切り<>を含むスレタイ" || threads[2].Count != 7 {
		t.Fatalf("thread[2] = %+v, want <> kept in the title", threads[2])
	}
	// 末尾の件数が無いんや：件数は 0 のままで、残り全部が
	// タイトルやで。
	if threads[3].Title != "レス数が取れないスレ" || threads[3].Count != 0 {
		t.Fatalf("thread[3] = %+v, want count 0", threads[3])
	}
	if threads[4].Title != "末尾が数字でない括弧 (abc)" || threads[4].Count != 0 {
		t.Fatalf("thread[4] = %+v, want non-numeric parens kept in the title", threads[4])
	}
}

func TestSubjectThreadCreatedAtAndMomentum(t *testing.T) {
	thread := SubjectThread{Key: "1740123456", Title: "x", Count: 100}
	created, ok := thread.CreatedAt()
	if !ok {
		t.Fatal("CreatedAt should parse a numeric key")
	}
	if created.Unix() != 1740123456 {
		t.Fatalf("CreatedAt = %v, want unix 1740123456", created)
	}

	// ちょうど10日後や：100レス / 10日 = 10/日 やで。
	momentum, ok := thread.Momentum(created.Add(10 * 24 * time.Hour))
	if !ok || momentum != 10 {
		t.Fatalf("Momentum = %v (ok=%v), want 10", momentum, ok)
	}

	bad := SubjectThread{Key: "not-a-key", Count: 3}
	if _, ok := bad.CreatedAt(); ok {
		t.Fatal("CreatedAt should fail for a non-numeric key")
	}
	if _, ok := bad.Momentum(time.Now()); ok {
		t.Fatal("Momentum should fail for a non-numeric key")
	}
}

func TestFetchSubject(t *testing.T) {
	body := toSJIS(t, "1740123456.dat<>取得テストスレ (33)\n1740200000.dat<>二つ目 (4)\n")
	var gotUA, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotPath = r.URL.Path
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	loc, ok := ParseThreadURL(srv.URL + "/test/read.cgi/software/1740123456/")
	if !ok {
		t.Fatal("ParseThreadURL should succeed")
	}
	threads, err := FetchSubject(context.Background(), srv.Client(), "", loc)
	if err != nil {
		t.Fatalf("FetchSubject: %v", err)
	}
	if gotPath != "/software/subject.txt" {
		t.Fatalf("request path = %q, want /software/subject.txt", gotPath)
	}
	if gotUA != DefaultUserAgent {
		t.Fatalf("User-Agent = %q, want the Monazilla default", gotUA)
	}
	if len(threads) != 2 || threads[0].Title != "取得テストスレ" || threads[0].Count != 33 {
		t.Fatalf("threads = %+v", threads)
	}
}

func TestFetchSubjectForbiddenAndNotFound(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{
		{http.StatusForbidden, ErrForbidden},
		{http.StatusNotFound, ErrNotFound},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		loc, ok := ParseThreadURL(srv.URL + "/test/read.cgi/software/1740123456/")
		if !ok {
			t.Fatal("ParseThreadURL should succeed")
		}
		_, err := FetchSubject(context.Background(), srv.Client(), "", loc)
		if !errors.Is(err, tc.want) {
			t.Fatalf("status %d: err = %v, want %v", tc.status, err, tc.want)
		}
		srv.Close()
	}
}

func TestServiceFetchSubjectRejectsBadURL(t *testing.T) {
	svc := NewService(nil)
	_, err := svc.FetchSubject(context.Background(), "https://example.com/not-a-thread")
	if err == nil {
		t.Fatal("FetchSubject should fail for a URL with no board")
	}
	if !strings.Contains(err.Error(), "cannot derive board") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseSubjectUnescapesHTMLEntities(t *testing.T) {
	// subject.txt のタイトルは &gt; や数値文字参照を含むで
	// （Shift_JIS に無い絵文字・異体字や）。板ページで
	// そのまま見えたら文字化けやから、パース時に戻すんや。
	raw := toSJIS(t, "1740123456.dat<>好きなギャグで&gt;&gt;1000行こう (512)\n"+
		"1740200000.dat<>&#128566;この絵文字と&#22826;の字 (42)\n"+
		"1740300000.dat<>A&amp;B (7)\n")
	threads := ParseSubject(raw)
	if len(threads) != 3 {
		t.Fatalf("threads = %d, want 3", len(threads))
	}
	if got := threads[0].Title; got != "好きなギャグで>>1000行こう" {
		t.Fatalf("title[0] = %q", got)
	}
	if got := threads[1].Title; got != "\U0001F636この絵文字と\u592aの字" {
		t.Fatalf("title[1] = %q", got)
	}
	if got := threads[2].Title; got != "A&B" {
		t.Fatalf("title[2] = %q", got)
	}
}
