package delivery

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/mattermost"
)

// RecordAnswer runs only after every part has passed reconciliation. A reused
// comment alone has no Mattermost publication time for its change of role.
func (p *Publisher) RecordAnswer(parts []Part) error {
	candidates := make([]Part, 0, len(parts))
	for _, part := range parts {
		if part.reused || strings.TrimSpace(part.Text) == "" && len(part.Receipt.Attachments) == 0 {
			continue
		}
		// Repairs have their own identities. The sealed manifest lets us
		// recognize a surviving repair even after deletion of the original.
		for _, file := range part.Receipt.Attachments {
			repair := repairPart(part, file)
			if p.SkipAttachments {
				if _, _, _, err := p.find(repair); err != nil {
					return err
				}
			}
			candidates = append(candidates, repair)
		}
		if p.SkipAttachments || part.Receipt.LegacyAnswer {
			_, r, found, err := p.find(part)
			if err != nil {
				return err
			}
			if !found || part.Receipt.LegacyAnswer && !r.LegacyAnswer && len(r.Attachments) == 0 {
				continue
			}
			part.Receipt = r
		}
		if strings.TrimSpace(part.Text) != "" || len(part.Receipt.Attachments) > 0 {
			candidates = append(candidates, part)
		}
	}
	p.answers = append(p.answers, candidates...)
	return nil
}

// FirstAnswerAt revalidates the candidates against the refreshed thread.
// For file-only posts the visible upload or its repair supplies the boundary.
func (p *Publisher) FirstAnswerAt(ctx context.Context) (time.Time, error) {
	type candidate struct {
		post    mattermost.Post
		receipt Receipt
		text    bool
	}
	candidates := make([]candidate, 0, len(p.answers))
	for _, part := range p.answers {
		post, r, found, err := p.find(part)
		if err != nil || !found || post.RootID != p.Key.Root || len(r.Attachments) != len(part.Receipt.Attachments) {
			continue
		}
		text := !strings.HasPrefix(r.MessageID, "attachment_repair:") && strings.TrimSpace(part.Text) != "" && strings.TrimSpace(post.Message) != ""
		candidates = append(candidates, candidate{post, r, text})
	}
	// A later file service outage cannot change an earlier answer boundary.
	slices.SortFunc(candidates, func(a, b candidate) int {
		if n := cmp.Compare(a.post.CreateAt, b.post.CreateAt); n != 0 || a.text == b.text {
			return n
		}
		if a.text {
			return -1
		}
		return 1
	})
	for _, c := range candidates {
		if c.text {
			return time.UnixMilli(c.post.CreateAt), nil
		}
		for _, artifact := range c.receipt.Attachments {
			visible, err := p.verified(ctx, c.post, artifact)
			if err != nil {
				return time.Time{}, err
			}
			if visible {
				return time.UnixMilli(c.post.CreateAt), nil
			}
		}
	}
	return time.Time{}, nil
}
