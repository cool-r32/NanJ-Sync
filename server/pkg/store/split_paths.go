package store

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func dbStem(dbPath string) string {
	base := filepath.Base(dbPath)
	ext := filepath.Ext(base)
	if ext != "" {
		if trimmed := strings.TrimSuffix(base, ext); trimmed != "" {
			return trimmed
		}
	}
	return base
}

// ReadDBDir はユーザー DB パスに対応する日次読み込み DB ディレクトリを返す。
func ReadDBDir(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), dbStem(dbPath)+"_read")
}

// PostDBDir はユーザー DB パスに対応する日次書き込み DB ディレクトリを返す。
func PostDBDir(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), dbStem(dbPath)+"_post")
}

// ReadDBPath は指定日（YYYY-MM-DD）の読み込み DB ファイルパスを返す。
func ReadDBPath(dbPath, day string) string {
	return filepath.Join(ReadDBDir(dbPath), day+".db")
}

// PostDBPath は指定日（YYYY-MM-DD）の書き込み DB ファイルパスを返す。
func PostDBPath(dbPath, day string) string {
	return filepath.Join(PostDBDir(dbPath), day+".db")
}

// ValidDay は YYYY-MM-DD 形式の実在日付かどうかを返す。
func ValidDay(day string) bool {
	if len(day) != len(time.DateOnly) {
		return false
	}
	parsed, err := time.Parse(time.DateOnly, day)
	return err == nil && parsed.Format(time.DateOnly) == day
}

func dayForTime(t time.Time) string {
	return t.In(time.Local).Format(time.DateOnly)
}

func parseTimestampUnixNano(raw string, fallback time.Time) (time.Time, bool) {
	if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw)); err == nil {
		return parsed, true
	}
	if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil {
		return parsed, true
	}
	return fallback, false
}

func dayFromTimestamp(raw string, fallback time.Time) string {
	parsed, _ := parseTimestampUnixNano(raw, fallback)
	return dayForTime(parsed)
}

func listDailyDBDaysDesc(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	days := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".db") {
			continue
		}
		day := strings.TrimSuffix(name, ".db")
		if ValidDay(day) {
			days = append(days, day)
		}
	}
	sort.Slice(days, func(i, j int) bool {
		return days[i] > days[j]
	})
	return days, nil
}
