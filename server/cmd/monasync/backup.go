package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/store"
)

type backupJob struct {
	label string
	src   string
	dst   string
	key   []byte
}

// runBackup は `monasync backup [-out <path> | <path>] [-date YYYY-MM-DD]` を実行する。
// 通常起動と同じ環境変数（MONASYNC_DB_PATH / MONASYNC_DB_KEY / MONASYNC_DB_KEY_FILE）を使い、
// ユーザー DB に加えて対象日（既定はローカル当日）の日次読み込み DB・書き込み DB だけを
// VACUUM INTO で整合性のあるスナップショットとして書き出す。過去日のファイルは対象外とする。
func runBackup(ctx context.Context, args []string, errOut io.Writer) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(errOut)
	outFlag := fs.String("out", "", "バックアップ出力先（.db ファイルパスまたはディレクトリ）")
	dateFlag := fs.String("date", "", "バックアップ対象の履歴日付（YYYY-MM-DD、既定はローカル当日）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	outPath := strings.TrimSpace(*outFlag)
	rest := fs.Args()
	if outPath != "" && len(rest) > 0 {
		return fmt.Errorf("出力先は -out か位置引数のどちらか一方だけ指定してや")
	}
	if outPath == "" {
		if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
			return fmt.Errorf("使い方: monasync backup [-out <出力先>] [-date YYYY-MM-DD] [<出力先>]")
		}
		outPath = strings.TrimSpace(rest[0])
	}

	targetDay := strings.TrimSpace(*dateFlag)
	if targetDay == "" {
		targetDay = time.Now().In(time.Local).Format(time.DateOnly)
	}
	if !store.ValidDay(targetDay) {
		return fmt.Errorf("日付は YYYY-MM-DD 形式で指定してや (%q)", targetDay)
	}

	dbCfg, err := config.LoadDBConfig()
	if err != nil {
		return fmt.Errorf("設定の読み込みあかんかったわ: %w", err)
	}

	userDst := resolveBackupUserDst(dbCfg.DBPath, outPath)
	jobs, err := buildBackupJobs(dbCfg, userDst, targetDay)
	if err != nil {
		return err
	}
	if err := validateBackupJobs(jobs); err != nil {
		return err
	}

	written := make([]string, 0, len(jobs))
	for _, job := range jobs {
		if err := dbopen.Backup(ctx, job.src, job.dst, job.key); err != nil {
			for _, p := range written {
				_ = os.Remove(p)
				_ = os.Remove(p + "-wal")
				_ = os.Remove(p + "-shm")
			}
			return fmt.Errorf("%s (%s): %w", job.label, job.dst, err)
		}
		written = append(written, job.dst)
	}

	log.Printf("backup: スナップショットを %d 件書き出したで (対象日 %s, ユーザーDB %s)", len(written), targetDay, userDst)
	return nil
}

func resolveBackupUserDst(srcUserDB, outPath string) string {
	info, err := os.Stat(outPath)
	isExistingDir := err == nil && info.IsDir()
	if !isExistingDir && strings.EqualFold(filepath.Ext(outPath), ".db") {
		return outPath
	}
	return filepath.Join(outPath, filepath.Base(srcUserDB))
}

func buildBackupJobs(dbCfg config.DBConfig, userDst, targetDay string) ([]backupJob, error) {
	derive := func(info string) ([]byte, error) {
		if len(dbCfg.DBMasterKey) != dbopen.KeySize {
			return nil, nil
		}
		return dbopen.DeriveKey(dbCfg.DBMasterKey, info)
	}

	userKey, err := derive(dbopen.InfoMainDB)
	if err != nil {
		return nil, fmt.Errorf("ユーザー DB 鍵の派生あかんかったわ: %w", err)
	}
	jobs := []backupJob{
		{label: "user", src: dbCfg.DBPath, dst: userDst, key: userKey},
	}

	readSrc := store.ReadDBPath(dbCfg.DBPath, targetDay)
	readExists, err := inspectOptionalBackupSource("read", readSrc)
	if err != nil {
		return nil, err
	}
	if readExists {
		readKey, err := derive(dbopen.ReadDBInfo(targetDay))
		if err != nil {
			return nil, fmt.Errorf("読み込み DB 鍵の派生あかんかったわ: %w", err)
		}
		jobs = append(jobs, backupJob{
			label: "read",
			src:   readSrc,
			dst:   store.ReadDBPath(userDst, targetDay),
			key:   readKey,
		})
	}

	postSrc := store.PostDBPath(dbCfg.DBPath, targetDay)
	postExists, err := inspectOptionalBackupSource("post", postSrc)
	if err != nil {
		return nil, err
	}
	if postExists {
		postKey, err := derive(dbopen.PostDBInfo(targetDay))
		if err != nil {
			return nil, fmt.Errorf("書き込み DB 鍵の派生あかんかったわ: %w", err)
		}
		jobs = append(jobs, backupJob{
			label: "post",
			src:   postSrc,
			dst:   store.PostDBPath(userDst, targetDay),
			key:   postKey,
		})
	}

	return jobs, nil
}

func inspectOptionalBackupSource(label, path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("backup (%s): source DB not accessible: %w", label, err)
	}
	if info.IsDir() {
		return false, fmt.Errorf("backup (%s): source DB path is a directory: %s", label, path)
	}
	return true, nil
}

func validateBackupJobs(jobs []backupJob) error {
	for _, job := range jobs {
		if _, err := os.Stat(job.src); err != nil {
			return fmt.Errorf("backup (%s): source DB not accessible: %w", job.label, err)
		}
		srcAbs, err := filepath.Abs(job.src)
		if err != nil {
			return fmt.Errorf("backup (%s): resolve source path: %w", job.label, err)
		}
		dstAbs, err := filepath.Abs(job.dst)
		if err != nil {
			return fmt.Errorf("backup (%s): resolve destination path: %w", job.label, err)
		}
		if srcAbs == dstAbs {
			return fmt.Errorf("backup (%s): destination path must differ from source DB path", job.label)
		}
		if _, err := os.Stat(dstAbs); err == nil {
			return fmt.Errorf("backup (%s): destination file already exists: %s", job.label, job.dst)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("backup (%s): stat destination: %w", job.label, err)
		}
	}
	return nil
}
