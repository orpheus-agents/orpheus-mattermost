package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/attachments"
	"github.com/orpheus-agents/orpheus-mattermost/internal/conversation"
	"github.com/orpheus-agents/orpheus-mattermost/internal/mattermost"
)

func TestFirstAnswerAtForMissingAndRepairedAttachment(t *testing.T) {
	key := conversation.Key{Source: "source", Workflow: "workflow", Channel: "channel", Root: "root"}
	mm := &fakeMM{files: map[string]mattermost.FileInfo{}}
	p := Publisher{Key: key, BotID: "bot", MM: mm}
	part := Parts(key, "session", "run", "attachments_only", "",
		conversation.Render{Version: 1, MaxChars: 64},
		[]attachments.Artifact{{FileID: "file", ArtifactID: "artifact"}})[0]
	if err := p.RecordAnswer([]Part{part}); err != nil {
		t.Fatal(err)
	}
	post := func(id string, at int64, text string, r Receipt, files ...string) mattermost.Post {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return mattermost.Post{ID: id, CreateAt: at, UserID: p.BotID, RootID: key.Root, ChannelID: key.Channel,
			Message: text, FileIDs: files, Props: map[string]json.RawMessage{Property: raw}}
	}
	p.Posts = []mattermost.Post{post("empty", 100, "", part.Receipt)}
	if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.IsZero() {
		t.Fatalf("empty delivery must not open the thread: %v %v", at, err)
	}
	repair := repairPart(part, part.Receipt.Attachments[0]).Receipt
	p.Posts = append(p.Posts, post("repair", 200, "Attachment for the answer.", repair, "file"))
	if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.IsZero() {
		t.Fatalf("failed repair must not open the thread: %v %v", at, err)
	}
	mm.files["file"] = mattermost.FileInfo{ID: "file", PostID: "repair"}
	if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.Equal(time.UnixMilli(200)) {
		t.Fatalf("successful repair must open the thread at its own timestamp: %v %v", at, err)
	}
	p = Publisher{Key: key, BotID: "bot", MM: mm, Posts: p.Posts[1:], SkipAttachments: true}
	if err := p.RecordAnswer([]Part{part}); err != nil {
		t.Fatal(err)
	}
	p.SkipAttachments = false
	if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.Equal(time.UnixMilli(200)) {
		t.Fatal("orphaned repair lost", at, err)
	}
	p.SkipAttachments = true
	p.Posts = []mattermost.Post{post("one", 100, "", part.Receipt), post("two", 101, "", part.Receipt)}
	if err := p.RecordAnswer([]Part{part}); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate file-only fallback was not reported", err)
	}

}

func TestPartialUploadKeepsVisibleTextBoundary(t *testing.T) {
	p, mm, part := setup()
	part.Receipt.Attachments = append(part.Receipt.Attachments, attachments.Artifact{ArtifactID: "other", FileID: "other", SHA256: "other"})
	raw, _ := json.Marshal(part.Receipt)
	mm.posts = []mattermost.Post{{ID: "post", UserID: p.BotID, ChannelID: p.Key.Channel, RootID: p.Key.Root, CreateAt: 100, Message: part.Text, FileIDs: []string{"file"}, Props: map[string]json.RawMessage{Property: raw}}}
	mm.files["file"] = mattermost.FileInfo{ID: "file", PostID: "post"}
	for range 2 {
		p = &Publisher{MM: mm, Key: p.Key, BotID: p.BotID}
		if err := p.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := p.Publish(t.Context(), part); !errors.Is(err, ErrUpload) {
			t.Fatal("expected repair failure", err)
		}
		p.SkipAttachments = true
		if err := p.Publish(t.Context(), part); err != nil {
			t.Fatal(err)
		}
		if err := p.RecordAnswer([]Part{part}); err != nil {
			t.Fatal(err)
		}
		p.SkipAttachments = false
		if at, err := p.FirstAnswerAt(t.Context()); err != nil || !at.Equal(time.UnixMilli(100)) {
			t.Fatal("lost visible answer", at, err)
		}
	}
}

func TestFallbackRejectsEmptyFileReceipts(t *testing.T) {
	for _, repair := range []bool{false, true} {
		p, mm, base := setup()
		part := Parts(p.Key, "session", "run", "answer", "", conversation.Render{Version: 6, MaxChars: 64}, base.Receipt.Attachments)[0]
		corrupt := part
		if repair {
			corrupt = repairPart(part, part.Receipt.Attachments[0])
		}
		corrupt.Receipt.Attachments = nil
		raw, _ := json.Marshal(corrupt.Receipt)
		mm.posts = []mattermost.Post{{ID: "post", UserID: p.BotID, ChannelID: p.Key.Channel, RootID: p.Key.Root, Message: corrupt.Text, Props: map[string]json.RawMessage{Property: raw}}}
		p.SkipAttachments = true
		if err := p.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := p.RecordAnswer([]Part{part}); !errors.Is(err, ErrConflict) {
			t.Fatal("empty receipt accepted", repair, err)
		}
	}
}

type unavailableFiles struct{ *fakeMM }

func (unavailableFiles) File(context.Context, string) (mattermost.FileInfo, error) {
	return mattermost.FileInfo{}, &mattermost.HTTPError{Status: 503}
}

func TestFirstAnswerStopsBeforeLaterUnavailableFile(t *testing.T) {
	p, mm, base := setup()
	render := conversation.Render{Version: 6, MaxChars: 64}
	file := Parts(p.Key, "session", "run", "files", "", render, base.Receipt.Attachments)[0]
	text := Parts(p.Key, "session", "run", "text", "answer", render, nil)[0]
	for _, part := range []Part{file, text} {
		if err := p.Publish(t.Context(), part); err != nil {
			t.Fatal(err)
		}
		if err := p.RecordAnswer([]Part{part}); err != nil {
			t.Fatal(err)
		}
	}
	p.MM = unavailableFiles{mm}
	mm.posts[1].CreateAt = 100
	for _, ms := range []int64{200, 100, 50} {
		mm.posts[0].CreateAt = ms
		if err := p.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		at, err := p.FirstAnswerAt(t.Context())
		if ms < 100 {
			if mattermost.Status(err) != 503 {
				t.Fatal("earlier error ignored", err)
			}
		} else if err != nil || !at.Equal(time.UnixMilli(100)) {
			t.Fatal(at, err)
		}
	}
}
