package delivery

import (
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/conversation"
)

// FirstAnswerAt finds the earliest published answer still visible in the thread.
func (p *Publisher) FirstAnswerAt(snapshot conversation.Snapshot) time.Time {
	type answerKey struct{ session, run, message string }
	answers := make(map[answerKey]bool)
	for _, s := range snapshot.Sessions {
		for _, m := range s.Messages {
			if m.Role == "assistant" && m.Kind == "answer" && m.Position >= 0 {
				answers[answerKey{s.ID, m.RunID, m.ID}] = true
			}
		}
		for _, r := range s.Runs {
			if r.Terminal() && r.FinalMessageID == "" {
				answers[answerKey{s.ID, r.ID, "attachments_only"}] = true
			}
		}
	}
	var first time.Time
	for _, post := range p.Posts {
		receipt, ok := p.receipt(post)
		if !ok || post.RootID != p.Key.Root || !answers[answerKey{receipt.SessionID, receipt.RunID, receipt.MessageID}] {
			continue
		}
		at := time.UnixMilli(post.CreateAt)
		if first.IsZero() || at.Before(first) {
			first = at
		}
	}
	return first
}
