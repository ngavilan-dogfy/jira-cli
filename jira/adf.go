package jira

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type adfMark struct {
	Type  string                 `json:"type"`
	Attrs map[string]interface{} `json:"attrs"`
}

type adfNode struct {
	Type    string                 `json:"type"`
	Text    string                 `json:"text"`
	Content []adfNode              `json:"content"`
	Attrs   map[string]interface{} `json:"attrs"`
	Marks   []adfMark              `json:"marks"`
}

// ADFToText converts an Atlassian Document Format JSON blob to plain text.
func ADFToText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}

	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}

	var node adfNode
	if err := json.Unmarshal(raw, &node); err != nil {
		return string(raw)
	}

	return strings.TrimRight(renderNode(node, 0), "\n")
}

func renderNode(node adfNode, indent int) string {
	var sb strings.Builder
	prefix := strings.Repeat("  ", indent)

	switch node.Type {
	case "doc":
		for i, child := range node.Content {
			if i > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(renderNode(child, indent))
		}

	case "paragraph":
		sb.WriteString(prefix)
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, 0))
		}
		sb.WriteString("\n")

	case "heading":
		level := 1
		if l, ok := node.Attrs["level"].(float64); ok {
			level = int(l)
		}
		sb.WriteString(prefix + strings.Repeat("#", level) + " ")
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, 0))
		}
		sb.WriteString("\n")

	case "text":
		href := ""
		for _, m := range node.Marks {
			if m.Type == "link" {
				if h, ok := m.Attrs["href"].(string); ok && h != "" {
					href = h
					break
				}
			}
		}
		if href != "" && strings.TrimSpace(node.Text) != href {
			if node.Text == "" {
				sb.WriteString(href)
			} else {
				sb.WriteString("[" + node.Text + "](" + href + ")")
			}
		} else {
			sb.WriteString(node.Text)
		}

	case "hardBreak":
		sb.WriteString("\n" + prefix)

	case "bulletList":
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, indent))
		}

	case "orderedList":
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, indent))
		}

	case "listItem":
		sb.WriteString(prefix + "  * ")
		for i, child := range node.Content {
			if i == 0 {
				text := renderNode(child, 0)
				sb.WriteString(strings.TrimLeft(text, " "))
			} else {
				sb.WriteString(renderNode(child, indent+2))
			}
		}

	case "taskList":
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, indent))
		}

	case "taskItem":
		mark := "[ ]"
		if state, _ := node.Attrs["state"].(string); state == "DONE" {
			mark = "[x]"
		}
		sb.WriteString(prefix + "  " + mark + " ")
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, 0))
		}
		sb.WriteString("\n")

	case "codeBlock":
		sb.WriteString(prefix + "```\n")
		for _, child := range node.Content {
			sb.WriteString(prefix + renderNode(child, 0))
		}
		sb.WriteString("\n" + prefix + "```\n")

	case "blockquote":
		for _, child := range node.Content {
			text := renderNode(child, indent)
			for _, line := range strings.Split(text, "\n") {
				if line != "" {
					sb.WriteString(prefix + "> " + strings.TrimLeft(line, " ") + "\n")
				}
			}
		}

	case "mention":
		if text, ok := node.Attrs["text"].(string); ok {
			sb.WriteString(text)
		}

	case "inlineCard":
		if url, ok := node.Attrs["url"].(string); ok {
			sb.WriteString(url)
		}

	case "emoji":
		if text, ok := node.Attrs["text"].(string); ok {
			sb.WriteString(text)
		} else if shortName, ok := node.Attrs["shortName"].(string); ok {
			sb.WriteString(shortName)
		}

	case "status":
		if text, ok := node.Attrs["text"].(string); ok && text != "" {
			sb.WriteString("[" + text + "]")
		}

	case "date":
		if ts, ok := node.Attrs["timestamp"].(string); ok {
			if ms, err := strconv.ParseInt(ts, 10, 64); err == nil {
				sb.WriteString(time.UnixMilli(ms).UTC().Format("2006-01-02"))
			}
		}

	case "mediaSingle", "mediaGroup":
		for _, child := range node.Content {
			sb.WriteString(prefix)
			sb.WriteString(renderNode(child, 0))
			sb.WriteString("\n")
		}

	case "media":
		if alt, ok := node.Attrs["alt"].(string); ok && strings.TrimSpace(alt) != "" {
			sb.WriteString("[attachment: " + alt + "]")
		} else {
			sb.WriteString("[attachment]")
		}

	case "panel":
		panelType, _ := node.Attrs["panelType"].(string)
		if panelType == "" {
			panelType = "info"
		}
		sb.WriteString(prefix + ":::" + panelType + "\n")
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, indent))
		}
		sb.WriteString(prefix + ":::\n")

	case "rule":
		sb.WriteString(prefix + "---\n")

	case "table":
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, indent))
		}

	case "tableRow":
		sb.WriteString(prefix)
		for i, child := range node.Content {
			if i > 0 {
				sb.WriteString(" | ")
			}
			sb.WriteString(strings.TrimSpace(renderNode(child, 0)))
		}
		sb.WriteString("\n")

	case "tableHeader", "tableCell":
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, 0))
		}

	default:
		for _, child := range node.Content {
			sb.WriteString(renderNode(child, indent))
		}
	}

	return sb.String()
}

// MarkdownToADF converts a markdown string to an ADF document map suitable
// for the Jira REST API v3 description/body field.
//
// Supported block constructs:
//   - Headings (# .. ######)
//   - Fenced code blocks (```lang ... ```)
//   - Bullet lists (-, *)
//   - Ordered lists (1. 2.)
//   - Task lists (- [ ], - [x])
//   - GitHub-flavored tables (| h | h |\n|---|---|\n| c | c |)
//   - Blockquotes (>)
//   - Horizontal rules (---)
//   - Panels (:::info / :::warning / :::note / :::success / :::error / :::tip ... :::)
//
// Supported inline marks (composable, e.g. **`code`** works):
//   - Inline code (`code`)
//   - Bold (**bold**)
//   - Italic (*italic*)
//   - Strikethrough (~~strike~~)
//   - Links ([text](url))
func MarkdownToADF(md string) map[string]interface{} {
	lines := strings.Split(md, "\n")
	var content []map[string]interface{}

	ctx := &mdContext{}

	i := 0
	for i < len(lines) {
		line := lines[i]

		// Panel: :::info / :::warning / :::note / :::success / :::error / :::tip
		if m := rePanelOpen.FindStringSubmatch(line); m != nil {
			panelType := strings.ToLower(m[1])
			if _, ok := validPanelTypes[panelType]; ok {
				var inner []string
				i++
				for i < len(lines) && strings.TrimSpace(lines[i]) != ":::" {
					inner = append(inner, lines[i])
					i++
				}
				if i < len(lines) {
					i++ // skip closing :::
				}
				innerDoc := MarkdownToADF(strings.Join(inner, "\n"))
				innerContent, _ := innerDoc["content"].([]map[string]interface{})
				content = append(content, map[string]interface{}{
					"type":    "panel",
					"attrs":   map[string]interface{}{"panelType": panelType},
					"content": innerContent,
				})
				continue
			}
		}

		// Fenced code block
		if strings.HasPrefix(line, "```") {
			lang := strings.TrimSpace(strings.TrimPrefix(line, "```"))
			var codeLines []string
			i++
			for i < len(lines) && !strings.HasPrefix(lines[i], "```") {
				codeLines = append(codeLines, lines[i])
				i++
			}
			if i < len(lines) {
				i++ // skip closing ```
			}
			block := map[string]interface{}{
				"type": "codeBlock",
				"content": []map[string]interface{}{
					{"type": "text", "text": strings.Join(codeLines, "\n")},
				},
			}
			if lang != "" {
				block["attrs"] = map[string]interface{}{"language": lang}
			}
			content = append(content, block)
			continue
		}

		// Heading
		if m := reHeading.FindStringSubmatch(line); m != nil {
			level := len(m[1])
			content = append(content, map[string]interface{}{
				"type":    "heading",
				"attrs":   map[string]interface{}{"level": level},
				"content": parseInline(m[2]),
			})
			i++
			continue
		}

		// Horizontal rule
		if reHRule.MatchString(strings.TrimSpace(line)) {
			content = append(content, map[string]interface{}{"type": "rule"})
			i++
			continue
		}

		// Table — header line followed by separator line
		if isTableRow(line) && i+1 < len(lines) && isTableSeparator(lines[i+1]) {
			block, consumed := parseTable(lines[i:])
			content = append(content, block)
			i += consumed
			continue
		}

		// Blockquote
		if strings.HasPrefix(strings.TrimLeft(line, " "), "> ") || strings.TrimSpace(line) == ">" {
			var quoted []string
			for i < len(lines) {
				l := strings.TrimLeft(lines[i], " ")
				if !strings.HasPrefix(l, ">") {
					break
				}
				quoted = append(quoted, strings.TrimPrefix(strings.TrimPrefix(l, ">"), " "))
				i++
			}
			// Recursively convert the quoted block so nested blocks are preserved
			inner := MarkdownToADF(strings.Join(quoted, "\n"))
			innerContent, _ := inner["content"].([]map[string]interface{})
			content = append(content, map[string]interface{}{
				"type":    "blockquote",
				"content": innerContent,
			})
			continue
		}

		// Task list (- [ ] / - [x]). Detect before bullet so `[ ]` isn't lost.
		if reTaskItem.MatchString(line) {
			var items []map[string]interface{}
			for i < len(lines) {
				m := reTaskItem.FindStringSubmatch(lines[i])
				if m == nil {
					break
				}
				state := "TODO"
				if strings.EqualFold(m[1], "x") {
					state = "DONE"
				}
				items = append(items, map[string]interface{}{
					"type": "taskItem",
					"attrs": map[string]interface{}{
						"localId": ctx.nextLocalID(),
						"state":   state,
					},
					"content": parseInline(m[2]),
				})
				i++
			}
			content = append(content, map[string]interface{}{
				"type":    "taskList",
				"attrs":   map[string]interface{}{"localId": ctx.nextLocalID()},
				"content": items,
			})
			continue
		}

		// Ordered list (supports nested sublists)
		if reOrdered.MatchString(line) {
			block, consumed := parseList(lines[i:], true)
			content = append(content, block)
			i += consumed
			continue
		}

		// Bullet list (supports nested sublists)
		if reBullet.MatchString(line) {
			block, consumed := parseList(lines[i:], false)
			content = append(content, block)
			i += consumed
			continue
		}

		// Empty line — skip
		if strings.TrimSpace(line) == "" {
			i++
			continue
		}

		// Regular paragraph: merge consecutive plain lines into one paragraph
		// (using hardBreak when a line ends with two spaces or '\').
		var paraNodes []map[string]interface{}
		for i < len(lines) {
			cur := lines[i]
			if len(paraNodes) > 0 && isBlockStart(lines, i) {
				break
			}
			hardBreak := strings.HasSuffix(cur, "  ") || strings.HasSuffix(cur, "\\")
			trimmed := cur
			if strings.HasSuffix(cur, "  ") {
				trimmed = strings.TrimRight(cur, " ")
			} else if strings.HasSuffix(cur, "\\") {
				trimmed = strings.TrimSuffix(cur, "\\")
			}
			if len(paraNodes) > 0 {
				if prevHardBreak := paraNodes[len(paraNodes)-1]["type"] == "hardBreak"; !prevHardBreak {
					paraNodes = append(paraNodes, textNode(" ", nil))
				}
			}
			paraNodes = append(paraNodes, parseInline(trimmed)...)
			if hardBreak && i+1 < len(lines) && !isBlockStart(lines, i+1) {
				paraNodes = append(paraNodes, map[string]interface{}{"type": "hardBreak"})
			}
			i++
		}
		content = append(content, map[string]interface{}{
			"type":    "paragraph",
			"content": paraNodes,
		})
	}

	if len(content) == 0 {
		content = []map[string]interface{}{
			{"type": "paragraph", "content": []map[string]interface{}{{"type": "text", "text": ""}}},
		}
	}

	return map[string]interface{}{
		"version": 1,
		"type":    "doc",
		"content": content,
	}
}

// mdContext carries state across the conversion (e.g. unique IDs for taskList).
type mdContext struct {
	idSeq int
}

func (c *mdContext) nextLocalID() string {
	c.idSeq++
	return fmt.Sprintf("md-%d", c.idSeq)
}

var (
	reHeading   = regexp.MustCompile(`^(#{1,6})\s+(.+)$`)
	reHRule     = regexp.MustCompile(`^---+$`)
	reOrdered   = regexp.MustCompile(`^\s*\d+\.\s+`)
	reBullet    = regexp.MustCompile(`^\s*[-*]\s+`)
	reTaskItem  = regexp.MustCompile(`^\s*[-*]\s+\[( |x|X)\]\s+(.*)$`)
	rePanelOpen = regexp.MustCompile(`^:::\s*([a-zA-Z]+)\s*$`)
)

// validPanelTypes are the panelType values accepted by Jira ADF.
var validPanelTypes = map[string]struct{}{
	"info":    {},
	"note":    {},
	"warning": {},
	"success": {},
	"error":   {},
	"tip":     {},
}

// isTableRow returns true if a line looks like a markdown table row (`| ... |`).
func isTableRow(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "|") && strings.Count(t, "|") >= 2
}

// isTableSeparator matches the `|---|---|` separator (with optional alignment colons).
var reTableSep = regexp.MustCompile(`^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)+\|?\s*$`)

func isTableSeparator(line string) bool {
	return reTableSep.MatchString(line)
}

func leadingSpaces(line string) int {
	n := 0
	for _, r := range line {
		switch r {
		case ' ':
			n++
		case '\t':
			n += 2
		default:
			return n
		}
	}
	return n
}

func isListLine(line string) (ordered bool, ok bool) {
	if reTaskItem.MatchString(line) {
		return false, false
	}
	if reOrdered.MatchString(line) {
		return true, true
	}
	if reBullet.MatchString(line) {
		return false, true
	}
	return false, false
}

// parseList parses a bullet or ordered list starting at lines[0], recursively
// nesting indented sublists inside their parent listItem.
func parseList(lines []string, ordered bool) (map[string]interface{}, int) {
	baseIndent := leadingSpaces(lines[0])
	var items []map[string]interface{}
	i := 0

	for i < len(lines) {
		ord, ok := isListLine(lines[i])
		if !ok {
			break
		}
		ind := leadingSpaces(lines[i])
		if ind < baseIndent {
			break
		}
		if ind > baseIndent {
			// Indented sublist belongs to the previous listItem.
			if len(items) == 0 {
				break
			}
			sub, consumed := parseList(lines[i:], ord)
			prevContent := items[len(items)-1]["content"].([]map[string]interface{})
			items[len(items)-1]["content"] = append(prevContent, sub)
			i += consumed
			continue
		}
		if ord != ordered {
			break
		}
		var text string
		if ordered {
			text = reOrdered.ReplaceAllString(lines[i], "")
		} else {
			text = reBullet.ReplaceAllString(lines[i], "")
		}
		items = append(items, map[string]interface{}{
			"type": "listItem",
			"content": []map[string]interface{}{
				{"type": "paragraph", "content": parseInline(text)},
			},
		})
		i++
	}

	listType := "bulletList"
	if ordered {
		listType = "orderedList"
	}
	return map[string]interface{}{
		"type":    listType,
		"content": items,
	}, i
}

// isBlockStart reports whether lines[i] begins a new block construct or blank
// line that should terminate a multi-line paragraph.
func isBlockStart(lines []string, i int) bool {
	line := lines[i]
	if strings.TrimSpace(line) == "" {
		return true
	}
	if m := rePanelOpen.FindStringSubmatch(line); m != nil {
		if _, ok := validPanelTypes[strings.ToLower(m[1])]; ok {
			return true
		}
	}
	if strings.HasPrefix(line, "```") ||
		reHeading.MatchString(line) ||
		reHRule.MatchString(strings.TrimSpace(line)) ||
		strings.HasPrefix(strings.TrimLeft(line, " "), "> ") ||
		strings.TrimSpace(line) == ">" ||
		reTaskItem.MatchString(line) ||
		reOrdered.MatchString(line) ||
		reBullet.MatchString(line) {
		return true
	}
	if isTableRow(line) && i+1 < len(lines) && isTableSeparator(lines[i+1]) {
		return true
	}
	return false
}

// splitTableRow splits a table row into cell strings, trimming the surrounding
// pipes while respecting escaped pipes (\|) and pipes inside inline code (`...`).
func splitTableRow(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")

	var out []string
	var cur strings.Builder
	inCode := false
	for i := 0; i < len(t); i++ {
		ch := t[i]
		if ch == '\\' && i+1 < len(t) && t[i+1] == '|' && !inCode {
			cur.WriteByte('|')
			i++
			continue
		}
		if ch == '`' {
			inCode = !inCode
			cur.WriteByte(ch)
			continue
		}
		if ch == '|' && !inCode {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	out = append(out, strings.TrimSpace(cur.String()))
	return out
}

// parseTable consumes table lines starting at lines[0] (header) and returns the
// ADF block plus the number of lines consumed.
func parseTable(lines []string) (map[string]interface{}, int) {
	headers := splitTableRow(lines[0])
	// lines[1] is the separator — skip it
	var rows []map[string]interface{}

	headerCells := make([]map[string]interface{}, 0, len(headers))
	for _, h := range headers {
		headerCells = append(headerCells, map[string]interface{}{
			"type":  "tableHeader",
			"attrs": map[string]interface{}{},
			"content": []map[string]interface{}{
				{"type": "paragraph", "content": parseInline(h)},
			},
		})
	}
	rows = append(rows, map[string]interface{}{
		"type":    "tableRow",
		"content": headerCells,
	})

	consumed := 2
	for consumed < len(lines) && isTableRow(lines[consumed]) {
		cells := splitTableRow(lines[consumed])
		// Pad/truncate to header width so cell count is stable
		if len(cells) < len(headers) {
			for len(cells) < len(headers) {
				cells = append(cells, "")
			}
		} else if len(cells) > len(headers) {
			cells = cells[:len(headers)]
		}
		rowCells := make([]map[string]interface{}, 0, len(cells))
		for _, c := range cells {
			rowCells = append(rowCells, map[string]interface{}{
				"type":  "tableCell",
				"attrs": map[string]interface{}{},
				"content": []map[string]interface{}{
					{"type": "paragraph", "content": parseInline(c)},
				},
			})
		}
		rows = append(rows, map[string]interface{}{
			"type":    "tableRow",
			"content": rowCells,
		})
		consumed++
	}

	return map[string]interface{}{
		"type": "table",
		"attrs": map[string]interface{}{
			"isNumberColumnEnabled": false,
			"layout":                "default",
		},
		"content": rows,
	}, consumed
}

// Inline parsing.
//
// We use a recursive approach so marks compose (e.g. `**`code`**` produces a
// strong text node carrying both the strong and code marks).

// inlineRe matches inline markdown tokens. Order in the alternation matters
// because the regex engine takes the leftmost-longest match within a single
// alternation slot — but here we expose each token as a distinct alternation
// so the leftmost match wins. We handle priority manually after matching.
var inlineRe = regexp.MustCompile(
	"`[^`]+`" + // code (highest priority — atomic)
		`|\*\*(?:[^*]|\*(?:[^*]))+?\*\*` + // bold **...** (non-greedy, allow lone *)
		`|__(?:[^_]|_(?:[^_]))+?__` + // bold __...__
		`|~~[^~]+~~` + // strikethrough
		`|\*[^\s*][^*]*?\*` + // italic *...* (must not start with space)
		`|_[^\s_][^_]*?_` + // italic _..._ (word-boundary checked below)
		`|@\[[^\]]+\]\([^)\s]+\)` + // mention @[Name](accountId)
		`|!\[[^\]]*\]\([^)]+\)` + // image ![alt](url)
		`|\[[^\]]+\]\([^)]+\)` + // link [text](url)
		`|https?://[^\s<>]+`, // bare URL
)

var (
	linkTokenRe    = regexp.MustCompile(`^\[([^\]]+)\]\(([^)]+)\)$`)
	imageTokenRe   = regexp.MustCompile(`^!\[([^\]]*)\]\(([^)]+)\)$`)
	mentionTokenRe = regexp.MustCompile(`^@\[([^\]]+)\]\(([^)\s]+)\)$`)
)

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func parseInline(text string) []map[string]interface{} {
	return parseInlineWithMarks(text, nil)
}

// parseInlineWithMarks parses text and applies the given marks to every emitted
// text node, in addition to whatever marks the matched tokens add themselves.
func parseInlineWithMarks(text string, inherited []map[string]interface{}) []map[string]interface{} {
	if text == "" {
		return nil
	}

	matches := inlineRe.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return []map[string]interface{}{textNode(text, inherited)}
	}

	var nodes []map[string]interface{}
	cursor := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		tok := text[start:end]
		// Do not italicize underscores inside identifiers like foo_bar_baz.
		if strings.HasPrefix(tok, "_") && !strings.HasPrefix(tok, "__") {
			if (start > 0 && isWordByte(text[start-1])) || (end < len(text) && isWordByte(text[end])) {
				continue
			}
		}
		if start > cursor {
			nodes = append(nodes, textNode(text[cursor:start], inherited))
		}
		nodes = append(nodes, parseInlineToken(tok, inherited)...)
		cursor = end
	}
	if cursor < len(text) {
		nodes = append(nodes, textNode(text[cursor:], inherited))
	}
	return nodes
}

func parseInlineToken(tok string, inherited []map[string]interface{}) []map[string]interface{} {
	switch {
	case strings.HasPrefix(tok, "`") && strings.HasSuffix(tok, "`"):
		// Code is atomic — no further parsing inside.
		// The Jira ADF spec forbids combining code with strong/em/link/strike/
		// underline/textColor on the same text node, so we drop those and keep
		// only the code mark.
		return []map[string]interface{}{
			textNode(tok[1:len(tok)-1], []map[string]interface{}{{"type": "code"}}),
		}
	case (strings.HasPrefix(tok, "**") && strings.HasSuffix(tok, "**")) ||
		(strings.HasPrefix(tok, "__") && strings.HasSuffix(tok, "__")):
		return parseInlineWithMarks(tok[2:len(tok)-2], appendMark(inherited, "strong"))
	case strings.HasPrefix(tok, "~~") && strings.HasSuffix(tok, "~~"):
		return parseInlineWithMarks(tok[2:len(tok)-2], appendMark(inherited, "strike"))
	case (strings.HasPrefix(tok, "*") && strings.HasSuffix(tok, "*")) ||
		(strings.HasPrefix(tok, "_") && strings.HasSuffix(tok, "_")):
		return parseInlineWithMarks(tok[1:len(tok)-1], appendMark(inherited, "em"))
	case strings.HasPrefix(tok, "@["):
		// A mention is its own node and carries no marks. Names are resolved
		// to account ids before conversion (Client.ResolveMentions); an
		// unresolved `@[Name]` never matches and stays plain text.
		if mm := mentionTokenRe.FindStringSubmatch(tok); mm != nil {
			return []map[string]interface{}{{
				"type": "mention",
				"attrs": map[string]interface{}{
					"id":   strings.TrimPrefix(mm[2], "accountid:"),
					"text": "@" + mm[1],
				},
			}}
		}
	case strings.HasPrefix(tok, "!["):
		if im := imageTokenRe.FindStringSubmatch(tok); im != nil {
			label := strings.TrimSpace(im[1])
			if label == "" {
				label = im[2]
			}
			marks := append([]map[string]interface{}{}, inherited...)
			marks = append(marks, linkMarkFor(im[2]))
			return []map[string]interface{}{textNode(label, marks)}
		}
	case strings.HasPrefix(tok, "http://"), strings.HasPrefix(tok, "https://"):
		// Inside [text](url) the text is already a link: don't nest another.
		if hasMark(inherited, "link") {
			break
		}
		url, rest := splitURLTail(tok)
		nodes := []map[string]interface{}{
			textNode(url, append(append([]map[string]interface{}{}, inherited...), linkMarkFor(url))),
		}
		if rest != "" {
			nodes = append(nodes, textNode(rest, inherited))
		}
		return nodes
	case strings.HasPrefix(tok, "["):
		lm := linkTokenRe.FindStringSubmatch(tok)
		if lm != nil {
			linkMark := map[string]interface{}{
				"type":  "link",
				"attrs": map[string]interface{}{"href": lm[2]},
			}
			marks := append([]map[string]interface{}{}, inherited...)
			marks = append(marks, linkMark)
			return parseInlineWithMarks(lm[1], marks)
		}
	}
	// Fallback: emit as plain text with inherited marks.
	return []map[string]interface{}{textNode(tok, inherited)}
}

func linkMarkFor(href string) map[string]interface{} {
	return map[string]interface{}{
		"type":  "link",
		"attrs": map[string]interface{}{"href": href},
	}
}

func hasMark(marks []map[string]interface{}, markType string) bool {
	for _, m := range marks {
		if m["type"] == markType {
			return true
		}
	}
	return false
}

// splitURLTail separates a bare URL from the punctuation that follows it in
// a sentence: "see https://x.io/a." links https://x.io/a and keeps the dot
// as text. A closing parenthesis stays in the URL only when the URL opened
// it (https://en.wikipedia.org/wiki/Go_(game)).
func splitURLTail(tok string) (url, rest string) {
	end := len(tok)
	for end > 0 {
		c := tok[end-1]
		if strings.ContainsRune(".,;:!?\"'", rune(c)) {
			end--
			continue
		}
		if c == ')' && strings.Count(tok[:end], ")") > strings.Count(tok[:end], "(") {
			end--
			continue
		}
		break
	}
	return tok[:end], tok[end:]
}

func textNode(text string, marks []map[string]interface{}) map[string]interface{} {
	n := map[string]interface{}{"type": "text", "text": text}
	if len(marks) > 0 {
		// Copy so callers can keep appending without aliasing.
		out := make([]map[string]interface{}, len(marks))
		copy(out, marks)
		n["marks"] = out
	}
	return n
}

func appendMark(existing []map[string]interface{}, markType string) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(existing)+1)
	out = append(out, existing...)
	out = append(out, map[string]interface{}{"type": markType})
	return out
}
