package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// SettingDeletionSyncEnabled は Phase 4 削除同期向けの設定キー。
// 未設定か、"1" 以外の値の場合は OFF を意味する。
const SettingDeletionSyncEnabled = "deletion_sync_enabled"

func loadDeletionSyncEnabled(ctx context.Context, tx *sql.Tx, username string) (bool, error) {
	var value string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE username = ? AND key = ?`, username, SettingDeletionSyncEnabled).Scan(&value)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load setting: %w", err)
	}
	return value == "1", nil
}

// GetSetting は設定値と、その設定が存在するかどうかを返す。
func (s *Store) GetSetting(ctx context.Context, username string, key string) (string, bool, error) {
	var value string
	err := retryOnLockedErr(ctx, func() error {
		return s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE username = ? AND key = ?`, username, key).Scan(&value)
	})
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get setting: %w", err)
	}
	return value, true, nil
}

// SetSetting は設定値を保存する。
func (s *Store) SetSetting(ctx context.Context, username string, key, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	err := retryOnLockedErr(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO settings (username, key, value) VALUES (?, ?, ?)
			ON CONFLICT(username, key) DO UPDATE SET value = excluded.value
		`, username, key, value)
		return err
	})
	if err != nil {
		return fmt.Errorf("set setting: %w", err)
	}
	return nil
}

type boolSettingMode int

const (
	// boolDefaultFalse: 未設定・"1" 以外は false (found && value == "1")
	boolDefaultFalse boolSettingMode = iota
	// boolDefaultTruePermissive: 未設定・"0" 以外は true (!found || value != "0")
	boolDefaultTruePermissive
	// boolDefaultTrueStrict: 未設定は true、保存済みは "1" のみ true (!found || value == "1")
	boolDefaultTrueStrict
)

func (s *Store) getBoolSetting(ctx context.Context, username, key string, mode boolSettingMode) (bool, error) {
	defaultVal := mode != boolDefaultFalse
	value, found, err := s.GetSetting(ctx, username, key)
	if err != nil {
		return defaultVal, err
	}
	switch mode {
	case boolDefaultTruePermissive:
		return !found || value != "0", nil
	case boolDefaultTrueStrict:
		return !found || value == "1", nil
	default:
		return found && value == "1", nil
	}
}

func (s *Store) setBoolSetting(ctx context.Context, username, key string, enabled bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	return s.SetSetting(ctx, username, key, value)
}

// DeletionSyncEnabled は Phase 4 削除同期設定を報告する。
func (s *Store) DeletionSyncEnabled(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingDeletionSyncEnabled, boolDefaultFalse)
}

// SetDeletionSyncEnabled は Phase 4 削除同期設定を保存する。
func (s *Store) SetDeletionSyncEnabled(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingDeletionSyncEnabled, enabled)
}

// SettingDefaultViewMode は WebUI のデフォルトスレッド表示モード
// 向けの設定キー。"tree" はツリー表示をデフォルトにし、
// "normal" (または未設定・その他の値) は時系列表示を保持する。
// これはユーザーごとの設定 (WishList 06) — スレごとの表示の記憶は
// 意図的に作っていない。
const SettingDefaultViewMode = "default_view_mode"

// DefaultViewTree はツリー表示が WebUI のデフォルトスレッド表示かどうかを報告する。
// デフォルト (設定が保存されていない場合) は
// false: ユーザーがオプトインするまではスレは通常表示で開く。
func (s *Store) DefaultViewTree(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingDefaultViewMode)
	if err != nil {
		return false, err
	}
	return found && value == "tree", nil
}

// SetDefaultViewTree はデフォルトスレッド表示設定を保存する。
func (s *Store) SetDefaultViewTree(ctx context.Context, username string, tree bool) error {
	value := "normal"
	if tree {
		value = "tree"
	}
	return s.SetSetting(ctx, username, SettingDefaultViewMode, value)
}

// SettingFontSizePercent は WebUI のフォントサイズ向けの設定キー。
// ブラウザのデフォルトルートフォントサイズに対する割合であり、
// 100 はページが設計されたサイズで、設定はそこから全部の画面を
// 縮小する。表示モードと同じくユーザーごとの設定 (WishList 06) —
// ページごとや画面ごとのフォントサイズは意図的に作っていない。
const SettingFontSizePercent = "font_size_percent"

const (
	FontSizeDefaultPercent = 100
	FontSizeMinPercent     = 50
	FontSizeMaxPercent     = 100
)

// ClampFontSizePercent はフォントサイズの割合をサポート範囲に収める。
func ClampFontSizePercent(percent int) int {
	if percent < FontSizeMinPercent {
		return FontSizeMinPercent
	}
	if percent > FontSizeMaxPercent {
		return FontSizeMaxPercent
	}
	return percent
}

// FontSizePercent は WebUI のフォントサイズ設定を報告する。
// デフォルト (設定が保存されていないか、保存された値が解析できない
// 場合) は 100 — ページが設計されたサイズである。サポート範囲
// 外の保存された数値はその範囲へクランプされるため、壊れた値が
// UI を使えなくすることは決してない。
func (s *Store) FontSizePercent(ctx context.Context, username string) (int, error) {
	value, found, err := s.GetSetting(ctx, username, SettingFontSizePercent)
	if err != nil {
		return FontSizeDefaultPercent, err
	}
	if !found {
		return FontSizeDefaultPercent, nil
	}
	percent, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return FontSizeDefaultPercent, nil
	}
	return ClampFontSizePercent(percent), nil
}

// SetFontSizePercent はフォントサイズ設定をサポート範囲へクランプして保存する。
func (s *Store) SetFontSizePercent(ctx context.Context, username string, percent int) error {
	return s.SetSetting(ctx, username, SettingFontSizePercent, strconv.Itoa(ClampFontSizePercent(percent)))
}

// SettingTheme は WebUI のテーマ向けの設定キーで、
// light / dark / auto / hai のいずれかを取る。フォントサイズと
// 同じくユーザーごとの設定 (WishList 06) — ページごとの
// テーマは意図的に作っていない。
const SettingTheme = "theme"

// テーマの値: light が今の見た目、dark がダーク、
// auto は端末の設定 (prefers-color-scheme) に合わせる。
// hai は 2005 年の旧サイト風の見た目 (灰色の背景に
// オレンジのアクセント、Tahoma) で、色もフォントも
// 一緒に変わるテーマだけの決まりである。文字の大きさは
// フォントサイズ設定に従う (75% で 12px 相当)。
const (
	ThemeLight   = "light"
	ThemeDark    = "dark"
	ThemeAuto    = "auto"
	ThemeHai     = "hai"
	ThemeDefault = ThemeLight
)

// NormalizeTheme はテーマ値を light/dark/auto/hai のいずれかへ正規化する。
func NormalizeTheme(value string) string {
	switch strings.TrimSpace(value) {
	case ThemeDark:
		return ThemeDark
	case ThemeAuto:
		return ThemeAuto
	case ThemeHai:
		return ThemeHai
	default:
		return ThemeLight
	}
}

// Theme は WebUI のテーマ設定を報告する。デフォルト
// (設定が保存されていないか、保存された値が不明な場合)
// は light — 今の見た目である。
func (s *Store) Theme(ctx context.Context, username string) (string, error) {
	value, found, err := s.GetSetting(ctx, username, SettingTheme)
	if err != nil {
		return ThemeDefault, err
	}
	if !found {
		return ThemeDefault, nil
	}
	return NormalizeTheme(value), nil
}

// SetTheme は不明な値を light へ正規化してテーマ設定を保存する。
func (s *Store) SetTheme(ctx context.Context, username string, theme string) error {
	return s.SetSetting(ctx, username, SettingTheme, NormalizeTheme(theme))
}

// SettingThumbEnabled / SettingThumbMosaic は画像サムネイル
// 表示向けの設定キー (WishList 13)。ChMate の「サムネイル・
// 画像」「セーフモード」と同型で、表示 ON/OFF とモザイク
// ON/OFF を別々に持つ。どちらもユーザーごとの設定
// (WishList 06) — スレごと・ページごとの記憶は作らない。
// 既定は両方 ON: サムネイルは出すがモザイクで伏せて、
// クリックで鮮明化する安全側の形である。"0" のときだけ OFF で、
// 未設定またはその他の値は既定の ON として扱う。
const (
	SettingThumbEnabled = "thumb_enabled"
	SettingThumbMosaic  = "thumb_mosaic"
)

// ThumbEnabled は画像サムネイル表示が有効かどうかを報告する。既定は true。
func (s *Store) ThumbEnabled(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingThumbEnabled, boolDefaultTruePermissive)
}

// SetThumbEnabled は画像サムネイル表示設定を保存する。
func (s *Store) SetThumbEnabled(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingThumbEnabled, enabled)
}

// ThumbMosaic はサムネイルをモザイク (ぼかし) で伏せるかどうかを報告する。既定は true。
func (s *Store) ThumbMosaic(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingThumbMosaic, boolDefaultTruePermissive)
}

// SetThumbMosaic はモザイク設定を保存する。
func (s *Store) SetThumbMosaic(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingThumbMosaic, enabled)
}

// SettingCheckFreshOnOpen はスレを開いたときに新着チェック (差分取得)
// をするかどうかの設定キー。ユーザーごとの設定 — ページごとの
// 記憶は作らない。既定は OFF: 新着チェックは新着チェックボタン
// だけが行う。ON の場合は従来どおり、開くときに差分だけ取得して
// 総数を更新する。
const SettingCheckFreshOnOpen = "check_fresh_on_open"

// CheckFreshOnOpen はスレを開いたときに新着チェックをするかどうかを報告する。既定は false。
func (s *Store) CheckFreshOnOpen(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingCheckFreshOnOpen, boolDefaultFalse)
}

// SetCheckFreshOnOpen はスレを開いたときの新着チェック設定を保存する。
func (s *Store) SetCheckFreshOnOpen(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingCheckFreshOnOpen, enabled)
}

// SettingShowArchivedThreads は DAT落ちスレをスレ一覧に表示するかどうかの設定キー。
const SettingShowArchivedThreads = "show_archived_threads"

// ShowArchivedThreads は DAT落ちスレをスレ一覧に表示するかどうかを報告する。既定は true。
func (s *Store) ShowArchivedThreads(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingShowArchivedThreads, boolDefaultTrueStrict)
}

// SetShowArchivedThreads は DAT落ちスレの表示設定を保存する。
func (s *Store) SetShowArchivedThreads(ctx context.Context, username string, show bool) error {
	return s.setBoolSetting(ctx, username, SettingShowArchivedThreads, show)
}

// SettingAutoNextThread は DAT 落ち時に次スレを自動検索・お気に入り登録する設定キー。
const SettingAutoNextThread = "auto_next_thread"

// AutoNextThreadEnabled は次スレの自動お気に入り登録が有効かどうかを返す。既定は true。
func (s *Store) AutoNextThreadEnabled(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingAutoNextThread, boolDefaultTrueStrict)
}

// SetAutoNextThreadEnabled は次スレの自動お気に入り登録設定を保存する。
func (s *Store) SetAutoNextThreadEnabled(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingAutoNextThread, enabled)
}

// SettingNGChainAboon は連鎖あぼーん (WishList 22) の設定キー。
const SettingNGChainAboon = "ng_chain_aboon"

// NGChainAboon は連鎖あぼーんをするかどうかを報告する。既定は false。
func (s *Store) NGChainAboon(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingNGChainAboon, boolDefaultFalse)
}

// SetNGChainAboon は連鎖あぼーん設定を保存する。
func (s *Store) SetNGChainAboon(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingNGChainAboon, enabled)
}

// SettingNGIDCountThreshold は ID のスレ内合計回数による自動あぼーん閾値の設定キー。
// 0 で無効（既定）、負数・不正値は 0 として扱う。1 は保存上そのまま保持するが、
// 消費側では全レスあぼーん事故を避けるため無効（2 以上で有効）として扱う。
const SettingNGIDCountThreshold = "ng_id_count_threshold"

// NormalizeNGIDCountThreshold は自動あぼーん閾値を正規化する（負数は 0 に戻す）。
func NormalizeNGIDCountThreshold(threshold int) int {
	if threshold < 0 {
		return 0
	}
	return threshold
}

// NGIDCountThreshold は ID 回数による自動あぼーんの閾値を返す。
// 未設定・解析不能・負数の場合は 0（無効）を返す。
func (s *Store) NGIDCountThreshold(ctx context.Context, username string) (int, error) {
	value, found, err := s.GetSetting(ctx, username, SettingNGIDCountThreshold)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, nil
	}
	threshold, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, nil
	}
	return NormalizeNGIDCountThreshold(threshold), nil
}

// SetNGIDCountThreshold は ID 回数による自動あぼーん閾値を正規化して保存する。
func (s *Store) SetNGIDCountThreshold(ctx context.Context, username string, threshold int) error {
	return s.SetSetting(ctx, username, SettingNGIDCountThreshold, strconv.Itoa(NormalizeNGIDCountThreshold(threshold)))
}

// SettingBBSMenuURL は板移動の解決が参照する BBS メニューの
// 場所向けの設定キー (WishList 04)。
// 保存された値は設定フォームからの生テキストであり、""
// (または未設定の場合) は組み込みデフォルトを意味する。有効性は
// 消費側の関心事 (dat.ValidMenuURL を参照): 使えない値は
// デフォルトへフォールバックし、解決を壊してはならない。
// SettingBBSMenuURLs (WishList 10) に取って代わられており、リスト導入
// 前のストア向けの移行元として残している。
const SettingBBSMenuURL = "bbsmenu_url"

// BBSMenuURL は保存された BBS メニュー URL を返す。未保存なら ""。
func (s *Store) BBSMenuURL(ctx context.Context, username string) (string, error) {
	value, found, err := s.GetSetting(ctx, username, SettingBBSMenuURL)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return strings.TrimSpace(value), nil
}

// SetBBSMenuURL は BBS メニュー URL 設定を保存する。
func (s *Store) SetBBSMenuURL(ctx context.Context, username string, raw string) error {
	return s.SetSetting(ctx, username, SettingBBSMenuURL, strings.TrimSpace(raw))
}

// SettingBBSMenuURLs は BBS メニュー URL リスト向けの設定キー
// (WishList 10)。最大 5 つのメニューの場所を一つの改行結合値として
// 保存し、リストをスロット順で原子的に読み書きする。
// WishList 04 の単一 URL の SettingBBSMenuURL に取って代わる。
// 保存された値は設定フォームからの生テキスト (1 行に 1 URL、空の
// スロットには空行) であり、有効性は消費側の関心事
// (dat.ConfiguredMenuURLs を参照): 無効なエントリはここではなく
// 消費側でスキップされるため、不正な行が保存を
// 壊したり周囲のエントリを隠したりすることはない。
const SettingBBSMenuURLs = "bbsmenu_urls"

// BBSMenuURLs は保存された BBS メニュー URL リストを生の
// 改行結合形式で返す。何も保存されていなければ "" を返す。
//
// 移行 (WishList 10): リスト導入前のストアには SettingBBSMenuURL の
// 下に WishList 04 の単一 URL しかない。その値はリストの
// 内容として報告される — 消費側が行を分割すればスロット 1 に
// なる — ため、既存のカスタムメニューは決して失われない。
// リストキーが存在すれば (空で保存されていても SetSetting はそれを
// 存在する行として記録する)、リストキーが常に優先され、
// レガシー値はリストを消しても復活しない。
func (s *Store) BBSMenuURLs(ctx context.Context, username string) (string, error) {
	value, found, err := s.GetSetting(ctx, username, SettingBBSMenuURLs)
	if err != nil {
		return "", err
	}
	if found {
		return value, nil
	}
	legacy, found, err := s.GetSetting(ctx, username, SettingBBSMenuURL)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return strings.TrimSpace(legacy), nil
}

// SetBBSMenuURLs は BBS メニュー URL リストを保存する。
func (s *Store) SetBBSMenuURLs(ctx context.Context, username string, raw string) error {
	return s.SetSetting(ctx, username, SettingBBSMenuURLs, strings.TrimSpace(raw))
}

// SettingPostUseUplift / SettingPostUseDonguri はサーバー側資格情報チェックボックスの
// 前回選択状態をユーザーごとに記憶する設定キー。既定は両方 OFF（未設定または "1" 以外は false）。
// 記憶するのはチェック状態（"1" / "0"）のみで、資格情報そのものは保存しない。
const (
	SettingPostUseUplift  = "post_use_uplift"
	SettingPostUseDonguri = "post_use_donguri"
)

// PostUseUplift はサーバー側 UPLIFT チェックボックスの記憶状態を返す。既定は false。
func (s *Store) PostUseUplift(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingPostUseUplift, boolDefaultFalse)
}

// SetPostUseUplift はサーバー側 UPLIFT チェックボックスの記憶状態を保存する。
func (s *Store) SetPostUseUplift(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingPostUseUplift, enabled)
}

// PostUseDonguri はサーバー側どんぐりチェックボックスの記憶状態を返す。既定は false。
func (s *Store) PostUseDonguri(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingPostUseDonguri, boolDefaultFalse)
}

// SetPostUseDonguri はサーバー側どんぐりチェックボックスの記憶状態を保存する。
func (s *Store) SetPostUseDonguri(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingPostUseDonguri, enabled)
}
