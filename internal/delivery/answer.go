package delivery

import (
	"context"
	"strings"
	"time"
)

// RecordAnswer runs only after every part has passed reconciliation. A reused
// comment alone has no Mattermost publication time for its change of role.
func (p *Publisher) RecordAnswer(parts []Part) {
	for _, part := range parts {
		if part.reused {
			continue
		}
		if p.SkipAttachments || part.Receipt.LegacyAnswer {
			// A partial upload can retain all original file references even
			// when only the text survived. Recheck that exact receipt later.
			_, r, found, err := p.find(part)
			if err != nil || !found {
				continue
			}
			if part.Receipt.LegacyAnswer && !r.LegacyAnswer && len(r.Attachments) == 0 {
				// A stale running snapshot may publish progress after the
				// run completed. Creation time cannot prove this was an answer.
				continue
			}
			part.Receipt = r
		}
		if strings.TrimSpace(part.Text) == "" && len(part.Receipt.Attachments) == 0 {
			continue
		}
		p.answers = append(p.answers, part)
	}
}

// FirstAnswerAt revalidates the candidates against the refreshed thread.
// For file-only posts the visible upload or its repair supplies the boundary.
func (p *Publisher) FirstAnswerAt(ctx context.Context) (time.Time, error) {
	var first time.Time
	consider := func(ms int64) {
		at := time.UnixMilli(ms)
		if first.IsZero() || at.Before(first) {
			first = at
		}
	}
	for _, part := range p.answers {
		post, r, found, err := p.find(part)
		if err != nil || !found || post.RootID != p.Key.Root {
			continue
		}
		if strings.TrimSpace(part.Text) != "" && strings.TrimSpace(post.Message) != "" {
			consider(post.CreateAt)
			continue
		}
		for _, artifact := range r.Attachments {
			visible, err := p.verified(ctx, post, artifact)
			if err != nil {
				return time.Time{}, err
			}
			if visible {
				consider(post.CreateAt)
				continue
			}
			repair, receipt, found, err := p.find(repairPart(part, artifact))
			if err != nil || !found {
				continue
			}
			visible, err = p.verified(ctx, repair, receipt.Attachments[0])
			if err != nil {
				return time.Time{}, err
			}
			if visible {
				consider(repair.CreateAt)
			}
		}
	}
	return first, nil
}
