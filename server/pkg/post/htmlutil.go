package post

import (
	stdhtml "html"
	"io"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// sanitizeConfirmationHTML は確認ページの HTML を HTML5 パーサ
// (golang.org/x/net/html) で DOM に落としてから、厳格なホワイトリストで
// 再シリアライズするんや。正規表現の未閉じ引用符バイパスや閉じタグ
// 脱出、外部 <img> ビーコン、スクリプト/イベントハンドラ残存を根絶するで。
func sanitizeConfirmationHTML(page string) string {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return stdhtml.EscapeString(visibleText(page))
	}
	root := findFirstElement(doc, "body")
	if root == nil {
		root = doc
	}
	var out strings.Builder
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		writeSanitizedNode(&out, child)
	}
	return strings.TrimSpace(out.String())
}

func findFirstElement(n *html.Node, tag string) *html.Node {
	if n == nil {
		return nil
	}
	if n.Type == html.ElementNode && strings.EqualFold(n.Data, tag) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findFirstElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

var (
	// dropSubtreeTags は中身ごと捨てる要素や (スクリプト・スタイル・SVG/Math・入力部品)。
	dropSubtreeTags = map[string]bool{
		"script": true, "style": true, "noscript": true, "template": true,
		"svg": true, "math": true, "title": true, "head": true,
		"select": true, "textarea": true, "iframe": true, "object": true,
		"embed": true, "applet": true, "video": true, "audio": true,
		"canvas": true, "picture": true, "source": true, "track": true,
	}
	// allowedConfirmTags は確認文言の表示に許す無害な要素だけや。
	allowedConfirmTags = map[string]bool{
		"p": true, "br": true, "hr": true,
		"b": true, "strong": true, "i": true, "em": true, "u": true, "s": true,
		"small": true, "big": true, "center": true,
		"blockquote": true, "pre": true, "code": true,
		"ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true,
		"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true, "td": true, "th": true,
		"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
		"div": true, "span": true, "font": true, "a": true,
	}
	voidConfirmTags = map[string]bool{
		"br": true, "hr": true,
	}
	safeColorAttrPattern = regexp.MustCompile(`^(#[0-9a-fA-F]{3,6}|[a-zA-Z]{1,24})$`)
	safeSizeAttrPattern  = regexp.MustCompile(`^[+-]?[1-7]$`)
)

func writeSanitizedNode(out *strings.Builder, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		out.WriteString(stdhtml.EscapeString(n.Data))
	case html.ElementNode:
		tag := strings.ToLower(n.Data)
		if dropSubtreeTags[tag] {
			return
		}
		if !allowedConfirmTags[tag] {
			// 許可外タグ（form, input, button, img, details 等）はタグ自体を落とし、
			// テキスト確認文言が中にあれば子ノードだけ辿るで。
			if tag == "img" || tag == "input" || tag == "button" || tag == "link" || tag == "meta" || tag == "base" {
				return
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				writeSanitizedNode(out, c)
			}
			return
		}
		// <a> は安全な http/https の href が無ければタグを落としてテキストだけ残すで。
		if tag == "a" {
			href := strings.TrimSpace(nodeAttr(n, "href"))
			u, err := url.Parse(href)
			if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					writeSanitizedNode(out, c)
				}
				return
			}
			out.WriteString(`<a href="`)
			out.WriteString(stdhtml.EscapeString(u.String()))
			out.WriteString(`" rel="noopener noreferrer" target="_blank">`)
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				writeSanitizedNode(out, c)
			}
			out.WriteString("</a>")
			return
		}

		out.WriteByte('<')
		out.WriteString(tag)
		if tag == "font" {
			if color := strings.TrimSpace(nodeAttr(n, "color")); safeColorAttrPattern.MatchString(color) {
				out.WriteString(` color="`)
				out.WriteString(stdhtml.EscapeString(color))
				out.WriteByte('"')
			}
			if size := strings.TrimSpace(nodeAttr(n, "size")); safeSizeAttrPattern.MatchString(size) {
				out.WriteString(` size="`)
				out.WriteString(stdhtml.EscapeString(size))
				out.WriteByte('"')
			}
		}
		out.WriteByte('>')
		if voidConfirmTags[tag] {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeSanitizedNode(out, c)
		}
		out.WriteString("</")
		out.WriteString(tag)
		out.WriteByte('>')
	}
}

func nodeAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func nodeHasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	var buf strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			buf.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return buf.String()
}

type parsedHTMLForm struct {
	action      string
	fields      []formField
	submitLabel string
}

func tokenAttr(tok html.Token, key string) (string, bool) {
	for _, a := range tok.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val, true
		}
	}
	return "", false
}

// extractHTMLForms は HTML5 トークナイザで全 <form> の action・文書順フィールド・
// submit ラベルを抜くんや。DOM ツリー構築による <table><form> の空化（foster
// parenting）を避けつつ、コメント内の偽タグや <script> 内の文字列を正しく無視し、
// 未閉じ <script> で壊れたページでも後続フォームを取りこぼさへんようにするで。
func extractHTMLForms(page string) []parsedHTMLForm {
	return tokenizeHTMLForms(page, 0)
}

func tokenizeHTMLForms(src string, depth int) []parsedHTMLForm {
	z := html.NewTokenizer(strings.NewReader(src))

	var forms []parsedHTMLForm
	var cur parsedHTMLForm
	inForm := false
	submitSeen := false

	templateDepth := 0

	inTextarea := false
	textareaName := ""
	var textareaBuf strings.Builder

	inButton := false
	btnType := ""
	btnName := ""
	btnValue := ""
	var btnBuf strings.Builder

	inSelect := false
	selectName := ""
	inOption := false
	optHasValue := false
	optValue := ""
	optSelected := false
	var optBuf strings.Builder
	haveFirstOpt := false
	firstOptVal := ""
	haveSelectedOpt := false
	selectedOptVal := ""

	finishOption := func() {
		if !inOption {
			return
		}
		val := optValue
		if !optHasValue {
			val = strings.TrimSpace(optBuf.String())
		}
		if !haveFirstOpt {
			firstOptVal = val
			haveFirstOpt = true
		}
		if optSelected && !haveSelectedOpt {
			selectedOptVal = val
			haveSelectedOpt = true
		}
		inOption = false
		optHasValue = false
		optValue = ""
		optSelected = false
		optBuf.Reset()
	}

	finishSelect := func() {
		if !inSelect {
			return
		}
		finishOption()
		if selectName != "" {
			if haveSelectedOpt {
				cur.fields = append(cur.fields, formField{Name: selectName, Value: selectedOptVal})
			} else if haveFirstOpt {
				cur.fields = append(cur.fields, formField{Name: selectName, Value: firstOptVal})
			}
		}
		inSelect = false
		selectName = ""
		haveFirstOpt = false
		firstOptVal = ""
		haveSelectedOpt = false
		selectedOptVal = ""
	}

	finishTextarea := func() {
		if !inTextarea {
			return
		}
		if textareaName != "" {
			cur.fields = append(cur.fields, formField{Name: textareaName, Value: textareaBuf.String()})
		}
		inTextarea = false
		textareaName = ""
		textareaBuf.Reset()
	}

	finishButton := func() {
		if !inButton {
			return
		}
		if btnType == "" || btnType == "submit" {
			if !submitSeen {
				submitSeen = true
				label := strings.TrimSpace(btnBuf.String())
				if label == "" {
					label = btnValue
				}
				cur.submitLabel = label
				if btnName != "" {
					cur.fields = append(cur.fields, formField{Name: btnName, Value: btnValue})
				}
			}
		}
		inButton = false
		btnType = ""
		btnName = ""
		btnValue = ""
		btnBuf.Reset()
	}

	finishForm := func() {
		if !inForm {
			return
		}
		finishTextarea()
		finishButton()
		finishSelect()
		if cur.submitLabel == "" {
			cur.submitLabel = "書き込む"
		}
		forms = append(forms, cur)
		cur = parsedHTMLForm{}
		inForm = false
		submitSeen = false
	}

	handleInput := func(tok html.Token) {
		inputTypeVal, _ := tokenAttr(tok, "type")
		inputType := strings.ToLower(strings.TrimSpace(inputTypeVal))
		name, _ := tokenAttr(tok, "name")
		value, _ := tokenAttr(tok, "value")
		switch inputType {
		case "submit", "image":
			if !submitSeen {
				submitSeen = true
				cur.submitLabel = value
				if name != "" {
					cur.fields = append(cur.fields, formField{Name: name, Value: value})
				}
			}
		case "button", "reset", "file":
			// 送信対象外や
		case "checkbox", "radio":
			if _, checked := tokenAttr(tok, "checked"); checked && name != "" {
				if value == "" {
					value = "on"
				}
				cur.fields = append(cur.fields, formField{Name: name, Value: value})
			}
		default:
			if name != "" {
				cur.fields = append(cur.fields, formField{Name: name, Value: value})
			}
		}
	}

	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			finishForm()
			if z.Err() == io.EOF {
				return forms
			}
			return forms

		case html.TextToken:
			if templateDepth > 0 || !inForm {
				continue
			}
			txt := string(z.Text())
			switch {
			case inTextarea:
				textareaBuf.WriteString(txt)
			case inButton:
				btnBuf.WriteString(txt)
			case inOption && !optHasValue:
				optBuf.WriteString(txt)
			}

		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			tag := strings.ToLower(tok.Data)

			if tag == "template" {
				if tt == html.StartTagToken {
					templateDepth++
				}
				continue
			}
			if templateDepth > 0 {
				continue
			}

			// <script> は閉じタグ </script> まで飛ばす。ただし未閉じの孤立 <script> で
			// 末尾まで飲み込んだ場合は、残余テキストを再トークン化してフォームを救うで。
			if tag == "script" && tt == html.StartTagToken {
				nextTT := z.Next()
				if nextTT == html.TextToken {
					rawAfter := string(z.Raw())
					afterTextTT := z.Next()
					if afterTextTT == html.ErrorToken && depth < 4 {
						finishForm()
						forms = append(forms, tokenizeHTMLForms(rawAfter, depth+1)...)
						return forms
					}
					// 通常の </script> なら消費完了。
				}
				continue
			}
			if (tag == "style" || tag == "title") && tt == html.StartTagToken {
				// rawtext 要素の本文と閉じタグをスキップするで。
				if z.Next() == html.TextToken {
					_ = z.Next()
				}
				continue
			}

			if tag == "form" {
				finishForm()
				action, _ := tokenAttr(tok, "action")
				cur = parsedHTMLForm{action: action}
				inForm = true
				submitSeen = false
				if tt == html.SelfClosingTagToken {
					finishForm()
				}
				continue
			}
			if !inForm {
				continue
			}

			switch tag {
			case "input":
				finishOption()
				handleInput(tok)
			case "textarea":
				finishTextarea()
				name, _ := tokenAttr(tok, "name")
				if tt == html.SelfClosingTagToken {
					if name != "" {
						cur.fields = append(cur.fields, formField{Name: name, Value: ""})
					}
				} else {
					inTextarea = true
					textareaName = name
					textareaBuf.Reset()
				}
			case "button":
				finishButton()
				tVal, _ := tokenAttr(tok, "type")
				nVal, _ := tokenAttr(tok, "name")
				vVal, _ := tokenAttr(tok, "value")
				inButton = true
				btnType = strings.ToLower(strings.TrimSpace(tVal))
				btnName = nVal
				btnValue = vVal
				btnBuf.Reset()
				if tt == html.SelfClosingTagToken {
					finishButton()
				}
			case "select":
				finishSelect()
				name, _ := tokenAttr(tok, "name")
				if tt == html.StartTagToken {
					inSelect = true
					selectName = name
				}
			case "option":
				if inSelect {
					finishOption()
					val, hasVal := tokenAttr(tok, "value")
					_, sel := tokenAttr(tok, "selected")
					inOption = true
					optHasValue = hasVal
					optValue = val
					optSelected = sel
					optBuf.Reset()
					if tt == html.SelfClosingTagToken {
						finishOption()
					}
				}
			}

		case html.EndTagToken:
			tok := z.Token()
			tag := strings.ToLower(tok.Data)
			if tag == "template" {
				if templateDepth > 0 {
					templateDepth--
				}
				continue
			}
			if templateDepth > 0 || !inForm {
				continue
			}
			switch tag {
			case "form":
				finishForm()
			case "textarea":
				finishTextarea()
			case "button":
				finishButton()
			case "select":
				finishSelect()
			case "option":
				finishOption()
			}
		}
	}
}

// validateSameHostAction はフォームの action を base に対して解決し、
// 同一ホスト・安全なスキーム・期待パスを満たすときだけ許可するんや。
// クロスオリジンやクエリ偽装 (?bbs.cgi) への POST 乗っ取りを防ぐで。
func validateSameHostAction(base *url.URL, rawAction string, matchPath func(string) bool) (string, bool) {
	if base == nil || base.Host == "" {
		return "", false
	}
	resolvedStr, err := resolveAction(base, rawAction)
	if err != nil {
		return "", false
	}
	resolved, err := url.Parse(resolvedStr)
	if err != nil || resolved.Host == "" || resolved.User != nil {
		return "", false
	}
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", false
	}
	// https ページから平文 http へのダウングレードは許さへんで。
	if base.Scheme == "https" && resolved.Scheme != "https" {
		return "", false
	}
	if !strings.EqualFold(resolved.Host, base.Host) {
		return "", false
	}
	if !matchPath(resolved.Path) {
		return "", false
	}
	return resolved.String(), true
}
