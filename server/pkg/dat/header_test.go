package dat

import "testing"

// H4 / WishList 03 や：投稿者抽出の裏にあるヘッダ分解やで。
// 保存されたフィールドは絶対に変わらへん；SplitHeader は
// そこから識別子を読み出すだけや。
func TestSplitHeader(t *testing.T) {
	cases := []struct {
		date    string
		main    string
		id      string
		watchoi string
	}{
		{
			date: "2026/12/03(木) 20:15:30.12 ID:AbCdEf12",
			main: "2026/12/03(木) 20:15:30.12",
			id:   "AbCdEf12",
		},
		{
			date:    "2026/12/03(木) 20:15:30.12 ﾜｯﾁｮｲW ab12-cd34",
			main:    "2026/12/03(木) 20:15:30.12",
			watchoi: "ab12-cd34",
		},
		{
			date:    "2026/12/03(木) 20:15:30.12 ワッチョイW ab12-cd34",
			main:    "2026/12/03(木) 20:15:30.12",
			watchoi: "ab12-cd34",
		},
		{
			// 識別子が全く無いんや：フィールド全体が Main や。
			date: "2026/12/03(木) 20:15:30.12",
			main: "2026/12/03(木) 20:15:30.12",
		},
		{
			// 他のトークン（BE 値）はその場で Main に残るで。
			date: "2026/12/03(木) 20:15:30.12 ID:AbCdEf12 BE:12345678-aBcD",
			main: "2026/12/03(木) 20:15:30.12 BE:12345678-aBcD",
			id:   "AbCdEf12",
		},
		{
			// したらば 形式のフィールドや：ParseShitaraba は ID
			// スロットを " ID:xxx" として折り込むんや、それは
			// 同じ方法で分解されるで。
			date: "2026/12/03(木) 20:15:30 ID:host.example.jp",
			main: "2026/12/03(木) 20:15:30",
			id:   "host.example.jp",
		},
	}
	for _, tc := range cases {
		parts := SplitHeader(tc.date)
		if parts.Main != tc.main || parts.ID != tc.id || parts.Watchoi != tc.watchoi {
			t.Errorf("SplitHeader(%q) = %+v, want main=%q id=%q watchoi=%q",
				tc.date, parts, tc.main, tc.id, tc.watchoi)
		}
	}
}

// NameKey は名前フィールドの名前部分を、名前フィルタが
// マッチさせるプレーンテキストに落とすやつや (WishList 11)：
// 装飾マークアップは剥がして、エンティティはアンエスケープ
// して、トリップコードは含まへんで。どんぐり装飾は剥がさへん。
func TestNameKey(t *testing.T) {
	cases := map[string]string{
		"名無しさん":                                  "",
		"<b>コテハン</b> ◆AbCdEfGh12":                "コテハン",
		`<span style="color:#FF0000">赤い人</span>`: "赤い人",
		"名無し＆愉快な仲間たち":                            "名無し＆愉快な仲間たち",
		"<b></b>":                                "",
		"警備員[Lv.1][新][苗]":                        "警備員[Lv.1][新][苗]",
		"◆AbCdEfGh12":                            "",
	}
	// 最初のケースは別にチェックするで：プレーンな名前は
	// 自分自身にマップされるんや。
	if got := NameKey("名無しさん"); got != "名無しさん" {
		t.Errorf("NameKey(plain) = %q", got)
	}
	for raw, want := range cases {
		if raw == "名無しさん" {
			continue
		}
		if got := NameKey(raw); got != want {
			t.Errorf("NameKey(%q) = %q, want %q", raw, got, want)
		}
	}
}

// WishList 11 や：名前とトリップは別項目や。SplitNameField は
// タグの外の最後の ◆ で分け、TripKey はトリップ単体のキーを
// 返すで。途中からコテハンを付けた投稿者は、名前抽出では
// 前後両方、トリップ抽出では付けた後だけが拾えるんや。
func TestSplitNameFieldAndTripKey(t *testing.T) {
	cases := []struct {
		name    string
		nameKey string
		tripKey string
	}{
		{"名無しさん", "名無しさん", ""},
		{"コテハン ◆AbCdEfGh12", "コテハン", "◆AbCdEfGh12"},
		{"<b>コテハン</b> ◆AbCdEfGh12", "コテハン", "◆AbCdEfGh12"},
		{"コテハン◆AbCdEfGh12", "コテハン", "◆AbCdEfGh12"},
		{"◆AbCdEfGh12", "", "◆AbCdEfGh12"},
		// ◆ の後ろが空っぽや：トリップやあらへん、名前の一部や。
		{"名前◆", "名前◆", ""},
		{"名前 ◆ ", "名前 ◆", ""},
		// 名前の中の ◆ は最後の1つだけがトリップの境目や。
		{"◆好き ◆AbCdEfGh12", "◆好き", "◆AbCdEfGh12"},
		// タグの中の ◆ は境目にせえへんで。
		{`<span title="◆x">赤い人</span>`, "赤い人", ""},
		// どんぐり装飾は剥がさへん (運用者判断)。
		{"警備員[Lv.1][新][苗]", "警備員[Lv.1][新][苗]", ""},
		{"警備員[Lv.2][苗]", "警備員[Lv.2][苗]", ""},
	}
	for _, tc := range cases {
		if got := NameKey(tc.name); got != tc.nameKey {
			t.Errorf("NameKey(%q) = %q, want %q", tc.name, got, tc.nameKey)
		}
		if got := TripKey(tc.name); got != tc.tripKey {
			t.Errorf("TripKey(%q) = %q, want %q", tc.name, got, tc.tripKey)
		}
	}
	// レベルが変わったら名前キーは別物や (許容済みの分裂)。
	if NameKey("警備員[Lv.1][新][苗]") == NameKey("警備員[Lv.2][苗]") {
		t.Errorf("donguri decoration must not be stripped from the name key")
	}
}
