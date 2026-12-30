package service

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/attachments"
	"github.com/orpheus-agents/orpheus-mattermost/internal/conversation"
	"github.com/orpheus-agents/orpheus-mattermost/internal/delivery"
	"github.com/orpheus-agents/orpheus-mattermost/internal/mattermost"
)

func TestProgressBecomesAnswer(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		version                   int
		changed, noFiles, missing bool
	}{
		{name: "legacy", version: 5},
		{name: "current", version: 6},
		{name: "changed", version: 6, changed: true},
		{name: "text only", version: 6, noFiles: true},
		{name: "expired", version: 6, missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, api, mm, _, key := fixture(t)
			w := e.Config.Workflows[0]
			ch := mattermost.Channel{ID: key.Channel, Type: "O"}
			pass := func() {
				t.Helper()
				if err := e.Thread(t.Context(), w, key, ch, true); err != nil {
					t.Fatal(err)
				}
				if e.deliveryConflicts.Load() != 0 {
					t.Fatal("unexpected conflict")
				}
			}
			pass()
			s := &api.snapshot.Sessions[0]
			r := &s.Runs[0]
			env := api.submitted[0].Envelope
			env.Render.Version = tc.version
			s.Messages[0].Metadata = testMetadata(env)
			s.Messages = append(s.Messages, conversation.Message{ID: "same", RunID: r.ID, Role: "assistant", Kind: "progress", Position: 1, Text: "result"})
			pass()
			if mm.calls != 1 {
				t.Fatal("missing progress")
			}
			mm.posts[1].Message = "human edit"
			mm.posts[1].EditAt = 3000
			s.Messages[1].Kind = "answer"
			if tc.changed {
				s.Messages[1].Text = "new answer"
			}
			r.Status, r.AgentStatus, r.FinalMessageID = "completed", "completed", "same"
			file := attachments.Artifact{FileID: "ffffffffffffffffffffffffff", Name: "report.txt", Path: "snapshot/report.txt", SHA256: attachments.Hash([]byte("result")), Size: 6}
			file.ArtifactID = attachments.ObjectHash([]string{r.ID, file.Name, file.SHA256})
			out := attachments.Output{Schema: 1, SourceID: key.Source, BotID: mm.bot, ChannelID: key.Channel, SessionID: s.ID, RunID: r.ID, Stage: "ready", Files: []attachments.Artifact{file}}
			if tc.noFiles {
				out.Files = []attachments.Artifact{}
			}
			raw, _ := json.Marshal(out)
			r.Hooks = []conversation.Hook{{Name: "after_run", Status: "completed", Completeness: "complete", Output: string(raw)}}
			source := outputSource{fakeSource: mm, file: mattermost.FileInfo{ID: file.FileID, Name: file.Name, Size: file.Size}}
			if tc.missing {
				source.file = mattermost.FileInfo{}
			}
			mm.posts = append(mm.posts, mattermost.Post{ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel, UserID: mm.posts[0].UserID, Message: "@orpheus follow up", CreateAt: 4000})
			for range 2 {
				e = &Engine{Config: e.Config, MM: source, API: api, Bot: e.Bot}
				pass()
			}
			if len(api.submitted) != 2 || mm.posts[1].Message != "human edit" {
				t.Fatal("lost edit or wrong admission count")
			}
			if tc.noFiles {
				if mm.calls != 1 {
					t.Fatal("duplicated text")
				}
				return
			}
			if mm.calls != 2 {
				t.Fatal("expected exactly one follow-up post", mm.calls)
			}
			post := mm.posts[3]
			if tc.missing {
				if post.Message != "Could not deliver the result attachments." {
					t.Fatal("missing notice")
				}
				return
			}
			if len(post.FileIDs) != 1 || post.FileIDs[0] != file.FileID || tc.changed && post.Message != "new answer" || !tc.changed && post.Message != "" {
				t.Fatal("wrong file delivery", post)
			}
		})
	}
}

func TestOutputConflictDoesNotBlockThread(t *testing.T) {
	e, api, mm, _, key := fixture(t)
	var logs strings.Builder
	e.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	w := e.Config.Workflows[0]
	pass := func() {
		t.Helper()
		if err := e.Thread(t.Context(), w, key, mattermost.Channel{Type: "O"}, true); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	s := &api.snapshot.Sessions[0]
	r := &s.Runs[0]
	r.Status, r.FinalMessageID = "completed", "final"
	s.Messages = append(s.Messages, conversation.Message{ID: "first", RunID: r.ID, Role: "assistant", Kind: "answer", Text: "first", Position: 1})
	pass()
	var receipt delivery.Receipt
	if err := json.Unmarshal(mm.posts[1].Props[delivery.Property], &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.Hash = "bad"
	mm.posts[1].Props[delivery.Property], _ = json.Marshal(receipt)
	s.Messages = append(s.Messages, conversation.Message{ID: "final", RunID: r.ID, Role: "assistant", Kind: "answer", Text: "last", Position: 2})
	mm.posts = append(mm.posts, mattermost.Post{ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel, UserID: mm.posts[0].UserID, Message: "@orpheus next", CreateAt: 4000})
	pass()
	pass()
	if mm.calls != 2 || mm.posts[3].Message != "last" || len(api.submitted) != 2 {
		t.Fatal("conflict blocked or duplicated work")
	}
	if strings.Count(logs.String(), "receipt mismatch") != 2 || strings.Contains(logs.String(), "@orpheus") {
		t.Fatal("wrong conflict diagnostic")
	}
	rec := httptest.NewRecorder()
	metricsHandler([]metricSource{{runtime: &Runtime{Engine: e}}}, false).ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "orpheus_mattermost_delivery_conflicts_total 2\n") {
		t.Fatal("wrong conflict count")
	}
}

func TestDuplicateProgressReceiptSkipsAnswer(t *testing.T) {
	for _, version := range []int{5, 6} {
		e, api, mm, _, key := fixture(t)
		w := e.Config.Workflows[0]
		pass := func() {
			t.Helper()
			if err := e.Thread(t.Context(), w, key, mattermost.Channel{Type: "O"}, true); err != nil {
				t.Fatal(err)
			}
		}
		pass()
		s := &api.snapshot.Sessions[0]
		r := &s.Runs[0]
		env := api.submitted[0].Envelope
		env.Render.Version = version
		s.Messages[0].Metadata = testMetadata(env)
		s.Messages = append(s.Messages, conversation.Message{ID: "same", RunID: r.ID, Role: "assistant", Kind: "progress", Position: 1, Text: "result"})
		pass()
		duplicate := mm.posts[1]
		duplicate.ID = "dddddddddddddddddddddddddd"
		mm.posts = append(mm.posts, duplicate)
		r.Status, r.FinalMessageID = "completed", "same"
		s.Messages[1].Kind = "answer"
		mm.posts = append(mm.posts, mattermost.Post{ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel, UserID: mm.posts[0].UserID, Message: "implicit", CreateAt: mm.posts[1].CreateAt + 1})
		pass()
		if e.deliveryConflicts.Load() != 1 || mm.calls != 1 || len(api.submitted) != 1 {
			t.Fatal("duplicate receipts bypassed conflict handling")
		}
	}
}

func TestImplicitContinuationAfterPromotion(t *testing.T) {
	for _, version := range []int{5, 6} {
		e, api, mm, _, key := fixture(t)
		w := e.Config.Workflows[0]
		pass := func() {
			t.Helper()
			if err := e.Thread(t.Context(), w, key, mattermost.Channel{Type: "O"}, true); err != nil {
				t.Fatal(err)
			}
		}
		pass()
		s := &api.snapshot.Sessions[0]
		r := &s.Runs[0]
		env := api.submitted[0].Envelope
		env.Render.Version = version
		env.Render.MaxChars = 64
		s.Messages[0].Metadata = testMetadata(env)
		s.Messages = append(s.Messages, conversation.Message{ID: "same", RunID: r.ID, Role: "assistant", Kind: "progress", Position: 1, Text: strings.Repeat("x", 64)})
		pass()
		at := e.Config.AutoContinueFrom.Add(time.Minute)
		mm.posts[1].CreateAt = at.UnixMilli()
		mm.posts[1].Message = "edited prefix"
		reply := mattermost.Post{ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel, UserID: mm.posts[0].UserID, Message: "more", CreateAt: at.Add(time.Second).UnixMilli()}
		mm.posts = append(mm.posts, reply)
		pass()
		s.Messages[1].Kind = "answer"
		s.Messages[1].Text += "suffix"
		r.Status, r.FinalMessageID, r.FinishedAt = "completed", "same", new(at.Add(2*time.Second))
		reply.ID = "oooooooooooooooooooooooooo"
		reply.CreateAt = at.Add(3 * time.Second).UnixMilli()
		mm.posts = append(mm.posts, reply)
		for range 2 {
			e = &Engine{Config: e.Config, MM: mm, API: api, Bot: e.Bot}
			pass()
		}
		if len(api.submitted) != 1 {
			t.Fatal("pre-answer reply admitted", version)
		}
		reply.ID = "nnnnnnnnnnnnnnnnnnnnnnnnnn"
		if mm.calls != 2 || mm.posts[1].Message != "edited prefix" || mm.posts[4].Message != "suffix" {
			t.Fatal("wrong prefix replay", version)
		}
		reply.CreateAt = mm.posts[4].CreateAt + 1
		mm.posts = append(mm.posts, reply)
		pass()
		if len(api.submitted) != 2 || !slices.Equal(api.submitted[1].Envelope.TriggerIDs, []string{reply.ID}) {
			t.Fatal("wrong implicit follow-up", version)
		}
	}
}

func TestLateLegacyProgressDoesNotOpenImplicitContinuation(t *testing.T) {
	e, api, mm, _, key := fixture(t)
	w := e.Config.Workflows[0]
	pass := func() {
		t.Helper()
		if err := e.Thread(t.Context(), w, key, mattermost.Channel{Type: "O"}, true); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	s := &api.snapshot.Sessions[0]
	r := &s.Runs[0]
	env := api.submitted[0].Envelope
	env.Render.Version = 5
	s.Messages[0].Metadata = testMetadata(env)
	s.Messages = append(s.Messages, conversation.Message{ID: "same", RunID: r.ID, Role: "assistant", Kind: "progress", Position: 1, Text: "result"})
	pass()
	s.Messages[1].Kind = "answer"
	r.Status, r.FinalMessageID, r.FinishedAt = "completed", "same", new(time.UnixMilli(mm.posts[1].CreateAt-1000))
	mm.posts = append(mm.posts, mattermost.Post{ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel, UserID: mm.posts[0].UserID, Message: "implicit", CreateAt: mm.posts[1].CreateAt + 1})
	for range 2 {
		e = &Engine{Config: e.Config, MM: mm, API: api, Bot: e.Bot}
		pass()
		if e.deliveryConflicts.Load() != 0 || mm.calls != 1 || len(api.submitted) != 1 {
			t.Fatal("late progress treated as an answer")
		}
	}
}

func TestFallbackReplayPreservesImplicitAdmission(t *testing.T) {
	for _, fileOnly := range []bool{false, true} {
		e, api, mm, _, key := fixture(t)
		w := e.Config.Workflows[0]
		pass := func() {
			t.Helper()
			if err := e.Thread(t.Context(), w, key, mattermost.Channel{Type: "O"}, true); err != nil {
				t.Fatal(err)
			}
		}
		pass()
		s := &api.snapshot.Sessions[0]
		r := &s.Runs[0]
		env := api.submitted[0].Envelope
		r.Status, r.AgentStatus, r.FinalMessageID = "completed", "completed", "final"
		text := "available"
		if fileOnly {
			text = ""
		}
		s.Messages = append(s.Messages, conversation.Message{ID: "final", RunID: r.ID, Role: "assistant", Kind: "answer", Position: 1, Text: text})
		var files []attachments.Artifact
		for _, id := range []string{"ffffffffffffffffffffffffff", "gggggggggggggggggggggggggg"} {
			name := id + ".txt"
			file := attachments.Artifact{FileID: id, Name: name, Path: "snapshot/" + name, SHA256: attachments.Hash([]byte("result")), Size: 6}
			file.ArtifactID = attachments.ObjectHash([]string{r.ID, name, file.SHA256})
			files = append(files, file)
		}
		out := attachments.Output{Schema: 1, SourceID: key.Source, BotID: mm.bot, ChannelID: key.Channel, SessionID: s.ID, RunID: r.ID, Stage: "ready", Files: files}
		raw, _ := json.Marshal(out)
		r.Hooks = []conversation.Hook{{Name: "after_run", Status: "completed", Completeness: "complete", Output: string(raw)}}
		// The text fallback kept no uploads. The file-only fallback kept one.
		part := delivery.Parts(key, s.ID, r.ID, "final", text, env.Render, nil)[0]
		if fileOnly {
			part.Receipt.Attachments = files
		}
		raw, _ = json.Marshal(part.Receipt)
		at := e.Config.AutoContinueFrom.Add(time.Minute).UnixMilli()
		post := mattermost.Post{ID: "pppppppppppppppppppppppppp", UserID: mm.bot, ChannelID: key.Channel, RootID: key.Root, Message: text, CreateAt: at, Props: map[string]json.RawMessage{delivery.Property: raw}}
		if fileOnly {
			post.FileIDs = []string{files[0].FileID}
		}
		mm.posts = append(mm.posts, post)
		notice := delivery.Parts(key, s.ID, r.ID, "attachments_failed", "Could not deliver the result attachments.", env.Render, nil)[0]
		raw, _ = json.Marshal(notice.Receipt)
		for _, id := range []string{"nnnnnnnnnnnnnnnnnnnnnnnnnn", "oooooooooooooooooooooooooo"} {
			mm.posts = append(mm.posts, mattermost.Post{ID: id, UserID: mm.bot, ChannelID: key.Channel, RootID: key.Root, Message: notice.Text, CreateAt: at + 1, Props: map[string]json.RawMessage{delivery.Property: raw}})
		}
		mm.posts = append(mm.posts, mattermost.Post{ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel, UserID: mm.posts[0].UserID, Message: "implicit", CreateAt: at + 2})
		for range 2 {
			e = &Engine{Config: e.Config, MM: outputSource{fakeSource: mm, file: mattermost.FileInfo{ID: files[0].FileID}}, API: api, Bot: e.Bot}
			pass()
			if len(api.submitted) != 2 || mm.calls != 0 || e.deliveryConflicts.Load() != 1 {
				t.Fatal("wrong fallback replay", fileOnly, len(api.submitted), mm.calls, e.deliveryConflicts.Load())
			}
		}
	}
}
