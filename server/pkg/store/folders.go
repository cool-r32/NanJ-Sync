package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// normalizeFolderName はフォルダ名を整えるやつや: 前後の空白を取るだけや。
// 空文字は「未分類」の意味やから、そのまま返すで。
// 長さの上限は設けへん (Plan.md に指定なし)。
func normalizeFolderName(folder string) string {
	return strings.TrimSpace(folder)
}

// ListFolders はそのユーザーのフォルダ一覧を返すやつや (WishList 24)。
// threads の folder 値から集計するで: 空文字 (未分類) は入れへん。名前順や。
func (s *Store) ListFolders(ctx context.Context, username string) ([]string, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT DISTINCT folder
			FROM threads
			WHERE username = ? AND folder <> ''
			ORDER BY folder
		`, username)
	})
	if err != nil {
		return nil, fmt.Errorf("query folders: %w", err)
	}
	defer rows.Close()

	folders := make([]string, 0)
	for rows.Next() {
		var folder string
		if err := rows.Scan(&folder); err != nil {
			return nil, fmt.Errorf("scan folder: %w", err)
		}
		folders = append(folders, folder)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate folders: %w", err)
	}
	return folders, nil
}

// MoveThreadToFolder はスレ1件を指定フォルダへ移すやつや (WishList 24)。
// folder が空文字なら未分類に戻すで。
// そのスレが無ければ false を返すで。値が変わったときは
// modified_sync も進めて古い端末同期からの誤削除を防ぐんや。
func (s *Store) MoveThreadToFolder(ctx context.Context, username, url, folder string) (bool, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return false, nil
	}
	folder = normalizeFolderName(folder)
	moved, err := withWriteTxResult(s, ctx, func(tx *sql.Tx) (bool, error) {
		return s.moveThreadToFolderTx(ctx, tx, username, url, folder)
	})
	if err != nil {
		return false, fmt.Errorf("move thread to folder: %w", err)
	}
	return moved, nil
}

func (s *Store) moveThreadToFolderTx(ctx context.Context, tx *sql.Tx, username, url, folder string) (bool, error) {
	var currentFolder string
	err := tx.QueryRowContext(ctx, `SELECT folder FROM threads WHERE username = ? AND url = ?`, username, url).Scan(&currentFolder)
	if err == sql.ErrNoRows {
		return false, tx.Commit()
	}
	if err != nil {
		return false, err
	}
	if currentFolder == folder {
		return true, tx.Commit()
	}

	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return false, err
	}
	nextSync := currentSync.Int64 + 1
	if _, err := tx.ExecContext(ctx, `
		UPDATE threads
		SET folder = ?, modified_sync = ?
		WHERE username = ? AND url = ?
	`, folder, nextSync, username, url); err != nil {
		return false, err
	}
	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, ""); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// DeleteFolder はフォルダを消すやつや (WishList 24)。そのフォルダのスレは未分類に戻すで。
func (s *Store) DeleteFolder(ctx context.Context, username, folder string) (int64, error) {
	folder = normalizeFolderName(folder)
	if folder == "" {
		return 0, nil
	}
	affected, err := withWriteTxResult(s, ctx, func(tx *sql.Tx) (int64, error) {
		return s.deleteFolderTx(ctx, tx, username, folder)
	})
	if err != nil {
		return 0, fmt.Errorf("delete folder: %w", err)
	}
	return affected, nil
}

func (s *Store) deleteFolderTx(ctx context.Context, tx *sql.Tx, username, folder string) (int64, error) {
	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return 0, err
	}
	nextSync := currentSync.Int64 + 1
	result, err := tx.ExecContext(ctx, `
		UPDATE threads
		SET folder = '', modified_sync = ?
		WHERE username = ? AND folder = ?
	`, nextSync, username, folder)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete folder rows affected: %w", err)
	}
	if affected > 0 {
		if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, ""); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return affected, nil
}
