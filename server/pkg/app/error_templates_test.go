package app

import (
	"bytes"
	"strings"
	"testing"
)

// エラー画面だけ * { box-sizing: border-box; } が無くて、900px 未満で
// 10px 横にはみ出す問題の回帰テストや。板のエラー画面も同じ形やったから
// 両方見るで。
func TestViewerErrorTemplateHasBoxSizing(t *testing.T) {
	var buf bytes.Buffer
	if err := viewerErrorTmpl.Execute(&buf, viewerErrorData{
		URL: "https://example.com/test/read.cgi/board/1/", Message: "あかんかったわ",
		FontStyle: "", Theme: "light",
	}); err != nil {
		t.Fatalf("viewerErrorTmpl.Execute: %v", err)
	}
	if !strings.Contains(buf.String(), "* { box-sizing: border-box; }") {
		t.Fatal("thread error page should contain '* { box-sizing: border-box; }'")
	}
}

func TestBoardErrorTemplateHasBoxSizing(t *testing.T) {
	var buf bytes.Buffer
	if err := boardErrorTmpl.Execute(&buf, boardErrorData{
		Message: "あかんかったわ", FontStyle: "", Theme: "light",
	}); err != nil {
		t.Fatalf("boardErrorTmpl.Execute: %v", err)
	}
	if !strings.Contains(buf.String(), "* { box-sizing: border-box; }") {
		t.Fatal("board error page should contain '* { box-sizing: border-box; }'")
	}
}
