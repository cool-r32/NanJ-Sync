package dat

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
)

// failRoundTripper は呼ばれたら即テストを落とすやつや:
// FetchCached がネットワークに触れてへんことの証明に使うで。
type failRoundTripper struct{ t *testing.T }

func (f failRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	f.t.Fatal("FetchCached must not touch the network")
	return nil, errors.New("must not be called")
}

func TestFetchCached(t *testing.T) {
	ctx := context.Background()
	cache, err := OpenCache(filepath.Join(t.TempDir(), "dat_cache.db"))
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	threadURL := "https://example.com/test/read.cgi/board/100/"
	body := toSJIS(t, "名無し<>sage<>2026/12/04(金) 20:15:30 ID:aaaa<>キャッシュの本文<>\n名無し<>sage<>2026/12/04(金) 20:16:30 ID:bbbb<>2レス目<>\n")
	if err := cache.Put(ctx, threadURL, body, "", SourceDat); err != nil {
		t.Fatalf("Put: %v", err)
	}

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{Transport: failRoundTripper{t}}
	result, found, err := svc.FetchCached(ctx, threadURL)
	if err != nil {
		t.Fatalf("FetchCached: %v", err)
	}
	if !found {
		t.Fatal("FetchCached found = false, want true (cached)")
	}
	if result == nil || !result.FromCache {
		t.Fatalf("FetchCached result = %+v, want FromCache true", result)
	}
	if len(result.Thread.Posts) != 2 {
		t.Fatalf("posts = %d, want 2", len(result.Thread.Posts))
	}
	if got := result.Thread.Posts[0].Body; got != "キャッシュの本文" {
		t.Fatalf("post 1 body = %q, want キャッシュの本文", got)
	}

	// キャッシュが無かったら未ヒットや (Fetch に落とす合図や)。
	result, found, err = svc.FetchCached(ctx, "https://example.com/test/read.cgi/board/999/")
	if err != nil || found || result != nil {
		t.Fatalf("FetchCached (miss) = %+v, %v, %v; want nil, false, nil", result, found, err)
	}

	// キャッシュ自体が無かったら未ヒットや。
	bare := &Fetcher{}
	if _, found, err := bare.FetchCached(ctx, threadURL); err != nil || found {
		t.Fatalf("FetchCached (no cache) = %v, %v; want false, nil", found, err)
	}
}

func TestFetchCachedShitaraba(t *testing.T) {
	ctx := context.Background()
	cache, err := OpenCache(filepath.Join(t.TempDir(), "dat_cache.db"))
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	threadURL := "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"
	body := toEUCJP(t, "1<>名無し<>sage<>2026/12/04(金) 20:15:30<>したらばの本文<>テストスレ<>AbCdEfGh\n")
	if err := cache.Put(ctx, threadURL, body, "", SourceRawmode); err != nil {
		t.Fatalf("Put: %v", err)
	}

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{Transport: failRoundTripper{t}}
	result, found, err := svc.FetchCached(ctx, threadURL)
	if err != nil || !found {
		t.Fatalf("FetchCached (shitaraba) = %v, %v; want found", err, found)
	}
	if len(result.Thread.Posts) != 1 || result.Thread.Posts[0].Body != "したらばの本文" {
		t.Fatalf("posts = %+v, want 1 post with したらばの本文", result.Thread.Posts)
	}
}
