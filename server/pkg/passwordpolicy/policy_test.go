package passwordpolicy

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestEmbeddedBlocklistAndLicense(t *testing.T) {
	raw := strings.TrimSuffix(strings.ReplaceAll(rawTop1000, "\r\n", "\n"), "\n")
	lines := strings.Split(raw, "\n")
	if len(lines) != 1000 {
		t.Fatalf("top1000.txt total lines = %d, want 1000", len(lines))
	}
	nonEmpty := 0
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			nonEmpty++
		}
	}
	// 上流ファイルに空行が 1 行含まれるため、有効語数は 999 件以上。
	if nonEmpty < 999 || nonEmpty > 1000 {
		t.Fatalf("top1000.txt non-empty lines = %d, want 999..1000", nonEmpty)
	}

	var decoded []string
	jsonText := BreachedWordsJSON()
	if err := json.Unmarshal([]byte(jsonText), &decoded); err != nil {
		t.Fatalf("BreachedWordsJSON invalid JSON: %v", err)
	}
	if strings.Contains(jsonText, "{{") || strings.Contains(jsonText, "}}") {
		t.Fatalf("BreachedWordsJSON contains template delimiters")
	}
	if len(decoded) == 0 || len(decoded) > 1000 {
		t.Fatalf("decoded breached words count = %d, want 1..1000", len(decoded))
	}

	lic := LicenseText()
	for _, want := range []string{"MIT License", "Daniel Miessler"} {
		if !strings.Contains(lic, want) {
			t.Errorf("LicenseText missing %q", want)
		}
	}
	if len(AllowedSymbols) != 32 {
		t.Errorf("AllowedSymbols length = %d, want 32", len(AllowedSymbols))
	}
}

func TestEvaluateBoundariesAndBlockers(t *testing.T) {
	cases := []struct {
		name       string
		password   string
		username   string
		email      string
		wantLevel  Level
		wantReason Reason
		wantMiss   int
	}{
		{
			name:       "empty",
			password:   "",
			wantLevel:  LevelWeak,
			wantReason: ReasonEmpty,
			wantMiss:   12,
		},
		{
			name:       "strong 12 chars all 4 classes",
			password:   "K9#mP2$vL7@q",
			username:   "alice",
			email:      "alice@example.invalid",
			wantLevel:  LevelStrong,
			wantReason: "",
		},
		{
			name:       "11 chars 4 classes is medium",
			password:   "K9#mP2$vL7@",
			wantLevel:  LevelMedium,
			wantReason: ReasonTooShort,
			wantMiss:   1,
		},
		{
			name:       "8 chars 3 classes is medium",
			password:   "KmPv2948",
			wantLevel:  LevelMedium,
			wantReason: ReasonMissingSymbol,
			wantMiss:   4,
		},
		{
			name:       "7 chars 3 classes is weak",
			password:   "Abc123!",
			wantLevel:  LevelWeak,
			wantReason: ReasonTooShort,
			wantMiss:   5,
		},
		{
			name:       "12 chars 3 classes missing symbol is medium",
			password:   "KmPvLqXr2948",
			wantLevel:  LevelMedium,
			wantReason: ReasonMissingSymbol,
		},
		{
			name:       "12 chars 3 classes missing upper is medium",
			password:   "k9#mp2$vl7@q",
			wantLevel:  LevelMedium,
			wantReason: ReasonMissingUpper,
		},
		{
			name:       "12 chars 3 classes missing lower is medium",
			password:   "K9#MP2$VL7@Q",
			wantLevel:  LevelMedium,
			wantReason: ReasonMissingLower,
		},
		{
			name:       "12 chars 3 classes missing digit is medium",
			password:   "Kx#mPz$vLw@q",
			wantLevel:  LevelMedium,
			wantReason: ReasonMissingDigit,
		},
		{
			name:       "128 chars allowed",
			password:   strings.Repeat("Kx9#", 32),
			wantLevel:  LevelStrong,
			wantReason: "",
		},
		{
			name:       "129 chars rejected",
			password:   strings.Repeat("Kx9#", 32) + "a",
			wantLevel:  LevelWeak,
			wantReason: ReasonTooLong,
		},
		{
			name:       "space rejected",
			password:   "K9#mP2$ vL7@q",
			wantLevel:  LevelWeak,
			wantReason: ReasonInvalidChar,
		},
		{
			name:       "newline rejected",
			password:   "K9#mP2$vL7@q\n",
			wantLevel:  LevelWeak,
			wantReason: ReasonInvalidChar,
		},
		{
			name:       "tab rejected",
			password:   "K9#mP2$\tvL7@q",
			wantLevel:  LevelWeak,
			wantReason: ReasonInvalidChar,
		},
		{
			name:       "fullwidth rejected",
			password:   "K9#mP2$vL7@あ",
			wantLevel:  LevelWeak,
			wantReason: ReasonInvalidChar,
		},
		{
			name:       "matches username case insensitive",
			password:   "K9#mP2$vL7@q",
			username:   "k9#mp2$vl7@Q",
			wantLevel:  LevelWeak,
			wantReason: ReasonMatchesUsername,
		},
		{
			name:       "matches email local part case insensitive",
			password:   "K9#mP2$vL7@q",
			username:   "alice",
			email:      "k9#mp2$vl7@q@example.invalid",
			wantLevel:  LevelWeak,
			wantReason: ReasonMatchesEmail,
		},
		{
			name:       "breached exact",
			password:   "password",
			wantLevel:  LevelWeak,
			wantReason: ReasonBreached,
		},
		{
			name:       "breached stem Password123!",
			password:   "Password123!",
			wantLevel:  LevelWeak,
			wantReason: ReasonBreached,
		},
		{
			name:       "breached stem Qwerty123456!",
			password:   "Qwerty123456!",
			wantLevel:  LevelWeak,
			wantReason: ReasonBreached,
		},
		{
			name:       "breached leet P@ssw0rd123!",
			password:   "P@ssw0rd123!",
			wantLevel:  LevelWeak,
			wantReason: ReasonBreached,
		},
		{
			name:       "breached leet Qw3rty!12345",
			password:   "Qw3rty!12345",
			wantLevel:  LevelWeak,
			wantReason: ReasonBreached,
		},
		{
			name:       "breached numeric prefix and symbol suffix",
			password:   "99!Password!99",
			wantLevel:  LevelWeak,
			wantReason: ReasonBreached,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(tc.password, tc.username, tc.email)
			if res.Level != tc.wantLevel {
				t.Errorf("Level = %q, want %q (reasons=%v)", res.Level, tc.wantLevel, res.Reasons)
			}
			if tc.wantReason == "" {
				if !res.Allowed() {
					t.Errorf("Allowed() = false, want true (reasons=%v)", res.Reasons)
				}
			} else {
				if res.Allowed() {
					t.Errorf("Allowed() = true, want false")
				}
				if !slices.Contains(res.Reasons, tc.wantReason) {
					t.Errorf("Reasons = %v, want containing %q", res.Reasons, tc.wantReason)
				}
			}
			if tc.wantMiss > 0 && res.MissingLen != tc.wantMiss {
				t.Errorf("MissingLen = %d, want %d", res.MissingLen, tc.wantMiss)
			}
		})
	}
}

func TestIsBreachedShortStemIgnored(t *testing.T) {
	// 3 文字以下の語幹は誤検知を避けるため対象外。
	if IsBreached("99!abc!99") {
		t.Errorf("short stem unexpectedly flagged as breached")
	}
}

func TestEvaluateEmailLocalPartWithMultipleAt(t *testing.T) {
	res := Evaluate("Alice#123456", "bob", "alice#123456@example.invalid")
	if res.Level != LevelWeak || !slices.Contains(res.Reasons, ReasonMatchesEmail) {
		t.Fatalf("got %+v, want weak with ReasonMatchesEmail", res)
	}
}
