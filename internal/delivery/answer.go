package delivery

import (
	"context"
	"strings"
	"time"
)

// RecordAnswer runs only after every part has passed reconciliation. A reused
// comment alone has no Mattermost publication time for its change of role.
func (p *Publisher) RecordAnswer(parts []Part, finished *time.Time) {
	for _, part := range parts {
		if part.reused {
			continue
		}
		if p.SkipAttachments {
			part.Receipt.Attachments = nil
		}
		if strings.TrimSpace(part.Text) == "" && len(part.Receipt.Attachments) == 0 {
			continue
		}
		// Legacy progress and answers shared an ID. A post predating completion
		// cannot be the publication of a terminal answer.
		if part.Receipt.RenderVersion < 6 && finished != nil {
			post, _, found, err := p.lookup(part.Receipt)
			if err != nil || !found || post.CreateAt < finished.UnixMilli() {
				continue
			}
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
		if strings.TrimSpace(post.Message) != "" {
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
