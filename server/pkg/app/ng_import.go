package app

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

const (
	ngImportMaxBodyBytes    = 64 << 10
	ngImportMaxReportErrors = 20
)

type ngImportReportView struct {
	Heading          string
	IsError          bool
	CountsLine       string
	OverLimitNote    string
	InvalidItems     []string
	MoreInvalidCount int
}

func isAllowedNGKind(kind string) bool {
	switch kind {
	case store.NGRuleKindWord, store.NGRuleKindID, store.NGRuleKindName, store.NGRuleKindWatchoi:
		return true
	default:
		return false
	}
}

func buildNGImportCountsLine(res store.NGImportResult) string {
	parts := []string{
		fmt.Sprintf("追加 %d 件", res.AddedCount),
	}
	if res.DuplicateCount > 0 {
		parts = append(parts, fmt.Sprintf("登録済み・重複 %d 件", res.DuplicateCount))
	}
	if res.OverLimitCount > 0 {
		parts = append(parts, fmt.Sprintf("上限（%d件）超過で未追加 %d 件", store.MaxNGRules, res.OverLimitCount))
	}
	if len(res.InvalidLines) > 0 {
		parts = append(parts, fmt.Sprintf("スキップ（不正行） %d 件", len(res.InvalidLines)))
	}
	return strings.Join(parts, " ／ ")
}

func buildNGImportReport(res store.NGImportResult, isErr bool) *ngImportReportView {
	heading := "NGルールの取り込み結果やで"
	if isErr {
		heading = "NGルールを取り込めへんかったわ"
	}
	report := &ngImportReportView{
		Heading:    heading,
		IsError:    isErr,
		CountsLine: buildNGImportCountsLine(res),
	}
	if res.OverLimitCount > 0 {
		report.OverLimitNote = fmt.Sprintf("上限の %d 件に達したから、入りきらんかった分は下の入力欄に残しとるで。", store.MaxNGRules)
	}
	if len(res.InvalidLines) > 0 {
		limit := len(res.InvalidLines)
		if limit > ngImportMaxReportErrors {
			report.MoreInvalidCount = limit - ngImportMaxReportErrors
			limit = ngImportMaxReportErrors
		}
		report.InvalidItems = make([]string, 0, limit)
		for _, item := range res.InvalidLines[:limit] {
			report.InvalidItems = append(report.InvalidItems, fmt.Sprintf("%d行目「%s」: %s", item.LineNo, item.Excerpt, item.Reason))
		}
	}
	return report
}

// handleNGImport はテキスト貼り付けによる NG ルール一括取り込みを処理する (POST /settings/ng/import)。
func (s *Server) handleNGImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, ngImportMaxBodyBytes)
	if err := r.ParseForm(); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			s.renderSettingsPageWithOpts(w, r, username, http.StatusBadRequest, settingsPageOpts{
				ngBulkOpen: true,
				ngImportReport: &ngImportReportView{
					Heading: "貼り付けたテキストが大きすぎるで（64 KiB までにしてや）",
					IsError: true,
				},
			})
			return
		}
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	defaultKind := strings.TrimSpace(r.PostFormValue("default_kind"))
	if defaultKind == "" {
		defaultKind = store.NGRuleKindWord
	}
	rawLines := r.PostFormValue("lines")
	if len(rawLines) > ngImportMaxBodyBytes || postFormBytes(r.PostForm) > ngImportMaxBodyBytes {
		s.renderSettingsPageWithOpts(w, r, username, http.StatusBadRequest, settingsPageOpts{
			ngBulkOpen: true,
			ngImportReport: &ngImportReportView{
				Heading: "貼り付けたテキストが大きすぎるで（64 KiB までにしてや）",
				IsError: true,
			},
		})
		return
	}
	if !isAllowedNGKind(defaultKind) {
		s.renderSettingsPageWithOpts(w, r, username, http.StatusBadRequest, settingsPageOpts{
			ngBulkOpen:          true,
			ngImportDefaultKind: store.NGRuleKindWord,
			ngImportLines:       rawLines,
			ngImportReport: &ngImportReportView{
				Heading: "種別指定がおかしいで",
				IsError: true,
			},
		})
		return
	}

	res, err := s.store.ImportNGRules(r.Context(), username, defaultKind, rawLines)
	if errors.Is(err, store.ErrNGImportTooManyLines) {
		s.renderSettingsPageWithOpts(w, r, username, http.StatusBadRequest, settingsPageOpts{
			ngBulkOpen:          true,
			ngImportDefaultKind: defaultKind,
			ngImportLines:       rawLines,
			ngImportReport: &ngImportReportView{
				Heading: fmt.Sprintf("一度に取り込めるのは %d 行までやで（分けて貼り付けてや）", store.MaxNGImportLines),
				IsError: true,
			},
		})
		return
	}
	if err != nil {
		log.Printf("NGルール一括取り込みできんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	if res.AddedCount == 0 && res.DuplicateCount == 0 && res.OverLimitCount == 0 && len(res.InvalidLines) == 0 {
		s.renderSettingsPageWithOpts(w, r, username, http.StatusBadRequest, settingsPageOpts{
			ngBulkOpen:          true,
			ngImportDefaultKind: defaultKind,
			ngImportReport: &ngImportReportView{
				Heading: "取り込む NG ルールが書かれとらへんで（空行と「# 」コメント行は無視するで）",
				IsError: true,
			},
		})
		return
	}

	if len(res.InvalidLines) == 0 && res.OverLimitCount == 0 {
		var msg string
		if res.DuplicateCount > 0 {
			msg = fmt.Sprintf("NGルールを取り込んだで（追加 %d 件 ／ 登録済み・重複 %d 件）", res.AddedCount, res.DuplicateCount)
		} else {
			msg = fmt.Sprintf("NGルールを %d 件取り込んだで", res.AddedCount)
		}
		redirectWithFlash(w, r, "/settings", "message", msg)
		return
	}

	status := http.StatusOK
	isErr := false
	if res.AddedCount == 0 && res.DuplicateCount == 0 {
		status = http.StatusBadRequest
		isErr = true
	}
	s.renderSettingsPageWithOpts(w, r, username, status, settingsPageOpts{
		ngBulkOpen:          true,
		ngImportDefaultKind: defaultKind,
		ngImportLines:       strings.Join(res.UnaddedLines, "\n"),
		ngImportReport:      buildNGImportReport(res, isErr),
	})
}

func postFormBytes(values map[string][]string) int {
	total := 0
	for k, vals := range values {
		for _, v := range vals {
			total += len(k) + len(v)
		}
	}
	return total
}

// handleNGExport はユーザーの NG ルールを往復互換のプレーンテキストで返す (GET /settings/ng/export)。
func (s *Server) handleNGExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	rules, err := s.store.ListNGRules(r.Context(), username)
	if err != nil {
		log.Printf("NGルール書き出しできんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	body := store.FormatNGRulesText(rules)
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", `attachment; filename="nanj-sync-ng.txt"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}
