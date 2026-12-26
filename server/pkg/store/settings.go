package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// SettingDeletionSyncEnabled は Phase 4 削除同期向けの設定キーや。
// あらへんか、"1" 以外の値やったら OFF っちゅう意味やで。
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

// GetSetting は設定値と、そいつが存在するかどうかを返すんや。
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

// SetSetting は設定値を保存するんや。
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

// DeletionSyncEnabled は Phase 4 削除同期設定を報告するんや。
func (s *Store) DeletionSyncEnabled(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingDeletionSyncEnabled, boolDefaultFalse)
}

// SetDeletionSyncEnabled は Phase 4 削除同期設定を保存するんや。
func (s *Store) SetDeletionSyncEnabled(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingDeletionSyncEnabled, enabled)
}

// SettingDefaultViewMode は WebUI のデフォルトスレッド表示モード
// 向けの設定キーや: "tree" はツリー表示をデフォルトにして、
// "normal" (かあらへんか、その他の値や) は時系列表示を保持するんや。
// これはユーザーごとの設定やねん (WishList 06) — スレごとの表示の記憶は
// わざわざ作っとらんのやで。
const SettingDefaultViewMode = "default_view_mode"

// DefaultViewTree はツリー表示が WebUI のデフォルトスレッド表示かどうかを報告するんや。
// デフォルト (設定が保存されてへん場合) は
// false や: ユーザーがオプトインするまではスレは通常表示で開くんやで。
func (s *Store) DefaultViewTree(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingDefaultViewMode)
	if err != nil {
		return false, err
	}
	return found && value == "tree", nil
}

// SetDefaultViewTree はデフォルトスレッド表示設定を保存するんや。
func (s *Store) SetDefaultViewTree(ctx context.Context, username string, tree bool) error {
	value := "normal"
	if tree {
		value = "tree"
	}
	return s.SetSetting(ctx, username, SettingDefaultViewMode, value)
}

// SettingFontSizePercent は WebUI のフォントサイズ向けの設定キーや、
// ブラウザのデフォルトルートフォントサイズに対する割合やねん:
// 100 はページが設計されたサイズで、設定はそこから全部の画面を
// 縮小するんや。表示モードと同じでこれはユーザーごとの設定やねん (WishList 06) —
// ページごとや画面ごとのフォントサイズはわざわざ作っとらんのやで。
const SettingFontSizePercent = "font_size_percent"

const (
	FontSizeDefaultPercent = 100
	FontSizeMinPercent     = 50
	FontSizeMaxPercent     = 100
)

// ClampFontSizePercent はフォントサイズの割合をサポート範囲に収めるんや。
func ClampFontSizePercent(percent int) int {
	if percent < FontSizeMinPercent {
		return FontSizeMinPercent
	}
	if percent > FontSizeMaxPercent {
		return FontSizeMaxPercent
	}
	return percent
}

// FontSizePercent は WebUI のフォントサイズ設定を報告するんや。
// デフォルト (設定が保存されてへんか、保存された値が解析できん
// 場合) は 100 や — ページが設計されたサイズやねん。サポート範囲の
// 外の保存された数値はその範囲へクランプされるから、壊れた値が
// UI を使えんようにすることは決してあらへんのやで。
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

// SetFontSizePercent はフォントサイズ設定を保存するんや、サポート範囲へクランプしてな。
func (s *Store) SetFontSizePercent(ctx context.Context, username string, percent int) error {
	return s.SetSetting(ctx, username, SettingFontSizePercent, strconv.Itoa(ClampFontSizePercent(percent)))
}

// SettingTheme は WebUI のテーマ向けの設定キーや、
// light / dark / auto / hai のいずれかやねん: フォントサイズと
// 同じでユーザーごとの設定や (WishList 06) — ページごとの
// テーマはわざわざ作っとらんのやで。
const SettingTheme = "theme"

// テーマの値や: light が今の見た目、dark がダーク、
// auto は端末の設定 (prefers-color-scheme) に合わせるんや。
// hai は 2005 年の旧サイト風の見た目 (灰色の背景に
// オレンジのアクセント、Tahoma) で、色もフォントも
// 一緒に変わるテーマだけの決まりや。文字の大きさは
// フォントサイズ設定に従うで (75% で 12px 相当)。
const (
	ThemeLight   = "light"
	ThemeDark    = "dark"
	ThemeAuto    = "auto"
	ThemeHai     = "hai"
	ThemeDefault = ThemeLight
)

// NormalizeTheme はテーマ値を light/dark/auto/hai のいずれかへ正規化するんや。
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

// Theme は WebUI のテーマ設定を報告するんや。デフォルト
// (設定が保存されてへんか、保存された値が知らんもんの場合)
// は light や — 今の見た目やねん。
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

// SetTheme はテーマ設定を保存するんや、不明な値は light へ正規化してな。
func (s *Store) SetTheme(ctx context.Context, username string, theme string) error {
	return s.SetSetting(ctx, username, SettingTheme, NormalizeTheme(theme))
}

// SettingThumbEnabled / SettingThumbMosaic は画像サムネイル
// 表示向けの設定キーや (WishList 13): ChMate の「サムネイル・
// 画像」「セーフモード」と同型で、表示 ON/OFF とモザイク
// ON/OFF を別々に持つんや。どっちもユーザーごとの設定や
// (WishList 06) — スレごと・ページごとの記憶は作らへんで。
// 既定は両方 ON や: サムネイルは出すけどモザイクで伏せて、
// クリックで鮮明化する安全側の形やで。"0" のときだけ OFF で、
// あらへんかその他の値は既定の ON として扱うんや。
const (
	SettingThumbEnabled = "thumb_enabled"
	SettingThumbMosaic  = "thumb_mosaic"
)

// ThumbEnabled は画像サムネイル表示が有効かどうかを報告するんや。既定は true やで。
func (s *Store) ThumbEnabled(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingThumbEnabled, boolDefaultTruePermissive)
}

// SetThumbEnabled は画像サムネイル表示設定を保存するんや。
func (s *Store) SetThumbEnabled(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingThumbEnabled, enabled)
}

// ThumbMosaic はサムネイルをモザイク (ぼかし) で伏せるかどうかを報告するんや。既定は true やで。
func (s *Store) ThumbMosaic(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingThumbMosaic, boolDefaultTruePermissive)
}

// SetThumbMosaic はモザイク設定を保存するんや。
func (s *Store) SetThumbMosaic(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingThumbMosaic, enabled)
}

// SettingCheckFreshOnOpen はスレを開いたときに新着チェック (差分取得)
// をするかどうかの設定キーや。ユーザーごとの設定や — ページごとの
// 記憶は作らへんで。既定は OFF や: 新着チェックは新着チェックボタン
// だけがやるんや。ON やと今まで通り、開くときに差分だけ取りに行って
// 総数を更新するで。
const SettingCheckFreshOnOpen = "check_fresh_on_open"

// CheckFreshOnOpen はスレを開いたときに新着チェックをするかどうかを報告するんや。既定は false やで。
func (s *Store) CheckFreshOnOpen(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingCheckFreshOnOpen, boolDefaultFalse)
}

// SetCheckFreshOnOpen はスレを開いたときの新着チェック設定を保存するんや。
func (s *Store) SetCheckFreshOnOpen(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingCheckFreshOnOpen, enabled)
}

// SettingShowArchivedThreads は DAT落ちスレをスレ一覧に表示するかどうかの設定キーや。
const SettingShowArchivedThreads = "show_archived_threads"

// ShowArchivedThreads は DAT落ちスレをスレ一覧に表示するかどうかを報告するんや。既定は true やで。
func (s *Store) ShowArchivedThreads(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingShowArchivedThreads, boolDefaultTrueStrict)
}

// SetShowArchivedThreads は DAT落ちスレの表示設定を保存するんや。
func (s *Store) SetShowArchivedThreads(ctx context.Context, username string, show bool) error {
	return s.setBoolSetting(ctx, username, SettingShowArchivedThreads, show)
}

// SettingNGChainAboon は連鎖あぼーん (WishList 22) の設定キーや。
const SettingNGChainAboon = "ng_chain_aboon"

// NGChainAboon は連鎖あぼーんをするかどうかを報告するんや。既定は false やで。
func (s *Store) NGChainAboon(ctx context.Context, username string) (bool, error) {
	return s.getBoolSetting(ctx, username, SettingNGChainAboon, boolDefaultFalse)
}

// SetNGChainAboon は連鎖あぼーん設定を保存するんや。
func (s *Store) SetNGChainAboon(ctx context.Context, username string, enabled bool) error {
	return s.setBoolSetting(ctx, username, SettingNGChainAboon, enabled)
}

// SettingNGIDCountThreshold は ID のスレ内合計回数による自動あぼーん閾値の設定キーや。
// 0 で無効（既定）、負数・不正値は 0 として扱うで。1 は保存上そのまま保持するが、
// 消費側では全レスあぼーん事故を避けるため無効（2 以上で有効）として扱うんや。
const SettingNGIDCountThreshold = "ng_id_count_threshold"

// NormalizeNGIDCountThreshold は自動あぼーん閾値を正規化するんや（負数は 0 に戻すで）。
func NormalizeNGIDCountThreshold(threshold int) int {
	if threshold < 0 {
		return 0
	}
	return threshold
}

// NGIDCountThreshold は ID 回数による自動あぼーんの閾値を返すんや。
// 未設定・解析不能・負数の場合は 0（無効）を返すで。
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

// SetNGIDCountThreshold は ID 回数による自動あぼーん閾値を正規化して保存するんや。
func (s *Store) SetNGIDCountThreshold(ctx context.Context, username string, threshold int) error {
	return s.SetSetting(ctx, username, SettingNGIDCountThreshold, strconv.Itoa(NormalizeNGIDCountThreshold(threshold)))
}

// SettingBBSMenuURL は板移動の解決が参照する BBS メニューの
// 場所向けの設定キーや (WishList 04)。
// 保存された値は設定フォームからの生テキストや; ""
// (かあらへん場合) は組み込みデフォルトっちゅう意味やねん。有効性は
// 消費側の関心事や (dat.ValidMenuURL を見えや): 使えん値は
// デフォルトへフォールバックせなあかんのや、解決を壊したらあかん。
// SettingBBSMenuURLs (WishList 10) に取って代わられとるで; リストより
// 前のストア向けの移行元として残しとるんや。
const SettingBBSMenuURL = "bbsmenu_url"

// BBSMenuURL は保存された BBS メニュー URL を返すんや、未保存なら "" や。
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

// SetBBSMenuURL は BBS メニュー URL 設定を保存するんや。
func (s *Store) SetBBSMenuURL(ctx context.Context, username string, raw string) error {
	return s.SetSetting(ctx, username, SettingBBSMenuURL, strings.TrimSpace(raw))
}

// SettingBBSMenuURLs は BBS メニュー URL リスト向けの設定キーや
// (WishList 10): 最大五つのメニューの場所で、一つの改行結合値として
// 保存されるからリストは原子的に書かれて読まれるんや、スロット順でな。
// これは WishList 04 の単一 URL の SettingBBSMenuURL に取って代わるんや;
// 保存された値は設定フォームからの生テキストや (1行に1 URL、空の
// スロットには空行や)、有効性は消費側の関心事やねん
// (dat.ConfiguredMenuURLs を見えや): 使えんエントリはあっちで
// スキップされるんや、ここではあらへん、せやから悪い行が保存を
// 壊すことも周りのエントリを隠すこともできんのやで。
const SettingBBSMenuURLs = "bbsmenu_urls"

// BBSMenuURLs は保存された BBS メニュー URL リストを生の
// 改行結合形式で返すんや、何も保存されてへんかったら "" や。
//
// 移行や (WishList 10): リストより前のストアは SettingBBSMenuURL の
// 下に WishList 04 の単一 URL しかあらへんのや; その値はリストの
// 内容として報告されるんや — 消費側が行を分割したらスロット 1 に
// なるんや — せやから既存のカスタムメニューは決して失われへんのやで。
// リストキーが存在したら (空で保存されとってもや、SetSetting はそれを
// 存在する行として記録するんや)、そいつが完全に勝つんや:
// レガシー値はリストを消しても復活せえへんのや。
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

// SetBBSMenuURLs は BBS メニュー URL リストを保存するんや。
func (s *Store) SetBBSMenuURLs(ctx context.Context, username string, raw string) error {
	return s.SetSetting(ctx, username, SettingBBSMenuURLs, strings.TrimSpace(raw))
}
