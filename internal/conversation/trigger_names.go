package conversation

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

var mentionPrefix = regexp.MustCompile(`^@([A-Za-z0-9_.-]+)`)

func leadingMention(body string) string {
	match := mentionPrefix.FindStringSubmatch(strings.TrimLeftFunc(body, unicode.IsSpace))
	if match == nil {
		return ""
	}
	// A Setext heading is visible text. Indented Markdown code is not.
	doc := proseMarkdown.Parser().Parse(text.NewReader([]byte(body)))
	switch doc.FirstChild().(type) {
	case *ast.Paragraph, *ast.Heading:
		return strings.ToLower(match[1])
	default:
		return ""
	}
}

func mentionsBotWithSuffix(handle, username string) bool {
	suffix, ok := strings.CutPrefix(handle, strings.ToLower(username))
	return username != "" && ok && strings.Trim(suffix, ".-_") == ""
}

func addressesSomeoneElse(body, username string) bool {
	handle := leadingMention(body)
	return handle != "" && !mentionsBotWithSuffix(handle, username)
}

// possibleLongerRecipients returns the known-handle alternatives before
// interpreting trailing handle characters as punctuation on the bot's name.
func possibleLongerRecipients(handle, username string) []string {
	if !mentionsBotWithSuffix(handle, username) {
		return nil
	}
	const maxGroupHandle = 64
	var candidates []string
	for end := min(len(handle), maxGroupHandle); end > len(username); end-- {
		candidates = append(candidates, handle[:end])
	}
	return candidates
}

// AddressesBot tests the workflow's address forms for human and allowed
// external bot posts. Self-triggering requires an explicit username mention.
func AddressesBot(body string, workflow config.Workflow, username string) bool {
	if strings.Contains(body, "@") &&
		(Mention(body, []string{username}) || mentionsBotWithSuffix(leadingMention(body), username)) {
		return true
	}
	if !workflow.HasTriggerNames() {
		return false
	}

	source := []byte(body)
	doc := proseMarkdown.Parser().Parse(text.NewReader(source))
	paragraph, ok := doc.FirstChild().(*ast.Paragraph)
	if !ok {
		return false
	}
	line := paragraph.Lines().At(0)
	if strings.TrimSpace(body[:line.Start]) != "" {
		return false
	}
	lineEnd := line.Start + len(strings.TrimRight(body[line.Start:line.Stop], "\r\n"))

	// Follow contiguous text in the opening line. Inline Markdown and links
	// end the span, while text on later lines cannot extend the address.
	end := line.Start
	for child := paragraph.FirstChild(); child != nil && end < lineEnd; child = child.NextSibling() {
		node, ok := child.(*ast.Text)
		if !ok || node.Segment.Start != end {
			break
		}
		end = min(node.Segment.Stop, lineEnd)
	}
	// Keep trailing source whitespace that Goldmark omits so explicit regex anchors see the full line.
	if strings.TrimSpace(body[end:lineEnd]) == "" {
		end = lineEnd
	}
	return workflow.MatchesTriggerName(strings.TrimLeftFunc(body[line.Start:end], unicode.IsSpace), end == lineEnd)
}
