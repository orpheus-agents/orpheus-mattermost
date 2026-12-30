package delivery

import (
	"encoding/json"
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
		parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", text, render, base.Receipt.Attachments), nil)
		if err != nil {
			return err
		}
		for _, part := range parts {
			if len(part.Receipt.Attachments) > 0 {
				mm.lose = lose
			}
			if err := p.Publish(t.Context(), part); err != nil {
				return err
			}
		}
		return p.RecordAnswer(parts)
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
	if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.Equal(time.UnixMilli(200)) {
		t.Fatal("expected first visible answer chunk", at, err)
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

func TestChangedAnswerDoesNotReuseLaterProgress(t *testing.T) {
	p, mm, _ := setup()
	render := conversation.Render{Version: 6, MaxChars: 64, Commentary: true}
	suffix := strings.Repeat("x", 36)
	for _, part := range Parts(p.Key, "session", "run", "progress:answer", strings.Repeat("a", 64)+suffix, render, nil) {
		if err := p.Publish(t.Context(), part); err != nil {
			t.Fatal(err)
		}
	}
	answer := strings.Repeat("b", 64) + suffix
	for range 2 {
		parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", answer, render, nil), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			if err := p.Publish(t.Context(), part); err != nil {
				t.Fatal(err)
			}
		}
	}
	if mm.calls != 4 || mm.posts[2].Message+mm.posts[3].Message != answer {
		t.Fatal("out-of-order answer", mm.posts)
	}
}

func TestGrowingAnswerKeepsEditedPrefixAndSendsFiles(t *testing.T) {
	for _, version := range []int{5, 6} {
		p, mm, base := setup()
		render := conversation.Render{Version: version, MaxChars: 64, Commentary: true}
		prefix := strings.Repeat("x", 64)
		comment := Parts(p.Key, "session", "run", ProgressID("answer", version), prefix, render, nil)[0]
		if err := p.Publish(t.Context(), comment); err != nil {
			t.Fatal(err)
		}
		mm.posts[0].Message = "edited"
		for range 2 {
			p = &Publisher{MM: mm, Key: p.Key, BotID: p.BotID}
			if err := p.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", prefix+"suffix", render, base.Receipt.Attachments), nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range parts {
				part.AllowTextEdits = true
				if err := p.Publish(t.Context(), part); err != nil {
					t.Fatal(err)
				}
			}
		}
		if mm.calls != 3 || mm.posts[0].Message != "edited" || mm.posts[1].Message != "suffix" || mm.posts[2].Message != "" || len(mm.posts[2].FileIDs) != 1 {
			t.Fatal("unexpected replay", version, mm.posts)
		}
	}
}

func TestShorterAnswerReusesOriginalChunkCount(t *testing.T) {
	for _, version := range []int{5, 6} {
		p, mm, base := setup()
		render := conversation.Render{Version: version, MaxChars: 64, Commentary: true}
		prefix := strings.Repeat("x", 64)
		for _, part := range Parts(p.Key, "session", "run", ProgressID("answer", version), prefix+"old suffix", render, nil) {
			if err := p.Publish(t.Context(), part); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			if err := p.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", prefix, render, base.Receipt.Attachments), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(parts) != 2 || !parts[0].reused || parts[0].Receipt.Parts != 2 {
				t.Fatal("lost original progress", version)
			}
			for _, part := range parts {
				if err := p.Publish(t.Context(), part); err != nil {
					t.Fatal(err)
				}
			}
		}
		if mm.calls != 3 || mm.posts[2].Message != "" || len(mm.posts[2].FileIDs) != 1 {
			t.Fatal("missing files", version)
		}
	}
}

func TestVisiblePrefixAfterWhitespaceAndInvalidProgressBounds(t *testing.T) {
	for _, version := range []int{5, 6} {
		p, mm, _ := setup()
		render := conversation.Render{Version: version, MaxChars: 64, Commentary: true}
		text := strings.Repeat(" ", 64) + "result"
		progress := Parts(p.Key, "session", "run", ProgressID("answer", version), text, render, nil)
		if err := p.Publish(t.Context(), progress[1]); err != nil {
			t.Fatal(err)
		}
		mm.posts[0].Message = "edited"
		if err := p.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", text, render, nil), nil)
		if err != nil || !parts[1].reused {
			t.Fatal("visible text repeated", version, err)
		}
		invalid := progress[1].Receipt
		invalid.Parts = 1
		mm.posts[0].Props[Property], _ = json.Marshal(invalid)
		_, err = p.ReuseProgress(Parts(p.Key, "session", "run", "answer", "changed", render, nil), nil)
		if !errors.Is(err, ErrConflict) {
			t.Fatal("invalid progress hidden by changed text", version, err)
		}
	}
}

func TestChangedSuffixAfterVisibleProgress(t *testing.T) {
	for _, version := range []int{5, 6} {
		p, mm, base := setup()
		render := conversation.Render{Version: version, MaxChars: 64, Commentary: true}
		prefix := strings.Repeat(" ", 64) + strings.Repeat("x", 64)
		progress := Parts(p.Key, "session", "run", ProgressID("answer", version), prefix+"old", render, nil)
		for _, part := range progress[1:] {
			if err := p.Publish(t.Context(), part); err != nil {
				t.Fatal(err)
			}
		}
		mm.posts[0].Message = "edited"
		mm.posts[0].CreateAt = 100
		mm.posts[1].CreateAt = 110
		for range 2 {
			if err := p.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", prefix+"new", render, base.Receipt.Attachments), new(time.UnixMilli(120)))
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range parts {
				if strings.TrimSpace(part.Text) == "" && len(part.Receipt.Attachments) == 0 {
					continue
				}
				part.AllowTextEdits = true
				if err := p.Publish(t.Context(), part); err != nil {
					t.Fatal(err)
				}
			}
		}
		if mm.calls != 4 || mm.posts[0].Message != "edited" || mm.posts[2].Message != "new" || len(mm.posts[3].FileIDs) != 1 {
			t.Fatal("wrong publication order", version, mm.posts)
		}
	}
}

func TestAmbiguousLegacyMismatchRemainsConflict(t *testing.T) {
	p, mm, _ := setup()
	render := conversation.Render{Version: 5, MaxChars: 64, Commentary: true}
	if err := p.Publish(t.Context(), Parts(p.Key, "session", "run", "answer", "old", render, nil)[0]); err != nil {
		t.Fatal(err)
	}
	parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", "new", render, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(t.Context(), parts[0]); !errors.Is(err, ErrConflict) || mm.calls != 1 {
		t.Fatal("ambiguous receipt bypassed", err)
	}
}

func TestLegacyBlankChunksAndFileOnlyPromotion(t *testing.T) {
	for _, suffix := range []string{"", "result"} {
		p, mm, base := setup()
		render := conversation.Render{Version: 5, MaxChars: 64, Commentary: true}
		for _, part := range Parts(p.Key, "session", "run", "answer", strings.Repeat("x", 64)+suffix, render, nil) {
			part.Receipt.LegacyProgress = true
			if err := p.Publish(t.Context(), part); err != nil {
				t.Fatal(err)
			}
		}
		text := ""
		if suffix != "" {
			text = strings.Repeat(" ", 64) + suffix
			mm.posts[1].Message = "edited"
		}
		before := mm.calls
		for range 2 {
			p = &Publisher{MM: mm, Key: p.Key, BotID: p.BotID}
			if err := p.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", text, render, base.Receipt.Attachments), nil)
			if err != nil {
				t.Fatal(err)
			}
			for i := range parts {
				part := &parts[i]
				if strings.TrimSpace(part.Text) == "" && len(part.Receipt.Attachments) == 0 {
					continue
				}
				part.AllowTextEdits = true
				if err := p.Publish(t.Context(), *part); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.RecordAnswer(parts); err != nil {
				t.Fatal(err)
			}
			mm.posts[before].CreateAt = 300
			if err := p.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.Equal(time.UnixMilli(300)) || mm.calls != before+1 {
				t.Fatal("missing or duplicate file delivery", suffix, at, err, mm.calls)
			}
		}
	}
}

func TestSeparateFileRepairKeepsIdentityWithoutParents(t *testing.T) {
	p, mm, base := setup()
	render := conversation.Render{Version: 6, MaxChars: 64, Commentary: true}
	file := base.Receipt.Attachments[0]
	extra := Parts(p.Key, "session", "run", "answer_files:answer", "", render, base.Receipt.Attachments)[0]
	repair := repairPart(extra, file)
	if err := p.Publish(t.Context(), repair); err != nil {
		t.Fatal(err)
	}
	mm.posts[0].CreateAt = 100
	p = &Publisher{MM: mm, Key: p.Key, BotID: p.BotID, SkipAttachments: true}
	if err := p.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", "text", render, base.Receipt.Attachments), nil)
	if err != nil || len(parts) != 2 {
		t.Fatal("lost file post identity", err)
	}
	if err := p.RecordAnswer(parts); err != nil {
		t.Fatal(err)
	}
	p.SkipAttachments = false
	if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.Equal(time.UnixMilli(100)) {
		t.Fatal("lost repair", at, err)
	}
}

func TestProgressSuffixPublishedBeforePrefix(t *testing.T) {
	for _, version := range []int{5, 6} {
		p, mm, base := setup()
		render := conversation.Render{Version: version, MaxChars: 64, Commentary: true}
		text := strings.Repeat("x", 64) + "suffix"
		progress := Parts(p.Key, "session", "run", ProgressID("answer", version), text, render, nil)
		for _, i := range []int{1, 0} {
			if err := p.Publish(t.Context(), progress[i]); err != nil {
				t.Fatal(err)
			}
		}
		mm.posts[0].CreateAt = 100
		mm.posts[1].CreateAt = 200
		for range 2 {
			if err := p.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", text, render, base.Receipt.Attachments), nil)
			if err != nil || len(parts) != 3 || !parts[0].reused || parts[1].reused {
				t.Fatal(version, err, parts)
			}
			for _, part := range parts {
				if err := p.Publish(t.Context(), part); err != nil {
					t.Fatal(err)
				}
			}
			if mm.calls != 4 || mm.posts[1].Message+mm.posts[2].Message != text || len(mm.posts[3].FileIDs) != 1 {
				t.Fatal("unexpected order", version, mm.calls)
			}
		}
	}
}

func TestLegacyReplacementRepairSurvivesDeletionOfBothParents(t *testing.T) {
	p, mm, base := setup()
	render := conversation.Render{Version: 5, MaxChars: 64, Commentary: true}
	replacement := Parts(p.Key, "session", "run", "answer:answer", "", render, base.Receipt.Attachments)[0]
	replacement.Receipt.LegacyAnswer = true
	if err := p.Publish(t.Context(), repairPart(replacement, base.Receipt.Attachments[0])); err != nil {
		t.Fatal(err)
	}
	mm.posts[0].CreateAt = 100
	p = &Publisher{MM: mm, Key: p.Key, BotID: p.BotID, SkipAttachments: true}
	if err := p.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	parts, err := p.ReuseProgress(Parts(p.Key, "session", "run", "answer", "", render, base.Receipt.Attachments), nil)
	if err != nil || len(parts) != 1 || parts[0].Receipt.MessageID != "answer:answer" {
		t.Fatal(err, parts)
	}
	if err := p.RecordAnswer(parts); err != nil {
		t.Fatal(err)
	}
	p.SkipAttachments = false
	if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.Equal(time.UnixMilli(100)) {
		t.Fatal("lost replacement repair", at, err)
	}
}
