package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/romtenma/monasync/pkg/dat"
)

const (
	// SettingPostDefaults はユーザー別の板／スレ別名前・メール既定値を保持する settings キー。
	SettingPostDefaults = "post_defaults"

	// MaxBoardPostDefaults は板別既定値の保持上限件数。
	MaxBoardPostDefaults = 100
	// MaxThreadPostDefaults はスレ別既定値の保持上限件数。
	MaxThreadPostDefaults = 200
	// MaxPostDefaultFieldRunes は名前欄・メール欄それぞれの最大文字数。
	MaxPostDefaultFieldRunes = 128
	// MaxPostDefaultLabelRunes は一覧表示ラベルの最大文字数。
	MaxPostDefaultLabelRunes = 120

	postDefaultsSchemaVersion = 1
)

var (
	// ErrPostDefaultTooLong は名前欄またはメール欄が上限文字数を超えたときのエラー。
	ErrPostDefaultTooLong = errors.New("post default field exceeds maximum length")
	// ErrInvalidPostDefaultTarget は板 URL / スレ URL から識別キーを導出できないときのエラー。
	ErrInvalidPostDefaultTarget = errors.New("invalid post default target url")
)

// PostDefaultScope は投稿デフォルトの適用・保存スコープを表す。
type PostDefaultScope string

const (
	PostDefaultScopeNone   PostDefaultScope = ""
	PostDefaultScopeBoard  PostDefaultScope = "board"
	PostDefaultScopeThread PostDefaultScope = "thread"
)

// PostDefaultEntry は板別またはスレ別の名前・メール既定値 1 件分。
type PostDefaultEntry struct {
	Key       string           `json:"-"`
	Scope     PostDefaultScope `json:"-"`
	Name      string           `json:"name"`
	Mail      string           `json:"mail"`
	Label     string           `json:"label"`
	TargetURL string           `json:"target_url"`
	UpdatedAt string           `json:"updated_at"`
}

// ResolvedPostDefault は投稿フォーム初期表示用に解決した名前・メール既定値。
type ResolvedPostDefault struct {
	Name             string
	Mail             string
	AppliedScope     PostDefaultScope
	HasBoardDefault  bool
	HasThreadDefault bool
}

type postDefaultsDoc struct {
	Version int                         `json:"version"`
	Boards  map[string]PostDefaultEntry `json:"boards,omitempty"`
	Threads map[string]PostDefaultEntry `json:"threads,omitempty"`
}

func newPostDefaultsDoc() postDefaultsDoc {
	return postDefaultsDoc{
		Version: postDefaultsSchemaVersion,
		Boards:  make(map[string]PostDefaultEntry),
		Threads: make(map[string]PostDefaultEntry),
	}
}

// SanitizePostDefaultField は C0 制御文字（0x00〜0x1F）と DEL（0x7F）を除去する。
// 前後の意図的な空白（半角・全角スペース、トリップ前空白等）を壊さないよう TrimSpace は行わない。
func SanitizePostDefaultField(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7F {
			return -1
		}
		return r
	}, s)
}

// ValidatePostDefaultFields は名前欄・メール欄から制御文字を除去し、文字数上限を検証する。
func ValidatePostDefaultFields(name, mail string) (cleanName, cleanMail string, err error) {
	cleanName = SanitizePostDefaultField(name)
	cleanMail = SanitizePostDefaultField(mail)
	if utf8.RuneCountInString(cleanName) > MaxPostDefaultFieldRunes ||
		utf8.RuneCountInString(cleanMail) > MaxPostDefaultFieldRunes {
		return "", "", ErrPostDefaultTooLong
	}
	return cleanName, cleanMail, nil
}

func sanitizePostDefaultLabel(s string) string {
	clean := strings.TrimSpace(SanitizePostDefaultField(s))
	if utf8.RuneCountInString(clean) <= MaxPostDefaultLabelRunes {
		return clean
	}
	runes := []rune(clean)
	return string(runes[:MaxPostDefaultLabelRunes])
}

func decodePostDefaultsJSON(raw string) postDefaultsDoc {
	doc := newPostDefaultsDoc()
	if strings.TrimSpace(raw) == "" {
		return doc
	}
	var parsed postDefaultsDoc
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		log.Printf("post_defaults JSON 解析失敗（空として扱う）: %v", err)
		return doc
	}
	if parsed.Version != postDefaultsSchemaVersion {
		log.Printf("post_defaults 未対応バージョン %d（空として扱う）", parsed.Version)
		return doc
	}
	if parsed.Boards != nil {
		doc.Boards = parsed.Boards
	}
	if parsed.Threads != nil {
		doc.Threads = parsed.Threads
	}
	return doc
}

func loadPostDefaultsTx(ctx context.Context, tx *sql.Tx, username string) (postDefaultsDoc, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE username = ? AND key = ?`, username, SettingPostDefaults).Scan(&raw)
	if err == sql.ErrNoRows {
		return newPostDefaultsDoc(), nil
	}
	if err != nil {
		return postDefaultsDoc{}, fmt.Errorf("load post defaults: %w", err)
	}
	return decodePostDefaultsJSON(raw), nil
}

func savePostDefaultsTx(ctx context.Context, tx *sql.Tx, username string, doc postDefaultsDoc) error {
	if len(doc.Boards) == 0 && len(doc.Threads) == 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE username = ? AND key = ?`, username, SettingPostDefaults); err != nil {
			return fmt.Errorf("delete empty post defaults: %w", err)
		}
		return nil
	}
	doc.Version = postDefaultsSchemaVersion
	raw, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("marshal post defaults: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO settings (username, key, value) VALUES (?, ?, ?)
		ON CONFLICT(username, key) DO UPDATE SET value = excluded.value
	`, username, SettingPostDefaults, string(raw)); err != nil {
		return fmt.Errorf("save post defaults: %w", err)
	}
	return nil
}

func parsePostDefaultTime(raw string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}
	}
	return t
}

func pruneBoardPostDefaults(boards map[string]PostDefaultEntry) {
	if len(boards) <= MaxBoardPostDefaults {
		return
	}
	type item struct {
		key string
		at  time.Time
	}
	list := make([]item, 0, len(boards))
	for k, v := range boards {
		list = append(list, item{key: k, at: parsePostDefaultTime(v.UpdatedAt)})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].at.Equal(list[j].at) {
			return list[i].at.Before(list[j].at)
		}
		return list[i].key < list[j].key
	})
	excess := len(boards) - MaxBoardPostDefaults
	for i := 0; i < excess; i++ {
		delete(boards, list[i].key)
	}
}

func pruneThreadPostDefaultsTx(ctx context.Context, tx *sql.Tx, username string, threads map[string]PostDefaultEntry) error {
	if len(threads) <= MaxThreadPostDefaults {
		return nil
	}
	favIdents := make(map[string]bool)
	rows, err := tx.QueryContext(ctx, `SELECT url FROM threads WHERE username = ?`, username)
	if err != nil {
		return fmt.Errorf("query favorite threads for post default prune: %w", err)
	}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan favorite thread url: %w", err)
		}
		favIdents[dat.CanonicalThreadIdentity(u)] = true
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close favorite thread rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate favorite thread rows: %w", err)
	}

	type item struct {
		key   string
		isFav bool
		at    time.Time
	}
	list := make([]item, 0, len(threads))
	for k, v := range threads {
		list = append(list, item{
			key:   k,
			isFav: favIdents[k],
			at:    parsePostDefaultTime(v.UpdatedAt),
		})
	}
	// 非お気に入りスレを優先的に落とし、同種別内では updated_at の古い順に剪定する。
	sort.Slice(list, func(i, j int) bool {
		if list[i].isFav != list[j].isFav {
			return !list[i].isFav
		}
		if !list[i].at.Equal(list[j].at) {
			return list[i].at.Before(list[j].at)
		}
		return list[i].key < list[j].key
	})
	excess := len(threads) - MaxThreadPostDefaults
	for i := 0; i < excess; i++ {
		delete(threads, list[i].key)
	}
	return nil
}

func (s *Store) loadPostDefaults(ctx context.Context, username string) (postDefaultsDoc, error) {
	raw, found, err := s.GetSetting(ctx, username, SettingPostDefaults)
	if err != nil {
		return postDefaultsDoc{}, err
	}
	if !found {
		return newPostDefaultsDoc(), nil
	}
	return decodePostDefaultsJSON(raw), nil
}

// ResolvePostDefaultForThread はレス投稿フォーム用に「スレ別 > 板別 > 空欄」で既定値を解決する。
func (s *Store) ResolvePostDefaultForThread(ctx context.Context, username, threadURL string) (ResolvedPostDefault, error) {
	doc, err := s.loadPostDefaults(ctx, username)
	if err != nil {
		return ResolvedPostDefault{}, err
	}
	boardKey := dat.CanonicalBoardIdentity(threadURL)
	threadKey, hasTKey := dat.ResolveThreadIdentity(threadURL)
	bd, hasBoard := doc.Boards[boardKey]
	if boardKey == "" {
		hasBoard = false
	}
	td, hasThread := doc.Threads[threadKey]
	if !hasTKey {
		hasThread = false
	}
	res := ResolvedPostDefault{
		HasBoardDefault:  hasBoard,
		HasThreadDefault: hasThread,
	}
	switch {
	case hasThread:
		res.Name = td.Name
		res.Mail = td.Mail
		res.AppliedScope = PostDefaultScopeThread
	case hasBoard:
		res.Name = bd.Name
		res.Mail = bd.Mail
		res.AppliedScope = PostDefaultScopeBoard
	}
	return res, nil
}

// ResolvePostDefaultForNewThread は新規スレ立てフォーム用に既定値を解決する。
// nextSourceThreadURL が指定されている場合は「元スレのスレ別 > 板別 > 空欄」で初期値を決める。
func (s *Store) ResolvePostDefaultForNewThread(ctx context.Context, username, boardURL, nextSourceThreadURL string) (ResolvedPostDefault, error) {
	doc, err := s.loadPostDefaults(ctx, username)
	if err != nil {
		return ResolvedPostDefault{}, err
	}
	boardKey := dat.CanonicalBoardIdentity(boardURL)
	if boardKey == "" && nextSourceThreadURL != "" {
		boardKey = dat.CanonicalBoardIdentity(nextSourceThreadURL)
	}
	bd, hasBoard := doc.Boards[boardKey]
	if boardKey == "" {
		hasBoard = false
	}
	res := ResolvedPostDefault{
		HasBoardDefault: hasBoard,
	}
	if nextSourceThreadURL != "" {
		if srcKey, ok := dat.ResolveThreadIdentity(nextSourceThreadURL); ok {
			if td, hasSrc := doc.Threads[srcKey]; hasSrc {
				res.Name = td.Name
				res.Mail = td.Mail
				res.AppliedScope = PostDefaultScopeThread
				return res, nil
			}
		}
	}
	if hasBoard {
		res.Name = bd.Name
		res.Mail = bd.Mail
		res.AppliedScope = PostDefaultScopeBoard
	}
	return res, nil
}

// SetBoardPostDefault は板 URL またはスレ URL から導出した板キーに既定値を保存する。
func (s *Store) SetBoardPostDefault(ctx context.Context, username, rawURL, name, mail, label string) error {
	info, ok := dat.ResolveBoardIdentity(rawURL)
	if !ok {
		return ErrInvalidPostDefaultTarget
	}
	cleanName, cleanMail, err := ValidatePostDefaultFields(name, mail)
	if err != nil {
		return err
	}
	cleanLabel := sanitizePostDefaultLabel(label)
	if cleanLabel == "" {
		cleanLabel = sanitizePostDefaultLabel(info.Label)
	}
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		doc, err := loadPostDefaultsTx(ctx, tx, username)
		if err != nil {
			return err
		}
		doc.Boards[info.Key] = PostDefaultEntry{
			Name:      cleanName,
			Mail:      cleanMail,
			Label:     cleanLabel,
			TargetURL: info.BoardURL,
			UpdatedAt: nowStr,
		}
		pruneBoardPostDefaults(doc.Boards)
		if err := savePostDefaultsTx(ctx, tx, username, doc); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// SetThreadPostDefault はスレ URL から導出したスレキーに既定値を保存する。
func (s *Store) SetThreadPostDefault(ctx context.Context, username, threadURL, name, mail, label string) error {
	tKey, ok := dat.ResolveThreadIdentity(threadURL)
	if !ok {
		return ErrInvalidPostDefaultTarget
	}
	cleanName, cleanMail, err := ValidatePostDefaultFields(name, mail)
	if err != nil {
		return err
	}
	cleanURL := strings.TrimSpace(threadURL)
	cleanLabel := sanitizePostDefaultLabel(label)
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if cleanLabel == "" {
			var title string
			if err := tx.QueryRowContext(ctx, `SELECT title FROM threads WHERE username = ? AND url = ?`, username, cleanURL).Scan(&title); err == nil {
				cleanLabel = sanitizePostDefaultLabel(title)
			}
		}
		if cleanLabel == "" {
			cleanLabel = sanitizePostDefaultLabel(cleanURL)
		}
		doc, err := loadPostDefaultsTx(ctx, tx, username)
		if err != nil {
			return err
		}
		doc.Threads[tKey] = PostDefaultEntry{
			Name:      cleanName,
			Mail:      cleanMail,
			Label:     cleanLabel,
			TargetURL: cleanURL,
			UpdatedAt: nowStr,
		}
		if err := pruneThreadPostDefaultsTx(ctx, tx, username, doc.Threads); err != nil {
			return err
		}
		if err := savePostDefaultsTx(ctx, tx, username, doc); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// DeleteBoardPostDefault は正規化板キーまたは板/スレ URL を指定して板別既定値を削除する。
func (s *Store) DeleteBoardPostDefault(ctx context.Context, username, keyOrURL string) (bool, error) {
	trimmed := strings.TrimSpace(keyOrURL)
	if trimmed == "" {
		return false, nil
	}
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (bool, error) {
		doc, err := loadPostDefaultsTx(ctx, tx, username)
		if err != nil {
			return false, err
		}
		key := trimmed
		if _, exists := doc.Boards[key]; !exists {
			resolved := dat.CanonicalBoardIdentity(trimmed)
			if resolved == "" {
				return false, tx.Commit()
			}
			key = resolved
		}
		if _, exists := doc.Boards[key]; !exists {
			return false, tx.Commit()
		}
		delete(doc.Boards, key)
		if err := savePostDefaultsTx(ctx, tx, username, doc); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("commit delete board post default: %w", err)
		}
		return true, nil
	})
}

// DeleteThreadPostDefault は正規化スレキーまたはスレ URL を指定してスレ別既定値を削除する。
func (s *Store) DeleteThreadPostDefault(ctx context.Context, username, keyOrURL string) (bool, error) {
	trimmed := strings.TrimSpace(keyOrURL)
	if trimmed == "" {
		return false, nil
	}
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (bool, error) {
		doc, err := loadPostDefaultsTx(ctx, tx, username)
		if err != nil {
			return false, err
		}
		key := trimmed
		if _, exists := doc.Threads[key]; !exists {
			resolved, ok := dat.ResolveThreadIdentity(trimmed)
			if !ok {
				return false, tx.Commit()
			}
			key = resolved
		}
		if _, exists := doc.Threads[key]; !exists {
			return false, tx.Commit()
		}
		delete(doc.Threads, key)
		if err := savePostDefaultsTx(ctx, tx, username, doc); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("commit delete thread post default: %w", err)
		}
		return true, nil
	})
}

func deleteThreadPostDefaultByURLTx(ctx context.Context, tx *sql.Tx, username, threadURL string) error {
	key := dat.CanonicalThreadIdentity(threadURL)
	if key == "" {
		return nil
	}
	doc, err := loadPostDefaultsTx(ctx, tx, username)
	if err != nil {
		return err
	}
	if _, exists := doc.Threads[key]; !exists {
		return nil
	}
	delete(doc.Threads, key)
	return savePostDefaultsTx(ctx, tx, username, doc)
}

// ListPostDefaults は設定画面一覧向けに板別・スレ別の既定値を updated_at 降順で返す。
func (s *Store) ListPostDefaults(ctx context.Context, username string) (boards []PostDefaultEntry, threads []PostDefaultEntry, err error) {
	doc, err := s.loadPostDefaults(ctx, username)
	if err != nil {
		return nil, nil, err
	}
	boards = sortedPostDefaultEntries(doc.Boards, PostDefaultScopeBoard)
	threads = sortedPostDefaultEntries(doc.Threads, PostDefaultScopeThread)
	return boards, threads, nil
}

func sortedPostDefaultEntries(m map[string]PostDefaultEntry, scope PostDefaultScope) []PostDefaultEntry {
	if len(m) == 0 {
		return nil
	}
	out := make([]PostDefaultEntry, 0, len(m))
	for k, v := range m {
		v.Key = k
		v.Scope = scope
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		ti := parsePostDefaultTime(out[i].UpdatedAt)
		tj := parsePostDefaultTime(out[j].UpdatedAt)
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out[i].Key < out[j].Key
	})
	return out
}
