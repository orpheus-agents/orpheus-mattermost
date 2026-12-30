package delivery

import (
	"fmt"
	"strings"

	"github.com/orpheus-agents/orpheus-mattermost/internal/attachments"
)

// OpenCode can promote a progress message to an answer without changing its ID.
func ProgressID(mid string, version int) string {
	if version < 6 {
		return mid
	}
	return "progress:" + mid
}

// ReuseProgress accepts only a contiguous matching prefix. Once a chunk
// changes or is absent, publish the remaining answer in reading order.
func (p *Publisher) ReuseProgress(parts []Part) ([]Part, error) {
	if len(parts) == 0 {
		return parts, nil
	}
	first := parts[0].Receipt
	if first.RenderVersion < 6 && len(first.Attachments) == 0 {
		return parts, nil
	}
	prefix := true
	separate := false
	for i, part := range parts {
		key := part.Receipt
		key.MessageID = ProgressID(first.MessageID, first.RenderVersion)
		post, r, found, err := p.lookup(key)
		if err != nil {
			return nil, err
		}
		if !found || strings.TrimSpace(part.Text) == "" {
			prefix = false
			continue
		}
		if key.MessageID != first.MessageID {
			if r.RenderVersion != key.RenderVersion || len(r.Attachments) != 0 || len(post.FileIDs) != 0 {
				return nil, fmt.Errorf("%w: invalid progress receipt", ErrConflict)
			}
			if _, _, exists, err := p.lookup(part.Receipt); err != nil {
				return nil, err
			} else if exists {
				prefix = false
			}
		}
		if !prefix || r.Hash != key.Hash || r.Parts != key.Parts || r.RenderVersion != key.RenderVersion || len(r.Attachments) != 0 || len(post.FileIDs) != 0 {
			prefix = false
			continue
		}
		if p.promoted == nil {
			p.promoted = make(map[string]bool)
		}
		p.promoted[post.ID] = true
		parts[i].Receipt.MessageID = key.MessageID
		parts[i].Receipt.Attachments = nil
		if i == 0 {
			separate = true
		}
	}
	if len(first.Attachments) == 0 || p.SkipAttachments {
		return parts, nil
	}
	// Keep the file delivery identity even if the original text was deleted.
	first.MessageID = "answer_files:" + first.MessageID
	first.Hash = attachments.Hash(nil)
	first.Parts = 1
	_, _, exists, err := p.lookup(first)
	if err != nil {
		return nil, err
	}
	if separate || exists {
		parts[0].Receipt.Attachments = nil
		parts = append(parts, Part{Receipt: first})
	}
	return parts, nil
}
