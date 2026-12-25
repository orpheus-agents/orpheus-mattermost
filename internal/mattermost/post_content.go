package mattermost

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

// HasContent reports whether the post contains text, a file, or a meaningful card.
func (p Post) HasContent() bool {
	if strings.TrimSpace(p.Message) != "" || len(p.FileIDs) > 0 {
		return true
	}
	raw := p.Props["attachments"]
	var cards []json.RawMessage
	return len(raw) > 0 && json.Unmarshal(raw, &cards) == nil && slices.ContainsFunc(cards, cardHasContent)
}

func cardHasContent(raw json.RawMessage) bool {
	var card map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&card) != nil {
		return false
	}
	for _, key := range [...]string{"fallback", "pretext", "author_name", "author_link", "title", "title_link", "text", "image_url", "thumb_url", "footer"} {
		if nonBlankText(card[key]) {
			return true
		}
	}
	fields, _ := card["fields"].([]any)
	for _, entry := range fields {
		field, _ := entry.(map[string]any)
		if nonBlankText(field["title"]) || fieldValueHasContent(field["value"]) {
			return true
		}
	}
	actions, _ := card["actions"].([]any)
	return slices.ContainsFunc(actions, actionHasContent)
}

func nonBlankText(value any) bool {
	text, _ := value.(string)
	return strings.TrimSpace(text) != ""
}

func actionHasContent(entry any) bool {
	action, _ := entry.(map[string]any)
	if nonBlankText(action["name"]) || nonBlankText(action["tooltip"]) {
		return true
	}
	options, _ := action["options"].([]any)
	return slices.ContainsFunc(options, func(entry any) bool {
		option, _ := entry.(map[string]any)
		return nonBlankText(option["text"])
	})
}

// Only fields[].value contains arbitrary user data. Card and action metadata
// above are checked by name.
func fieldValueHasContent(value any) bool {
	switch v := value.(type) {
	case bool, json.Number:
		return true
	case string:
		return strings.TrimSpace(v) != ""
	case []any:
		return slices.ContainsFunc(v, fieldValueHasContent)
	case map[string]any:
		for _, child := range v {
			if fieldValueHasContent(child) {
				return true
			}
		}
	}
	return false
}
