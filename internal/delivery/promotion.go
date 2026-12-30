package delivery

import (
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

// ReuseProgress matches text against original receipts, preserving user edits.
// A missing chunk is sent normally. A changed answer gets its own identity.
func (p *Publisher) ReuseProgress(parts []Part) []Part {
	if len(parts) == 0 {
		return parts
	}
	first := parts[0].Receipt
	if first.RenderVersion < 6 && len(first.Attachments) == 0 {
		return parts
	}
	separate := false
	for i, part := range parts {
		progress := part
		progress.AllowTextEdits = true
		progress.Receipt.MessageID = ProgressID(first.MessageID, first.RenderVersion)
		progress.Receipt.Attachments = nil
		post, receipt, found, err := p.find(progress)
		if !found || err != nil || len(receipt.Attachments) != 0 || len(post.FileIDs) != 0 || strings.TrimSpace(part.Text) == "" {
			continue
		}
		// An existing answer must still pass the normal receipt checks.
		if first.RenderVersion >= 6 {
			if _, _, exists, _ := p.find(part); exists {
				continue
			}
		}
		if p.promoted == nil {
			p.promoted = make(map[string]bool)
		}
		p.promoted[post.ID] = true
		parts[i] = progress
		if i == 0 {
			separate = true
		}
	}
	if len(first.Attachments) == 0 || p.SkipAttachments {
		return parts
	}
	// Keep the file delivery identity even if the original text was deleted.
	first.MessageID = "answer_files:" + first.MessageID
	first.Hash = attachments.Hash(nil)
	first.Parts = 1
	extra := Part{Receipt: first}
	if _, _, exists, _ := p.find(extra); separate || exists {
		parts[0].Receipt.Attachments = nil
		parts = append(parts, extra)
	}
	return parts
}
