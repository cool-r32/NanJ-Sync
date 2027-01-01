package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
)

const (
	// SnapshotReasonBeforeSync は同期リクエスト適用直前の自動スナップショット種別。
	SnapshotReasonBeforeSync = "before_sync"
	// SnapshotReasonBeforeRestore は復元操作直前の自動スナップショット種別。
	SnapshotReasonBeforeRestore = "before_restore"

	snapshotPayloadVersion       = 1
	maxSnapshotUncompressedBytes = 8 << 20 // 1 件あたりの未圧縮 JSON 上限 (8 MiB)
	maxSnapshotsRecentKeep       = 30      // 最新 N 件は無条件保持
	maxSnapshotsDailyDays        = 30      // それより前は 1 日最新 1 件を N 日分保持
	maxSnapshotsTotalPerUser     = 60      // ユーザーあたり総件数上限
	maxSnapshotsBytesPerUser     = 5 << 20 // ユーザーあたり圧縮合計バイト上限 (5 MiB)
)

var (
	// ErrSnapshotNotFound は対象スナップショットが存在しないか他ユーザー所有のときのエラー。
	ErrSnapshotNotFound = errors.New("sync snapshot not found")
	// ErrSnapshotCorrupt はスナップショットの展開または JSON 検証に失敗したときのエラー。
	ErrSnapshotCorrupt = errors.New("sync snapshot payload invalid")
)

// SyncSnapshotMeta は一覧表示用のスナップショットメタデータ（BLOB は含めない）。
type SyncSnapshotMeta struct {
	ID            int64
	Username      string
	Reason        string
	ClientName    string
	ClientVersion string
	OS            string
	SyncNumber    int64
	ThreadCount   int
	DeletedCount  int
	PayloadSHA256 string
	PayloadBytes  int64
	CreatedAt     string
	CreatedNs     int64
}

// RestoreSnapshotResult はスナップショット復元結果。
type RestoreSnapshotResult struct {
	SnapshotID      int64
	RestoredThreads int
	RestoredDeleted int
	NewSyncNumber   int64
	SavedBeforeID   int64
}

type snapshotCaptureInput struct {
	Reason        string
	ClientName    string
	ClientVersion string
	OS            string
	SyncNumber    int64
	Threads       map[string]ThreadRecord
	Deleted       map[string]DeletedThreadRecord
	Now           time.Time
}

type snapshotPayload struct {
	Version        int                     `json:"version"`
	Threads        []snapshotThread        `json:"threads"`
	DeletedThreads []snapshotDeletedThread `json:"deleted_threads"`
	HasExtraGroups bool                    `json:"has_extra_groups,omitempty"`
	ExtraGroupsXML string                  `json:"extra_groups_xml"`
}

type snapshotThread struct {
	URL          string `json:"url"`
	Title        string `json:"title"`
	Dir          string `json:"dir"`
	Folder       string `json:"folder"`
	Archived     bool   `json:"archived"`
	Read         int64  `json:"read"`
	Now          int64  `json:"now"`
	Count        int64  `json:"count"`
	RT           *int64 `json:"rt"`
	PT           *int64 `json:"pt"`
	ModifiedSync int64  `json:"modified_sync"`
	UpdatedAt    string `json:"updated_at"`
	ServerAdded  bool   `json:"server_added"`
}

type snapshotDeletedThread struct {
	URL         string `json:"url"`
	DeletedSync int64  `json:"deleted_sync"`
	UpdatedAt   string `json:"updated_at"`
	Title       string `json:"title"`
	Dir         string `json:"dir"`
	Folder      string `json:"folder"`
	Archived    bool   `json:"archived"`
	Read        int64  `json:"read"`
	Now         int64  `json:"now"`
	Count       int64  `json:"count"`
}

type snapshotPruneLimits struct {
	recentKeep int
	dailyDays  int
	maxCount   int
	maxBytes   int64
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func loadExtraGroupsTx(ctx context.Context, tx *sql.Tx, username string) (string, bool, error) {
	var xmlText string
	err := tx.QueryRowContext(ctx, `
		SELECT xml FROM account_extra_groups WHERE username = ?
	`, username).Scan(&xmlText)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("load extra groups in tx: %w", err)
	}
	return xmlText, true, nil
}

func buildSnapshotPayload(threads map[string]ThreadRecord, deleted map[string]DeletedThreadRecord, extraXML string, hasExtra bool) snapshotPayload {
	tList := make([]snapshotThread, 0, len(threads))
	for _, r := range threads {
		tList = append(tList, snapshotThread{
			URL:          r.URL,
			Title:        r.Title,
			Dir:          r.Dir,
			Folder:       r.Folder,
			Archived:     r.Archived,
			Read:         r.Read,
			Now:          r.Now,
			Count:        r.Count,
			RT:           cloneInt64Ptr(r.RT),
			PT:           cloneInt64Ptr(r.PT),
			ModifiedSync: r.Sync,
			UpdatedAt:    r.UpdatedAt,
			ServerAdded:  r.ServerAdded,
		})
	}
	sort.Slice(tList, func(i, j int) bool {
		return tList[i].URL < tList[j].URL
	})

	dList := make([]snapshotDeletedThread, 0, len(deleted))
	for _, r := range deleted {
		dList = append(dList, snapshotDeletedThread{
			URL:         r.URL,
			DeletedSync: r.Sync,
			UpdatedAt:   r.UpdatedAt,
			Title:       r.Title,
			Dir:         r.Dir,
			Folder:      r.Folder,
			Archived:    r.Archived,
			Read:        r.Read,
			Now:         r.Now,
			Count:       r.Count,
		})
	}
	sort.Slice(dList, func(i, j int) bool {
		return dList[i].URL < dList[j].URL
	})

	return snapshotPayload{
		Version:        snapshotPayloadVersion,
		Threads:        tList,
		DeletedThreads: dList,
		HasExtraGroups: hasExtra,
		ExtraGroupsXML: extraXML,
	}
}

func gzipBytes(src []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(src); err != nil {
		_ = zw.Close()
		return nil, fmt.Errorf("gzip write snapshot: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("gzip close snapshot: %w", err)
	}
	return buf.Bytes(), nil
}

func decodeSnapshotPayload(compressed []byte) (snapshotPayload, error) {
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return snapshotPayload{}, fmt.Errorf("%w: open gzip: %v", ErrSnapshotCorrupt, err)
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxSnapshotUncompressedBytes+1))
	closeErr := zr.Close()
	if err != nil {
		return snapshotPayload{}, fmt.Errorf("%w: read gzip: %v", ErrSnapshotCorrupt, err)
	}
	if len(raw) > maxSnapshotUncompressedBytes {
		return snapshotPayload{}, fmt.Errorf("%w: uncompressed payload exceeds limit", ErrSnapshotCorrupt)
	}
	if closeErr != nil {
		return snapshotPayload{}, fmt.Errorf("%w: close gzip: %v", ErrSnapshotCorrupt, closeErr)
	}

	var payload snapshotPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return snapshotPayload{}, fmt.Errorf("%w: decode json: %v", ErrSnapshotCorrupt, err)
	}
	if err := validateSnapshotPayload(payload); err != nil {
		return snapshotPayload{}, err
	}
	return payload, nil
}

func validateSnapshotPayload(payload snapshotPayload) error {
	if payload.Version != snapshotPayloadVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrSnapshotCorrupt, payload.Version)
	}
	seenThreads := make(map[string]struct{}, len(payload.Threads))
	for i, th := range payload.Threads {
		if strings.TrimSpace(th.URL) == "" || strings.TrimSpace(th.Title) == "" {
			return fmt.Errorf("%w: thread[%d] missing url or title", ErrSnapshotCorrupt, i)
		}
		if th.Read < 0 || th.Now < 0 || th.Count < 0 || th.ModifiedSync < 0 {
			return fmt.Errorf("%w: thread[%d] has negative counter", ErrSnapshotCorrupt, i)
		}
		if _, dup := seenThreads[th.URL]; dup {
			return fmt.Errorf("%w: duplicate thread url", ErrSnapshotCorrupt)
		}
		seenThreads[th.URL] = struct{}{}
	}
	seenDeleted := make(map[string]struct{}, len(payload.DeletedThreads))
	for i, d := range payload.DeletedThreads {
		if strings.TrimSpace(d.URL) == "" {
			return fmt.Errorf("%w: deleted_threads[%d] missing url", ErrSnapshotCorrupt, i)
		}
		if d.Read < 0 || d.Now < 0 || d.Count < 0 || d.DeletedSync < 0 {
			return fmt.Errorf("%w: deleted_threads[%d] has negative counter", ErrSnapshotCorrupt, i)
		}
		if _, dup := seenDeleted[d.URL]; dup {
			return fmt.Errorf("%w: duplicate deleted thread url", ErrSnapshotCorrupt)
		}
		seenDeleted[d.URL] = struct{}{}
	}
	return nil
}

func (s *Store) saveSyncSnapshotTx(ctx context.Context, tx *sql.Tx, username string, in snapshotCaptureInput) (int64, error) {
	extraXML, hasExtra, err := loadExtraGroupsTx(ctx, tx, username)
	if err != nil {
		return 0, err
	}
	// 初回同期の適用前など全状態が空のときは保存をスキップする。
	if in.Reason == SnapshotReasonBeforeSync && len(in.Threads) == 0 && len(in.Deleted) == 0 && (!hasExtra || extraXML == "") {
		return 0, nil
	}

	payload := buildSnapshotPayload(in.Threads, in.Deleted, extraXML, hasExtra)
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("marshal snapshot payload: %w", err)
	}
	if len(rawJSON) > maxSnapshotUncompressedBytes {
		log.Printf("警告: スナップショットがサイズ上限超過のため保存をスキップした (ユーザー %s, size=%d)", username, len(rawJSON))
		return 0, nil
	}

	sum := sha256.Sum256(rawJSON)
	shaHex := hex.EncodeToString(sum[:])

	var latestSHA string
	err = tx.QueryRowContext(ctx, `
		SELECT payload_sha256
		FROM sync_snapshots
		WHERE username = ?
		ORDER BY created_ns DESC, id DESC
		LIMIT 1
	`, username).Scan(&latestSHA)
	if err == nil && latestSHA == shaHex {
		return 0, nil
	}
	if err != nil && err != sql.ErrNoRows {
		return 0, fmt.Errorf("query latest snapshot hash: %w", err)
	}

	compressed, err := gzipBytes(rawJSON)
	if err != nil {
		return 0, err
	}
	now := in.Now
	if now.IsZero() {
		now = nowFunc()
	}
	createdAt := now.UTC().Format(time.RFC3339Nano)
	createdNs := now.UnixNano()
	payloadBytes := int64(len(compressed))

	res, err := tx.ExecContext(ctx, `
		INSERT INTO sync_snapshots (
			username, reason, client_name, client_version, os, sync_number,
			thread_count, deleted_count, payload_sha256, payload_gzip, payload_bytes,
			created_at, created_ns
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, username, in.Reason, in.ClientName, in.ClientVersion, in.OS, in.SyncNumber,
		len(payload.Threads), len(payload.DeletedThreads), shaHex, compressed, payloadBytes,
		createdAt, createdNs)
	if err != nil {
		return 0, fmt.Errorf("insert sync snapshot: %w", err)
	}
	snapshotID, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("last insert snapshot id: %w", err)
	}

	if err := pruneSyncSnapshotsTx(ctx, tx, username, now); err != nil {
		return 0, err
	}
	return snapshotID, nil
}

func pruneSyncSnapshotsTx(ctx context.Context, tx *sql.Tx, username string, refTime time.Time) error {
	return pruneSyncSnapshotsWithLimitsTx(ctx, tx, username, refTime, snapshotPruneLimits{
		recentKeep: maxSnapshotsRecentKeep,
		dailyDays:  maxSnapshotsDailyDays,
		maxCount:   maxSnapshotsTotalPerUser,
		maxBytes:   maxSnapshotsBytesPerUser,
	})
}

func pruneSyncSnapshotsWithLimitsTx(ctx context.Context, tx *sql.Tx, username string, refTime time.Time, limits snapshotPruneLimits) error {
	type rowMeta struct {
		id           int64
		payloadBytes int64
		createdNs    int64
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id, payload_bytes, created_ns
		FROM sync_snapshots
		WHERE username = ?
		ORDER BY created_ns DESC, id DESC
	`, username)
	if err != nil {
		return fmt.Errorf("query snapshots for prune: %w", err)
	}
	var all []rowMeta
	for rows.Next() {
		var r rowMeta
		if err := rows.Scan(&r.id, &r.payloadBytes, &r.createdNs); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan snapshot for prune: %w", err)
		}
		all = append(all, r)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close snapshot prune rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate snapshots for prune: %w", err)
	}
	if len(all) == 0 {
		return nil
	}

	nowLocal := refTime.In(time.Local)
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, time.Local)
	cutoffDay := todayStart.AddDate(0, 0, -limits.dailyDays).Format(time.DateOnly)

	seenDay := make(map[string]bool)
	dailyKept := 0
	kept := make([]rowMeta, 0, len(all))
	var toDelete []int64

	for i, r := range all {
		day := time.Unix(0, r.createdNs).In(time.Local).Format(time.DateOnly)
		if i < limits.recentKeep {
			kept = append(kept, r)
			seenDay[day] = true
			continue
		}
		if day >= cutoffDay && !seenDay[day] && dailyKept < limits.dailyDays {
			kept = append(kept, r)
			seenDay[day] = true
			dailyKept++
			continue
		}
		toDelete = append(toDelete, r.id)
	}

	if limits.maxCount > 0 && len(kept) > limits.maxCount {
		for _, r := range kept[limits.maxCount:] {
			toDelete = append(toDelete, r.id)
		}
		kept = kept[:limits.maxCount]
	}

	if limits.maxBytes > 0 {
		var totalBytes int64
		for _, r := range kept {
			totalBytes += r.payloadBytes
		}
		// 容量上限を超えても最新の 1 件だけは必ず保持する。
		for len(kept) > 1 && totalBytes > limits.maxBytes {
			oldest := kept[len(kept)-1]
			kept = kept[:len(kept)-1]
			totalBytes -= oldest.payloadBytes
			toDelete = append(toDelete, oldest.id)
		}
	}

	for _, id := range toDelete {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_snapshots WHERE username = ? AND id = ?`, username, id); err != nil {
			return fmt.Errorf("delete pruned snapshot %d: %w", id, err)
		}
	}
	return nil
}

// ListSyncSnapshots はユーザーのスナップショット一覧を新しい順に返す（payload_gzip は読まない）。
func (s *Store) ListSyncSnapshots(ctx context.Context, username string) ([]SyncSnapshotMeta, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT id, username, reason, client_name, client_version, os, sync_number,
			       thread_count, deleted_count, payload_sha256, payload_bytes, created_at, created_ns
			FROM sync_snapshots
			WHERE username = ?
			ORDER BY created_ns DESC, id DESC
		`, username)
	})
	if err != nil {
		return nil, fmt.Errorf("query sync snapshots: %w", err)
	}
	defer rows.Close()

	list := make([]SyncSnapshotMeta, 0)
	for rows.Next() {
		var m SyncSnapshotMeta
		if err := rows.Scan(
			&m.ID, &m.Username, &m.Reason, &m.ClientName, &m.ClientVersion, &m.OS, &m.SyncNumber,
			&m.ThreadCount, &m.DeletedCount, &m.PayloadSHA256, &m.PayloadBytes, &m.CreatedAt, &m.CreatedNs,
		); err != nil {
			return nil, fmt.Errorf("scan sync snapshot: %w", err)
		}
		list = append(list, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sync snapshots: %w", err)
	}
	return list, nil
}

// RestoreSyncSnapshot は指定スナップショットのお気に入り状態へ原子的に巻き戻す。
// 復元直前の状態は before_restore として自動保存され、復元行には server_added=1 と
// 単調増加した modified_sync が設定される（削除同期 ON 時の再削除防止）。
// clients.sync_day / sync_count / client_id / last_sync_at は変更しない。
func (s *Store) RestoreSyncSnapshot(ctx context.Context, username string, snapshotID int64) (RestoreSnapshotResult, error) {
	if snapshotID <= 0 {
		return RestoreSnapshotResult{}, ErrSnapshotNotFound
	}
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (RestoreSnapshotResult, error) {
		return s.restoreSyncSnapshotTx(ctx, tx, username, snapshotID)
	})
}

func (s *Store) restoreSyncSnapshotTx(ctx context.Context, tx *sql.Tx, username string, snapshotID int64) (RestoreSnapshotResult, error) {
	var compressed []byte
	err := tx.QueryRowContext(ctx, `
		SELECT payload_gzip FROM sync_snapshots WHERE id = ? AND username = ?
	`, snapshotID, username).Scan(&compressed)
	if err == sql.ErrNoRows {
		return RestoreSnapshotResult{}, ErrSnapshotNotFound
	}
	if err != nil {
		return RestoreSnapshotResult{}, fmt.Errorf("load sync snapshot: %w", err)
	}

	payload, err := decodeSnapshotPayload(compressed)
	if err != nil {
		return RestoreSnapshotResult{}, err
	}

	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return RestoreSnapshotResult{}, err
	}
	if currentSync.Valid && currentSync.Int64 == math.MaxInt64 {
		return RestoreSnapshotResult{}, ErrInvalidSyncNumber
	}

	existing, err := loadExistingThreads(ctx, tx, username)
	if err != nil {
		return RestoreSnapshotResult{}, err
	}
	deleted, err := loadDeletedThreads(ctx, tx, username)
	if err != nil {
		return RestoreSnapshotResult{}, err
	}

	restoreNow := nowFunc()
	savedBeforeID, err := s.saveSyncSnapshotTx(ctx, tx, username, snapshotCaptureInput{
		Reason:     SnapshotReasonBeforeRestore,
		SyncNumber: currentSync.Int64,
		Threads:    existing,
		Deleted:    deleted,
		Now:        restoreNow,
	})
	if err != nil {
		return RestoreSnapshotResult{}, err
	}

	nextSync := currentSync.Int64 + 1
	nowStr := restoreNow.UTC().Format(time.RFC3339Nano)

	if _, err := tx.ExecContext(ctx, `DELETE FROM threads WHERE username = ?`, username); err != nil {
		return RestoreSnapshotResult{}, fmt.Errorf("clear threads for restore: %w", err)
	}
	threadStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO threads (
			username, url, title, dir_name, folder, archived,
			read_value, now_value, count_value, rt_value, pt_value,
			modified_sync, updated_at, server_added
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
	`)
	if err != nil {
		return RestoreSnapshotResult{}, fmt.Errorf("prepare restore thread: %w", err)
	}
	defer threadStmt.Close()

	restoredURLs := make(map[string]struct{}, len(payload.Threads))
	for _, th := range payload.Threads {
		updatedAt := th.UpdatedAt
		if updatedAt == "" {
			updatedAt = nowStr
		}
		if _, err := threadStmt.ExecContext(
			ctx, username, th.URL, th.Title, normalizeDirName(th.Dir), th.Folder, boolToInt64(th.Archived),
			th.Read, th.Now, th.Count, th.RT, th.PT, nextSync, updatedAt,
		); err != nil {
			return RestoreSnapshotResult{}, fmt.Errorf("insert restored thread: %w", err)
		}
		restoredURLs[th.URL] = struct{}{}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM deleted_threads WHERE username = ?`, username); err != nil {
		return RestoreSnapshotResult{}, fmt.Errorf("clear deleted threads for restore: %w", err)
	}
	deletedStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO deleted_threads (
			username, url, deleted_sync, updated_at, title, dir_name,
			folder, archived, read_value, now_value, count_value
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return RestoreSnapshotResult{}, fmt.Errorf("prepare restore deleted thread: %w", err)
	}
	defer deletedStmt.Close()

	restoredDeleted := 0
	for _, d := range payload.DeletedThreads {
		if _, exists := restoredURLs[d.URL]; exists {
			continue
		}
		updatedAt := d.UpdatedAt
		if updatedAt == "" {
			updatedAt = nowStr
		}
		if _, err := deletedStmt.ExecContext(
			ctx, username, d.URL, d.DeletedSync, updatedAt, d.Title, d.Dir,
			d.Folder, boolToInt64(d.Archived), d.Read, d.Now, d.Count,
		); err != nil {
			return RestoreSnapshotResult{}, fmt.Errorf("insert restored deleted thread: %w", err)
		}
		restoredDeleted++
	}

	if payload.HasExtraGroups || payload.ExtraGroupsXML != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO account_extra_groups (username, xml) VALUES (?, ?)
			ON CONFLICT(username) DO UPDATE SET xml = excluded.xml
		`, username, payload.ExtraGroupsXML); err != nil {
			return RestoreSnapshotResult{}, fmt.Errorf("restore extra groups: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM account_extra_groups WHERE username = ?`, username); err != nil {
			return RestoreSnapshotResult{}, fmt.Errorf("clear extra groups for restore: %w", err)
		}
	}

	if err := cleanupOrphanedNextLinksTx(ctx, tx, username, payload.Threads, payload.DeletedThreads); err != nil {
		return RestoreSnapshotResult{}, err
	}

	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, ""); err != nil {
		return RestoreSnapshotResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return RestoreSnapshotResult{}, fmt.Errorf("commit restore tx: %w", err)
	}

	return RestoreSnapshotResult{
		SnapshotID:      snapshotID,
		RestoredThreads: len(payload.Threads),
		RestoredDeleted: restoredDeleted,
		NewSyncNumber:   nextSync,
		SavedBeforeID:   savedBeforeID,
	}, nil
}

// cleanupOrphanedNextLinksTx は復元後の threads にも deleted_threads にも存在しない
// next_url（CanonicalThreadIdentity 照合）を持つ解決済み thread_next_links 行を削除する。
// 未解決行および復元後に存在する解決済み行は保持する。
func cleanupOrphanedNextLinksTx(ctx context.Context, tx *sql.Tx, username string, threads []snapshotThread, deleted []snapshotDeletedThread) error {
	restoredIdents := make(map[string]bool, len(threads)+len(deleted))
	for _, th := range threads {
		restoredIdents[dat.CanonicalThreadIdentity(th.URL)] = true
	}
	for _, d := range deleted {
		restoredIdents[dat.CanonicalThreadIdentity(d.URL)] = true
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT source_url, next_url
		FROM thread_next_links
		WHERE username = ? AND resolved = 1 AND next_url <> ''
	`, username)
	if err != nil {
		return fmt.Errorf("query thread_next_links for restore cleanup: %w", err)
	}
	var toDelete []string
	for rows.Next() {
		var srcURL, nextURL string
		if err := rows.Scan(&srcURL, &nextURL); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan thread_next_links for restore cleanup: %w", err)
		}
		if !restoredIdents[dat.CanonicalThreadIdentity(nextURL)] {
			toDelete = append(toDelete, srcURL)
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close thread_next_links restore rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate thread_next_links for restore cleanup: %w", err)
	}

	for _, srcURL := range toDelete {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM thread_next_links
			WHERE username = ? AND source_url = ? AND resolved = 1
		`, username, srcURL); err != nil {
			return fmt.Errorf("delete orphaned thread_next_link: %w", err)
		}
	}
	return nil
}
