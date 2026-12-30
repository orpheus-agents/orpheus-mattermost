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

// Validate the original delivery independently of the size and text of
// the eventual answer. Even a discarded suffix must have valid identities.
func (p *Publisher) progressReceipts(first Receipt) (map[int]Receipt, error) {
	mid := ProgressID(first.MessageID, first.RenderVersion)
	receipts := make(map[int]Receipt)
	seen := make(map[int]bool)
	total := 0
	for _, post := range p.Posts {
		r, valid := p.receipt(post)
		if !valid || r.SessionID != first.SessionID || r.RunID != first.RunID || r.MessageID != mid {
			continue
		}
		if seen[r.Part] {
			return nil, fmt.Errorf("%w: duplicate receipt", ErrConflict)
		}
		seen[r.Part] = true
		if r.Part < 0 || r.Part >= r.Parts || r.RenderVersion != first.RenderVersion {
			return nil, fmt.Errorf("%w: invalid progress chunks", ErrConflict)
		}
		if r.LegacyAnswer || len(r.Attachments) != 0 || len(post.FileIDs) != 0 {
			// The shared legacy key can also identify an ordinary answer.
			if mid == first.MessageID {
				continue
			}
			return nil, fmt.Errorf("%w: invalid progress receipt", ErrConflict)
		}
		if total != 0 && total != r.Parts {
			return nil, fmt.Errorf("%w: inconsistent progress chunks", ErrConflict)
		}
		total = r.Parts
		receipts[r.Part] = r
	}
	return receipts, nil
}

// ReuseProgress accepts only a contiguous matching prefix of visible chunks.
// Whitespace-only progress never creates a post.
func (p *Publisher) ReuseProgress(parts []Part) ([]Part, error) {
	if len(parts) == 0 {
		return parts, nil
	}
	first := parts[0].Receipt
	receipts, err := p.progressReceipts(first)
	if err != nil {
		return nil, err
	}
	for i := range parts {
		parts[i].Receipt.LegacyAnswer = first.RenderVersion < 6
	}
	for i, part := range parts {
		if strings.TrimSpace(part.Text) == "" {
			continue
		}
		r, ok := receipts[i]
		if !ok || r.Hash != part.Receipt.Hash {
			break
		}
		if r.MessageID != first.MessageID {
			if _, _, exists, err := p.lookup(part.Receipt); err != nil {
				return nil, err
			} else if exists {
				break
			}
		}
		parts[i].Receipt = r
		parts[i].reused = true
	}
	if len(first.Attachments) == 0 {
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
	if parts[0].reused || exists {
		parts[0].Receipt.Attachments = nil
		parts = append(parts, Part{Receipt: first})
	}
	return parts, nil
}
