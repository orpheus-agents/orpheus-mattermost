package delivery

import (
	"fmt"
	"strings"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/attachments"
)

// OpenCode can promote a progress message to an answer without changing its ID.
func ProgressID(mid string, version int) string {
	if version < 6 {
		return mid
	}
	return "progress:" + mid
}

type progressChunk struct {
	Receipt
	at int64
	id string
}

// Validate the original delivery independently of the size and text of
// the eventual answer. Even a discarded suffix must have valid identities.
func (p *Publisher) progressReceipts(first Receipt, finished *time.Time) (map[int]progressChunk, error) {
	mid := ProgressID(first.MessageID, first.RenderVersion)
	receipts := make(map[int]progressChunk)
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
		// An older text-only post predating completion could only be progress.
		if mid == first.MessageID && finished != nil && post.CreateAt > 0 && post.CreateAt < finished.UnixMilli() {
			r.LegacyProgress = true
		}
		receipts[r.Part] = progressChunk{r, post.CreateAt, post.ID}
	}
	return receipts, nil
}

// ReuseProgress accepts only a contiguous matching prefix of visible chunks.
// Whitespace-only progress never creates a post.
func (p *Publisher) ReuseProgress(parts []Part, finished *time.Time) ([]Part, error) {
	if len(parts) == 0 {
		return parts, nil
	}
	first := parts[0].Receipt
	receipts, err := p.progressReceipts(first, finished)
	if err != nil {
		return nil, err
	}
	prefix, reused := true, false
	var previous progressChunk
	for i := range parts {
		part := &parts[i]
		legacy := first.RenderVersion < 6
		part.Receipt.LegacyAnswer = legacy
		r, found := receipts[i]
		// A changed legacy chunk needs a distinct answer key. Keep it even
		// if its original progress post is deleted before a later replay.
		answer := part.Receipt
		if legacy {
			answer.MessageID = "answer:" + first.MessageID
		}
		if legacy || found {
			_, _, exists, err := p.lookup(answer)
			if err != nil {
				return nil, err
			}
			if !exists && legacy && len(answer.Attachments) > 0 {
				exists, err = p.hasFileDelivery(Part{Receipt: answer})
				if err != nil {
					return nil, err
				}
			}
			if exists {
				part.Receipt = answer
				prefix = false
				continue
			}
		}
		if strings.TrimSpace(part.Text) == "" {
			if legacy && found && r.LegacyProgress && len(part.Receipt.Attachments) > 0 {
				part.Receipt = answer
			}
			continue
		}
		// Use the same order as mattermost.Sort. A formerly blank chunk
		// may have been published after its suffix.
		outOfOrder := reused && found && (r.at < previous.at || r.at == previous.at && r.id < previous.id)
		if !prefix || !found || r.Hash != part.Receipt.Hash || outOfOrder {
			prefix = false
			if legacy && found && (r.LegacyProgress || outOfOrder && r.Hash == part.Receipt.Hash) {
				part.Receipt = answer
			}
			continue
		}
		previous = r
		part.Receipt = r.Receipt
		part.reused = true
		reused = true
	}
	if len(first.Attachments) == 0 {
		return parts, nil
	}
	// Keep the file delivery identity even if the original text was deleted.
	first.MessageID = "answer_files:" + first.MessageID
	first.Hash = attachments.Hash(nil)
	first.Parts = 1
	exists, err := p.hasFileDelivery(Part{Receipt: first})
	if err != nil {
		return nil, err
	}
	// If the original file post already exists, preserve that binding.
	if reused && !parts[0].reused {
		found, err := p.hasFileDelivery(parts[0])
		if err != nil {
			return nil, err
		}
		if found {
			reused = false
		}
	}
	if reused || exists {
		parts[0].Receipt.Attachments = nil
		parts = append(parts, Part{Receipt: first})
	}
	return parts, nil
}

// Repairs survive deletion of the parent post. Look up their deterministic
// identities before deciding which message owns the sealed output.
func (p *Publisher) hasFileDelivery(part Part) (bool, error) {
	_, r, found, err := p.lookup(part.Receipt)
	if err != nil {
		return false, err
	}
	if found && (len(r.Attachments) > 0 || strings.HasPrefix(r.MessageID, "answer_files:")) {
		return true, nil
	}
	for _, file := range part.Receipt.Attachments {
		_, _, found, err := p.lookup(repairPart(part, file).Receipt)
		if err != nil || found {
			return found, err
		}
	}
	return false, nil
}
