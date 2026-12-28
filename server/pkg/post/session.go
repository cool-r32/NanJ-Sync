package post

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

// authSession は UPLIFT / どんぐり 共通のセッション状態機械である。
// 単一フライトログイン・TTL キャッシュ・失敗バックオフ・遅延拒否応答からの
// 保護をまとめて管理する。白箱テスト互換のため Uplift / Donguri に匿名埋め込みする。
type authSession struct {
	// テスト用の継ぎ目（時計とペーシングの調整用）。
	now          func() time.Time
	sessionTTL   time.Duration
	loginBackoff time.Duration

	mu            sync.Mutex
	token         string
	tokenAt       time.Time
	retryAfter    time.Time     // この瞬間まではログイン試行を行わない
	loginInflight chan struct{} // ログイン I/O 中に mu を握りっぱなしにしないための待機チャネル
}

func computeLoginBudget(ctx context.Context, maxTimeout, reserve time.Duration, errBudget error) (context.Context, context.CancelFunc, error) {
	timeout := maxTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= reserve {
			return nil, nil, errBudget
		}
		if budget := remaining - reserve; budget < timeout {
			timeout = budget
		}
	}
	if ctx.Err() != nil {
		return nil, nil, errBudget
	}
	c, cancel := context.WithTimeout(ctx, timeout)
	return c, cancel, nil
}

// acquire はキャッシュ済みトークン取得または単一フライトログインを実行する。
// checkPre はロック保持下で最初に呼ばれ、done==true ならその値を即返す
// (静的トークンや認証情報なし判定に使う)。
func (a *authSession) acquire(
	ctx context.Context,
	checkPre func() (token string, ok bool, done bool),
	loginFn func(context.Context) (string, error),
	errBudget error,
	failLog string,
) (string, bool) {
	for {
		a.mu.Lock()
		if checkPre != nil {
			if tok, ok, done := checkPre(); done {
				a.mu.Unlock()
				return tok, ok
			}
		}
		now := a.now()
		if a.token != "" && now.Sub(a.tokenAt) < a.sessionTTL {
			tok := a.token
			a.mu.Unlock()
			return tok, true
		}
		if now.Before(a.retryAfter) {
			a.mu.Unlock()
			return "", false
		}
		if wait := a.loginInflight; wait != nil {
			a.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return "", false
			}
		}
		done := make(chan struct{})
		a.loginInflight = done
		a.mu.Unlock()

		return a.runLogin(ctx, done, loginFn, errBudget, failLog)
	}
}

func (a *authSession) runLogin(
	ctx context.Context,
	done chan struct{},
	loginFn func(context.Context) (string, error),
	errBudget error,
	failLog string,
) (string, bool) {
	completed := false
	defer func() {
		if !completed {
			a.mu.Lock()
			if a.loginInflight == done {
				a.loginInflight = nil
			}
			close(done)
			a.mu.Unlock()
		}
	}()

	tok, err := loginFn(ctx)

	a.mu.Lock()
	a.loginInflight = nil
	if err != nil {
		// ローカルの ctx キャンセルや残予算不足はサーバー障害ではないためバックオフには入れない。
		if !errors.Is(err, errBudget) && ctx.Err() == nil {
			a.retryAfter = a.now().Add(a.loginBackoff)
			log.Print(failLog)
		}
		close(done)
		completed = true
		a.mu.Unlock()
		return "", false
	}
	a.token = tok
	a.tokenAt = a.now()
	close(done)
	completed = true
	a.mu.Unlock()
	return tok, true
}

func (a *authSession) invalidateTokenLocked(rejected string) {
	if rejected != "" && a.token != rejected {
		return
	}
	if a.token != "" && a.now().Sub(a.tokenAt) < a.loginBackoff {
		a.retryAfter = a.tokenAt.Add(a.loginBackoff)
	}
	a.token = ""
	a.tokenAt = time.Time{}
}
