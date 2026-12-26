package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/llm"
)

const (
	// summarizeTimeoutUnread は未読要約ジョブ1回あたりの全体タイムアウトや。
	summarizeTimeoutUnread = 120 * time.Second
	// summarizeTimeoutAll は全体要約ジョブ1回あたりの全体タイムアウトや。
	summarizeTimeoutAll = 600 * time.Second
	// summarizeMaxPosts は要約対象に含める未読レスの上限件数や
	// （超過時は新しい方を優先して古い方を落とす）。
	summarizeMaxPosts = 200
	// summarizeMaxPerUser / summarizeMaxGlobal は同時実行ジョブ上限や。
	summarizeMaxPerUser = 1
	summarizeMaxGlobal  = 2
	// summarizeJobTTL は完了済みジョブのメモリ保持期間や。
	summarizeJobTTL = 30 * time.Minute
	// summarizeMaxStoredJobs はメモリ上に保持するジョブ総数の上限や。
	summarizeMaxStoredJobs = 100
)

const (
	summarizeStatusRunning = "running"
	summarizeStatusDone    = "done"
	summarizeStatusError   = "error"

	summarizeModeUnread = string(llm.SummarizeModeUnread)
	summarizeModeAll    = string(llm.SummarizeModeAll)
)

type summarizeJob struct {
	ID          string
	Username    string
	Epoch       int64
	Mode        string
	Status      string
	Summary     string
	ErrMsg      string
	TotalUnread int
	TotalPosts  int
	UsedPosts   int
	Truncated   bool
	CreatedAt   time.Time
	FinishedAt  time.Time
}

type summarizeStatusResponse struct {
	JobID       string `json:"job_id"`
	Mode        string `json:"mode"`
	Status      string `json:"status"`
	Summary     string `json:"summary,omitempty"`
	Error       string `json:"error,omitempty"`
	TotalUnread int    `json:"total_unread,omitempty"`
	TotalPosts  int    `json:"total_posts,omitempty"`
	UsedPosts   int    `json:"used_posts"`
	Truncated   bool   `json:"truncated"`
}

// SetLLMService は AI 要約用の LLM クライアントを配線するで。
// nil のときは要約機能自体が無効（ボタンも出えへん）。
func (s *Server) SetLLMService(client *llm.Client) {
	if client == nil {
		s.llm = nil
		return
	}
	s.llm = client
}

func (s *Server) forgetSummarizeJobs(username string) {
	s.summarize.mu.Lock()
	defer s.summarize.mu.Unlock()
	if s.summarize.epoch == nil {
		s.summarize.epoch = make(map[string]int64)
	}
	s.summarize.epoch[username]++
	for id, job := range s.summarize.jobs {
		if job.Username == username {
			delete(s.summarize.jobs, id)
		}
	}
}

func (s *Server) pruneSummarizeJobsLocked(now time.Time) {
	for id, job := range s.summarize.jobs {
		if job.Status != summarizeStatusRunning && !job.FinishedAt.IsZero() && now.Sub(job.FinishedAt) > summarizeJobTTL {
			delete(s.summarize.jobs, id)
		}
	}
	for len(s.summarize.jobs) >= summarizeMaxStoredJobs {
		var oldestID string
		var oldestTime time.Time
		found := false
		for id, job := range s.summarize.jobs {
			if job.Status == summarizeStatusRunning {
				continue
			}
			if !found || job.FinishedAt.Before(oldestTime) {
				oldestID = id
				oldestTime = job.FinishedAt
				found = true
			}
		}
		if !found {
			break
		}
		delete(s.summarize.jobs, oldestID)
	}
}

func summarizeTimeoutForMode(mode string) time.Duration {
	if mode == summarizeModeAll {
		return summarizeTimeoutAll
	}
	return summarizeTimeoutUnread
}

func generateSummarizeJobID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (s *Server) handleSummarizeStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if !sameOriginRequest(r) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	if s.llm == nil || s.dat == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "AI 要約はこのサーバーでは使えんのや"})
		return
	}

	threadURL := strings.TrimSpace(r.FormValue("url"))
	mode := strings.TrimSpace(r.FormValue("mode"))
	if mode == "" {
		mode = summarizeModeUnread
	}
	if mode != summarizeModeUnread && mode != summarizeModeAll {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "要約モードが不正やで"})
		return
	}

	startNum := 1
	if mode == summarizeModeUnread {
		startStr := strings.TrimSpace(r.FormValue("start"))
		if threadURL == "" || startStr == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "要約対象のスレと開始レス番号が必要やで"})
			return
		}
		var err error
		startNum, err = strconv.Atoi(startStr)
		if err != nil || startNum < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "開始レス番号が不正やで"})
			return
		}
	} else if threadURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "要約対象のスレが必要やで"})
		return
	}

	// 保存済みお気に入りだけを対象にする（任意 URL へのプロキシ化防止）。
	record, found, err := s.store.GetThread(r.Context(), username, threadURL)
	if err != nil {
		log.Printf("summarize: スレ取得失敗: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "スレ情報の取得に失敗したわ"})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "そのスレはお気に入りにあらへんで"})
		return
	}

	result, found, err := s.dat.FetchCached(r.Context(), threadURL)
	if err != nil || !found || result == nil || result.Thread == nil {
		result, err = s.dat.Fetch(r.Context(), threadURL)
		if err != nil || result == nil || result.Thread == nil {
			log.Printf("summarize: DAT 取得失敗 (%s): %v", threadURL, err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "スレ本文を取得できへんかったわ"})
			return
		}
	}

	total := result.Thread.LastPostNumber()
	if total <= 0 || startNum > total {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "開始レス番号が範囲外やで"})
		return
	}

	targetPosts := make([]dat.Post, 0, len(result.Thread.Posts))
	for _, p := range result.Thread.Posts {
		if p.Number >= startNum {
			targetPosts = append(targetPosts, p)
		}
	}
	if len(targetPosts) == 0 {
		errMsg := "要約対象の未読レスがあらへんで"
		if mode == summarizeModeAll {
			errMsg = "要約対象のレスがあらへんで"
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMsg})
		return
	}

	totalTarget := len(targetPosts)
	truncated := false
	if mode != summarizeModeAll && len(targetPosts) > summarizeMaxPosts {
		targetPosts = targetPosts[len(targetPosts)-summarizeMaxPosts:]
		truncated = true
	}

	now := time.Now()
	s.summarize.mu.Lock()
	s.pruneSummarizeJobsLocked(now)
	runningUser := 0
	runningGlobal := 0
	for _, j := range s.summarize.jobs {
		if j.Status == summarizeStatusRunning {
			runningGlobal++
			if j.Username == username {
				runningUser++
			}
		}
	}
	if runningUser >= summarizeMaxPerUser {
		s.summarize.mu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "もう要約ジョブが走っとるで。終わるまで待ってや"})
		return
	}
	if runningGlobal >= summarizeMaxGlobal {
		s.summarize.mu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "いまサーバー側で他の要約が混み合っとるで。少し待ってから試してや"})
		return
	}
	jobID, err := generateSummarizeJobID()
	if err != nil {
		s.summarize.mu.Unlock()
		log.Printf("summarize: job ID 生成失敗: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "ジョブの開始に失敗したわ"})
		return
	}
	if s.summarize.jobs == nil {
		s.summarize.jobs = make(map[string]*summarizeJob)
	}
	epoch := s.summarize.epoch[username]
	job := &summarizeJob{
		ID:        jobID,
		Username:  username,
		Epoch:     epoch,
		Mode:      mode,
		Status:    summarizeStatusRunning,
		UsedPosts: len(targetPosts),
		Truncated: truncated,
		CreatedAt: now,
	}
	if mode == summarizeModeAll {
		job.TotalPosts = totalTarget
	} else {
		job.TotalUnread = totalTarget
	}
	s.summarize.jobs[jobID] = job
	s.summarize.mu.Unlock()

	title := result.Thread.Title
	if title == "" {
		title = record.Title
	}
	posts := make([]llm.PostInput, 0, len(targetPosts))
	for _, p := range targetPosts {
		posts = append(posts, llm.PostInput{
			Number: p.Number,
			Name:   strings.TrimSpace(dat.PlainBodyText(p.Name)),
			Body:   dat.PlainBodyText(p.Body),
		})
	}
	input := llm.SummarizeInput{
		ThreadTitle: title,
		Mode:        llm.SummarizeMode(mode),
		Posts:       posts,
	}
	summarizer := s.llm
	baseCtx := s.serverBaseContext()
	timeout := summarizeTimeoutForMode(mode)

	go func() {
		started := time.Now()
		ctx, cancel := context.WithTimeout(baseCtx, timeout)
		defer cancel()
		summary, serr := summarizer.Summarize(ctx, input)
		elapsed := time.Since(started).Round(time.Millisecond)

		s.summarize.mu.Lock()
		defer s.summarize.mu.Unlock()
		if s.summarize.epoch[username] != epoch {
			return
		}
		cur, exists := s.summarize.jobs[jobID]
		if !exists {
			return
		}
		cur.FinishedAt = time.Now()
		if serr != nil {
			cur.Status = summarizeStatusError
			cur.ErrMsg = summarizeErrorMessage(serr)
			// 要約本文や API キーはログに残さない（件数・所要時間・成否のみ）。
			log.Printf("summarize: 失敗 (ユーザー %s, 対象 %d 件, 所要 %s)", username, len(posts), elapsed)
			return
		}
		cur.Status = summarizeStatusDone
		cur.Summary = summary
		log.Printf("summarize: 完了 (ユーザー %s, 対象 %d 件, 所要 %s)", username, len(posts), elapsed)
	}()

	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID, "mode": mode})
}

func summarizeErrorMessage(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "AI 要約がタイムアウトしたで"
	case errors.Is(err, context.Canceled):
		return "AI 要約が中断されたで"
	case err != nil && strings.TrimSpace(err.Error()) != "":
		return err.Error()
	default:
		return "AI 要約に失敗したわ"
	}
}

func (s *Server) handleSummarizeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	jobID := strings.TrimSpace(r.URL.Query().Get("job_id"))
	if jobID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "job_id が必要やで"})
		return
	}

	s.summarize.mu.Lock()
	job, exists := s.summarize.jobs[jobID]
	if !exists || job.Username != username || job.Epoch != s.summarize.epoch[username] {
		s.summarize.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "ジョブが見つからへんわ"})
		return
	}
	resp := summarizeStatusResponse{
		JobID:       job.ID,
		Mode:        job.Mode,
		Status:      job.Status,
		Summary:     job.Summary,
		Error:       job.ErrMsg,
		TotalUnread: job.TotalUnread,
		TotalPosts:  job.TotalPosts,
		UsedPosts:   job.UsedPosts,
		Truncated:   job.Truncated,
	}
	s.summarize.mu.Unlock()

	writeJSON(w, http.StatusOK, resp)
}
