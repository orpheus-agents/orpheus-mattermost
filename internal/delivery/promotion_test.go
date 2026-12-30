package delivery

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/conversation"
)

func TestPromotedChunksSurviveLostFileResponse(t *testing.T) {
	p, mm, base := setup()
	text := strings.Repeat("x", 100)
	render := conversation.Render{Version: 6, MaxChars: 64, Commentary: true}
	progress := Parts(p.Key, "session", "run", ProgressID("answer", 6), text, render, nil)
	if err := p.Publish(t.Context(), progress[0]); err != nil {
		t.Fatal(err)
	}
	mm.posts[0].CreateAt = 100
	pass := func(lose bool) error {
		p = &Publisher{MM: mm, Key: p.Key, BotID: p.BotID}
		if err := p.Refresh(t.Context()); err != nil {
			return err
		}
		parts := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", text, render, base.Receipt.Attachments))
		for _, part := range parts {
			if len(part.Receipt.Attachments) > 0 {
				mm.lose = lose
			}
			if err := p.Publish(t.Context(), part); err != nil {
				return err
			}
		}
		return nil
	}
	if err := pass(true); err == nil {
		t.Fatal("expected lost response")
	}
	for range 2 {
		if err := pass(false); err != nil {
			t.Fatal(err)
		}
	}
	if mm.calls != 3 || mm.posts[0].Message+mm.posts[1].Message != text || mm.posts[2].Message != "" || len(mm.posts[2].FileIDs) != 1 {
		t.Fatal("wrong publication", mm.posts)
	}
	for i := 1; i < len(p.Posts); i++ {
		p.Posts[i].CreateAt = 200
	}
	snapshot := conversation.Snapshot{Sessions: []conversation.Session{{ID: "session", Messages: []conversation.Message{{ID: "answer", RunID: "run", Role: "assistant", Kind: "answer"}}}}}
	if at, err := p.FirstAnswerAt(t.Context(), snapshot); err != nil || !at.Equal(time.UnixMilli(100)) {
		t.Fatal("promoted text did not open the thread", at, err)
	}
	mm.posts = mm.posts[1:]
	if err := pass(false); err != nil || mm.calls != 4 || mm.posts[2].Message != progress[0].Text || len(mm.posts[2].FileIDs) != 0 {
		t.Fatal("deleted text caused file replay", err, mm.posts)
	}
	base.Receipt.Attachments[0].SHA256 = "changed"
	if err := pass(false); !errors.Is(err, ErrConflict) || mm.calls != 4 {
		t.Fatal("changed file did not conflict", err)
	}
}
