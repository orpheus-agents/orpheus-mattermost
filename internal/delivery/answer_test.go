package delivery

import (
	"encoding/json"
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
	snapshot := conversation.Snapshot{Sessions: []conversation.Session{{
		ID: "session", Runs: []conversation.Run{{ID: "run", Status: "completed"}},
	}}}
	part := Parts(key, "session", "run", "attachments_only", "",
		conversation.Render{Version: 1, MaxChars: 64},
		[]attachments.Artifact{{FileID: "file", ArtifactID: "artifact"}})[0]
	post := func(id string, at int64, text string, r Receipt, files ...string) mattermost.Post {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return mattermost.Post{ID: id, CreateAt: at, UserID: p.BotID, RootID: key.Root, ChannelID: key.Channel,
			Message: text, FileIDs: files, Props: map[string]json.RawMessage{Property: raw}}
	}
	p.Posts = []mattermost.Post{post("empty", 100, "", part.Receipt)}
	if at, err := p.FirstAnswerAt(t.Context(), snapshot); err != nil || !at.IsZero() {
		t.Fatalf("empty delivery must not open the thread: %v %v", at, err)
	}
	repair := part.Receipt
	repair.MessageID = "attachment_repair:attachments_only:artifact"
	p.Posts = append(p.Posts, post("repair", 200, "Attachment for the answer.", repair, "file"))
	if at, err := p.FirstAnswerAt(t.Context(), snapshot); err != nil || !at.IsZero() {
		t.Fatalf("failed repair must not open the thread: %v %v", at, err)
	}
	mm.files["file"] = mattermost.FileInfo{ID: "file", PostID: "repair"}
	if at, err := p.FirstAnswerAt(t.Context(), snapshot); err != nil || !at.Equal(time.UnixMilli(200)) {
		t.Fatalf("successful repair must open the thread at its own timestamp: %v %v", at, err)
	}
}
