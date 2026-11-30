package conversation

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

var mentionPrefix = regexp.MustCompile(`^@([A-Za-z0-9_.-][A-Za-z0-9_.:-]*)`)

const (
	mentionSuffix    = ".:-_"
	maxMentionHandle = 64
)

func leadingMention(body string) string {
	opening := strings.TrimLeftFunc(body, unicode.IsSpace)
	match := mentionPrefix.FindStringSubmatch(opening)
	if match == nil || continuesMention(opening[len(match[0]):]) {
		return ""
	}
	if len(strings.TrimRight(match[1], mentionSuffix)) > maxMentionHandle {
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

func continuesMention(tail string) bool {
	next, _ := utf8.DecodeRuneInString(tail)
	return unicode.IsLetter(next) || unicode.IsNumber(next) || next == '_' || next == '-' || next == ':' || next == '@'
}

func mentionsBotWithSuffix(handle, username string) bool {
	suffix, ok := strings.CutPrefix(handle, strings.ToLower(username))
	return username != "" && ok && strings.Trim(suffix, mentionSuffix) == ""
}

func definitelyOtherRecipient(handle, username string) bool {
	// Shared channels can contain username:remote accounts. Check the complete
	// handle against Mattermost before treating one of these tokens as an address.
	return handle != "" && !mentionsBotWithSuffix(handle, username) &&
		!strings.Contains(strings.TrimRight(handle, mentionSuffix), ":")
}

func broadcastMention(handle string) bool {
	switch strings.TrimRight(handle, mentionSuffix) {
	case "channel", "here", "all":
		return true
	}
	return false
}

// competingRecipients returns the handles to look up before accepting a
// leading token with punctuation, an alias, or a shared-channel username.
// The names are ordered by decreasing length and share the shortest prefix.
func competingRecipients(handle, username string) []string {
	minLength := max(1, len(strings.TrimRight(handle, mentionSuffix)))
	if mentionsBotWithSuffix(handle, username) {
		minLength = len(username) + 1
	}
	var candidates []string
	for end := min(len(handle), maxMentionHandle); end >= minLength; end-- {
		// A shared-channel username must have a nonempty remote name.
		if handle[end-1] != ':' {
			candidates = append(candidates, handle[:end])
		}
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
	return matchesConfiguredAddress(body, workflow)
}

func matchesConfiguredAddress(body string, workflow config.Workflow) bool {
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
