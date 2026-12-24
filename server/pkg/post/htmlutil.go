package post

import (
	stdhtml "html"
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

type formTokenizer struct {
	z     *html.Tokenizer
	depth int

	forms      []parsedHTMLForm
	cur        parsedHTMLForm
	inForm     bool
	submitSeen bool

	templateDepth int

	inTextarea   bool
	textareaName string
	textareaBuf  strings.Builder

	inButton bool
	btnType  string
	btnName  string
	btnValue string
	btnBuf   strings.Builder

	inSelect        bool
	selectName      string
	inOption        bool
	optHasValue     bool
	optValue        string
	optSelected     bool
	optBuf          strings.Builder
	haveFirstOpt    bool
	firstOptVal     string
	haveSelectedOpt bool
	selectedOptVal  string
}

func tokenizeHTMLForms(src string, depth int) []parsedHTMLForm {
	ft := &formTokenizer{
		z:     html.NewTokenizer(strings.NewReader(src)),
		depth: depth,
	}
	return ft.run()
}

func (ft *formTokenizer) run() []parsedHTMLForm {
	for {
		tt := ft.z.Next()
		switch tt {
		case html.ErrorToken:
			ft.finishForm()
			return ft.forms
		case html.TextToken:
			ft.handleText()
		case html.StartTagToken, html.SelfClosingTagToken:
			if ft.handleStartTag(tt) {
				return ft.forms
			}
		case html.EndTagToken:
			ft.handleEndTag()
		}
	}
}

func (ft *formTokenizer) handleText() {
	if ft.templateDepth > 0 || !ft.inForm {
		return
	}
	txt := string(ft.z.Text())
	switch {
	case ft.inTextarea:
		ft.textareaBuf.WriteString(txt)
	case ft.inButton:
		ft.btnBuf.WriteString(txt)
	case ft.inOption && !ft.optHasValue:
		ft.optBuf.WriteString(txt)
	}
}

func (ft *formTokenizer) handleStartTag(tt html.TokenType) bool {
	tok := ft.z.Token()
	tag := strings.ToLower(tok.Data)

	if tag == "template" {
		if tt == html.StartTagToken {
			ft.templateDepth++
		}
		return false
	}
	if ft.templateDepth > 0 {
		return false
	}

	// <script> は閉じタグ </script> まで飛ばす。ただし未閉じの孤立 <script> で
	// 末尾まで飲み込んだ場合は、残余テキストを再トークン化してフォームを救うで。
	if tag == "script" && tt == html.StartTagToken {
		nextTT := ft.z.Next()
		if nextTT == html.TextToken {
			rawAfter := string(ft.z.Raw())
			afterTextTT := ft.z.Next()
			if afterTextTT == html.ErrorToken && ft.depth < 4 {
				ft.finishForm()
				ft.forms = append(ft.forms, tokenizeHTMLForms(rawAfter, ft.depth+1)...)
				return true
			}
		}
		return false
	}
	if (tag == "style" || tag == "title") && tt == html.StartTagToken {
		if ft.z.Next() == html.TextToken {
			_ = ft.z.Next()
		}
		return false
	}

	if tag == "form" {
		ft.finishForm()
		action, _ := tokenAttr(tok, "action")
		ft.cur = parsedHTMLForm{action: action}
		ft.inForm = true
		ft.submitSeen = false
		if tt == html.SelfClosingTagToken {
			ft.finishForm()
		}
		return false
	}
	if !ft.inForm {
		return false
	}

	switch tag {
	case "input":
		ft.finishOption()
		ft.handleInput(tok)
	case "textarea":
		ft.finishTextarea()
		name, _ := tokenAttr(tok, "name")
		if tt == html.SelfClosingTagToken {
			if name != "" {
				ft.cur.fields = append(ft.cur.fields, formField{Name: name, Value: ""})
			}
		} else {
			ft.inTextarea = true
			ft.textareaName = name
			ft.textareaBuf.Reset()
		}
	case "button":
		ft.finishButton()
		tVal, _ := tokenAttr(tok, "type")
		nVal, _ := tokenAttr(tok, "name")
		vVal, _ := tokenAttr(tok, "value")
		ft.inButton = true
		ft.btnType = strings.ToLower(strings.TrimSpace(tVal))
		ft.btnName = nVal
		ft.btnValue = vVal
		ft.btnBuf.Reset()
		if tt == html.SelfClosingTagToken {
			ft.finishButton()
		}
	case "select":
		ft.finishSelect()
		name, _ := tokenAttr(tok, "name")
		if tt == html.StartTagToken {
			ft.inSelect = true
			ft.selectName = name
		}
	case "option":
		if ft.inSelect {
			ft.finishOption()
			val, hasVal := tokenAttr(tok, "value")
			_, sel := tokenAttr(tok, "selected")
			ft.inOption = true
			ft.optHasValue = hasVal
			ft.optValue = val
			ft.optSelected = sel
			ft.optBuf.Reset()
			if tt == html.SelfClosingTagToken {
				ft.finishOption()
			}
		}
	}
	return false
}

func (ft *formTokenizer) handleEndTag() {
	tok := ft.z.Token()
	tag := strings.ToLower(tok.Data)
	if tag == "template" {
		if ft.templateDepth > 0 {
			ft.templateDepth--
		}
		return
	}
	if ft.templateDepth > 0 || !ft.inForm {
		return
	}
	switch tag {
	case "form":
		ft.finishForm()
	case "textarea":
		ft.finishTextarea()
	case "button":
		ft.finishButton()
	case "select":
		ft.finishSelect()
	case "option":
		ft.finishOption()
	}
}

func (ft *formTokenizer) finishOption() {
	if !ft.inOption {
		return
	}
	val := ft.optValue
	if !ft.optHasValue {
		val = strings.TrimSpace(ft.optBuf.String())
	}
	if !ft.haveFirstOpt {
		ft.firstOptVal = val
		ft.haveFirstOpt = true
	}
	if ft.optSelected && !ft.haveSelectedOpt {
		ft.selectedOptVal = val
		ft.haveSelectedOpt = true
	}
	ft.inOption = false
	ft.optHasValue = false
	ft.optValue = ""
	ft.optSelected = false
	ft.optBuf.Reset()
}

func (ft *formTokenizer) finishSelect() {
	if !ft.inSelect {
		return
	}
	ft.finishOption()
	if ft.selectName != "" {
		if ft.haveSelectedOpt {
			ft.cur.fields = append(ft.cur.fields, formField{Name: ft.selectName, Value: ft.selectedOptVal})
		} else if ft.haveFirstOpt {
			ft.cur.fields = append(ft.cur.fields, formField{Name: ft.selectName, Value: ft.firstOptVal})
		}
	}
	ft.inSelect = false
	ft.selectName = ""
	ft.haveFirstOpt = false
	ft.firstOptVal = ""
	ft.haveSelectedOpt = false
	ft.selectedOptVal = ""
}

func (ft *formTokenizer) finishTextarea() {
	if !ft.inTextarea {
		return
	}
	if ft.textareaName != "" {
		ft.cur.fields = append(ft.cur.fields, formField{Name: ft.textareaName, Value: ft.textareaBuf.String()})
	}
	ft.inTextarea = false
	ft.textareaName = ""
	ft.textareaBuf.Reset()
}

func (ft *formTokenizer) finishButton() {
	if !ft.inButton {
		return
	}
	if ft.btnType == "" || ft.btnType == "submit" {
		if !ft.submitSeen {
			ft.submitSeen = true
			label := strings.TrimSpace(ft.btnBuf.String())
			if label == "" {
				label = ft.btnValue
			}
			ft.cur.submitLabel = label
			if ft.btnName != "" {
				ft.cur.fields = append(ft.cur.fields, formField{Name: ft.btnName, Value: ft.btnValue})
			}
		}
	}
	ft.inButton = false
	ft.btnType = ""
	ft.btnName = ""
	ft.btnValue = ""
	ft.btnBuf.Reset()
}

func (ft *formTokenizer) finishForm() {
	if !ft.inForm {
		return
	}
	ft.finishTextarea()
	ft.finishButton()
	ft.finishSelect()
	if ft.cur.submitLabel == "" {
		ft.cur.submitLabel = "書き込む"
	}
	ft.forms = append(ft.forms, ft.cur)
	ft.cur = parsedHTMLForm{}
	ft.inForm = false
	ft.submitSeen = false
}

func (ft *formTokenizer) handleInput(tok html.Token) {
	inputTypeVal, _ := tokenAttr(tok, "type")
	inputType := strings.ToLower(strings.TrimSpace(inputTypeVal))
	name, _ := tokenAttr(tok, "name")
	value, _ := tokenAttr(tok, "value")
	switch inputType {
	case "submit", "image":
		if !ft.submitSeen {
			ft.submitSeen = true
			ft.cur.submitLabel = value
			if name != "" {
				ft.cur.fields = append(ft.cur.fields, formField{Name: name, Value: value})
			}
		}
	case "button", "reset", "file":
		// 送信対象外や
	case "checkbox", "radio":
		if _, checked := tokenAttr(tok, "checked"); checked && name != "" {
			if value == "" {
				value = "on"
			}
			ft.cur.fields = append(ft.cur.fields, formField{Name: name, Value: value})
		}
	default:
		if name != "" {
			ft.cur.fields = append(ft.cur.fields, formField{Name: name, Value: value})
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
