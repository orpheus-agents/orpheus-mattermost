package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/conversation"
	"github.com/orpheus-agents/orpheus-mattermost/internal/mattermost"
)

func TestAutoContinueThroughWebSocketAndReplay(t *testing.T) {
	for _, transport := range []string{"websocket", "REST"} {
		t.Run(transport, func(t *testing.T) {
			e, api, mm, _, key := fixture(t)
			e.SourceID = key.Source
			api.API = &runtimeAPI{}
			w := e.Config.Workflows[0]
			ch := mattermost.Channel{ID: key.Channel, Type: "O"}
			reconcile := func() {
				t.Helper()
				if err := e.Thread(t.Context(), w, key, ch, true); err != nil {
					t.Fatal(err)
				}
			}
			reconcile()
			session := &api.snapshot.Sessions[0]
			run := &session.Runs[0]
			run.Status, run.FinalMessageID = "completed", "answer"
			session.Messages = append(session.Messages, conversation.Message{
				ID: run.FinalMessageID, RunID: run.ID, Role: "assistant", Kind: "answer", Text: "Done", Position: 1,
			})
			reconcile()
			// Simulate an installation with historical posts before its rollout.
			cutoff := e.Config.AutoContinueFrom
			mm.posts[1].CreateAt = cutoff.Add(-2 * time.Hour).UnixMilli()
			reply := mattermost.Post{ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel,
				UserID: mm.posts[0].UserID, CreateAt: cutoff.Add(time.Millisecond).UnixMilli(),
				Props: map[string]json.RawMessage{"attachments": json.RawMessage(`[{"title":"One more thing"}]`)}}
			old := reply
			old.ID = "oooooooooooooooooooooooooo"
			old.CreateAt = cutoff.Add(-time.Hour).UnixMilli()
			old.EditAt = reply.CreateAt + 1
			mm.posts = append(mm.posts, old, reply)
			r := discoveryRuntime(t, api)
			e = &Engine{Config: e.Config, MM: mm, API: api, Bot: e.Bot, SourceID: e.SourceID}
			r.Engine = e
			r.cfg = e.Config
			r.channels[key.Channel] = ch
			r.Engine.MM = &channelReplaySource{MM: mm, channels: []mattermost.Channel{ch},
				replay: func(context.Context, string, time.Time) ([]mattermost.Post, error) {
					return []mattermost.Post{old, reply}, nil
				}}
			if transport == "websocket" {
				r.event(mattermost.Event{Post: old})
				if r.jobs[key] != nil {
					t.Fatal("old reply entered the live queue")
				}
				r.event(mattermost.Event{Post: reply})
			} else {
				r.scan(t.Context(), r.cfg, nil, 0)
			}
			if r.jobs[key] == nil {
				t.Fatal("follow-up did not enter the thread queue")
			}
			reconcile()
			reconcile()
			if len(api.submitted) != 2 || !slices.Equal(api.submitted[1].Envelope.TriggerIDs, []string{reply.ID}) {
				t.Fatalf("expected one follow-up after cutoff, got %+v", api.submitted)
			}
		})
	}
}

type threadAuthorSource struct {
	*fakeSource
	externalBot   string
	externalError error
}

func (s *threadAuthorSource) User(ctx context.Context, id string) (mattermost.User, error) {
	if id == s.externalBot {
		if err := s.externalError; err != nil {
			s.externalError = nil
			return mattermost.User{}, err
		}
		return mattermost.User{ID: id, IsBot: true, Username: "external"}, nil
	}
	return s.fakeSource.User(ctx, id)
}

func TestAutoContinueAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, channel, responseKind                                      string
		disabled, alternateHuman, externalRoot, fileOnly, cardOnly, want bool
	}{
		{name: "progress only", responseKind: "progress"},
		{name: "public", want: true},
		{name: "file only", fileOnly: true, want: true},
		{name: "card only", cardOnly: true, want: true},
		{name: "card after progress only", cardOnly: true, responseKind: "progress"},
		{name: "second human predates answer", alternateHuman: true},
		{name: "card from a second human", cardOnly: true, alternateHuman: true},
		{name: "external bot root", externalRoot: true, want: true},
		{name: "opt out", disabled: true},
		{name: "card with opt out", cardOnly: true, disabled: true},
		{name: "private", channel: "P"},
		{name: "card in private channel", cardOnly: true, channel: "P"},
		{name: "card in group channel", cardOnly: true, channel: "G"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, api, mm, _, key := fixture(t)
			w := e.Config.Workflows[0]
			if tc.disabled {
				w.AutoContinueSingleHumanThreads = new(false)
			}
			ch := mattermost.Channel{ID: key.Channel, Type: "O"}
			if tc.channel != "" {
				ch.Type = tc.channel
			}
			reconcile := func() {
				t.Helper()
				if err := e.Thread(t.Context(), w, key, ch, true); err != nil {
					t.Fatal(err)
				}
			}
			const bot = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
			const webhookAuthor = "xxxxxxxxxxxxxxxxxxxxxxxxxx"
			w.TriggerBotIDs = []string{bot, webhookAuthor}
			e.MM = &threadAuthorSource{fakeSource: mm, externalBot: bot}
			if tc.externalRoot {
				mm.posts[0].UserID = bot
			}
			reconcile()
			s := &api.snapshot.Sessions[0]
			run := &s.Runs[0]
			kind := tc.responseKind
			if kind == "" {
				kind = "answer"
				run.Status, run.FinalMessageID = "completed", "response"
			}
			s.Messages = append(s.Messages, conversation.Message{
				ID: "response", RunID: run.ID, Role: "assistant", Kind: kind, Text: "A response", Position: 1,
			})
			reconcile()
			answer := mm.posts[1]
			e.Config.AutoContinueFrom = time.UnixMilli(answer.CreateAt)
			reply := mattermost.Post{ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel,
				UserID: "hhhhhhhhhhhhhhhhhhhhhhhhhh", Message: "continue", CreateAt: answer.CreateAt + 1}
			if tc.alternateHuman {
				reply.UserID = "dddddddddddddddddddddddddd"
			}
			if tc.fileOnly {
				reply.Message = ""
				reply.FileIDs = []string{"ffffffffffffffffffffffffff"}
			}
			if tc.cardOnly {
				reply.Message = ""
				reply.Props = map[string]json.RawMessage{"attachments": json.RawMessage(`[{"title":"Follow-up card"}]`)}
			}
			webhook := reply
			webhook.ID, webhook.UserID = "wwwwwwwwwwwwwwwwwwwwwwwwww", webhookAuthor
			webhook.Props = map[string]json.RawMessage{"from_webhook": json.RawMessage("true"), "attachments": reply.Props["attachments"]}
			botReply := reply
			botReply.ID, botReply.UserID = "eeeeeeeeeeeeeeeeeeeeeeeeee", bot
			beforeAnswer := reply
			beforeAnswer.ID, beforeAnswer.CreateAt = "oooooooooooooooooooooooooo", answer.CreateAt-1
			mm.posts = append(mm.posts, beforeAnswer, webhook, botReply, reply)
			mattermost.Sort(mm.posts)
			reconcile()
			if tc.want {
				if len(api.submitted) != 2 || !slices.Equal(api.submitted[1].Envelope.TriggerIDs, []string{reply.ID}) {
					t.Fatalf("expected precisely the recent human reply, got %+v", api.submitted)
				}
			} else if len(api.submitted) != 1 {
				t.Fatalf("unexpected follow-up: %+v", api.submitted)
			}
			if tc.alternateHuman {
				reply.ID = "mmmmmmmmmmmmmmmmmmmmmmmmmm"
				reply.CreateAt++
				reply.Message = "@orpheus continue"
				mm.posts = append(mm.posts, reply)
				reconcile()
				if len(api.submitted) != 2 || !slices.Equal(api.submitted[1].Envelope.TriggerIDs, []string{reply.ID}) {
					t.Fatal("explicit address stopped working with two human authors")
				}
			}
		})
	}
}

func TestAutoContinueRetriesHistoricalAuthorLookup(t *testing.T) {
	e, api, mm, _, key := fixture(t)
	w := e.Config.Workflows[0]
	const bot = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	w.TriggerBotIDs = []string{bot}
	mm.posts[0].UserID = bot
	source := &threadAuthorSource{fakeSource: mm, externalBot: bot}
	e.MM = source
	ch := mattermost.Channel{ID: key.Channel, Type: "O"}
	reconcile := func() error { return e.Thread(t.Context(), w, key, ch, true) }
	if err := reconcile(); err != nil {
		t.Fatal(err)
	}
	session := &api.snapshot.Sessions[0]
	run := &session.Runs[0]
	run.Status, run.FinalMessageID = "completed", "answer"
	session.Messages = append(session.Messages, conversation.Message{
		ID: "answer", RunID: run.ID, Role: "assistant", Kind: "answer", Text: "Done", Position: 1,
	})
	if err := reconcile(); err != nil {
		t.Fatal(err)
	}
	answerAt := mm.posts[1].CreateAt
	e.Config.AutoContinueFrom = time.UnixMilli(answerAt)
	mm.posts = append(mm.posts, mattermost.Post{
		ID: "ssssssssssssssssssssssssss", RootID: key.Root, ChannelID: key.Channel,
		UserID: "hhhhhhhhhhhhhhhhhhhhhhhhhh", CreateAt: answerAt + 1, Message: "continue",
	})
	rateLimit := &mattermost.HTTPError{Status: 429, RetryAfter: time.Second}
	source.externalError = rateLimit
	if err := reconcile(); !errors.Is(err, rateLimit) || len(api.submitted) != 1 {
		t.Fatalf("expected reconciliation to retry the historical author lookup, got %v with %d submissions", err, len(api.submitted))
	}
	if err := reconcile(); err != nil || len(api.submitted) != 2 {
		t.Fatalf("expected the reply after the lookup recovered, got %v with %d submissions", err, len(api.submitted))
	}
}
