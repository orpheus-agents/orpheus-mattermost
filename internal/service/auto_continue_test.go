package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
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
				UserID: mm.posts[0].UserID, Message: "One more thing", CreateAt: cutoff.Add(time.Millisecond).UnixMilli()}
			old := reply
			old.ID = "oooooooooooooooooooooooooo"
			old.CreateAt = cutoff.Add(-time.Hour).UnixMilli()
			old.EditAt = reply.CreateAt + 1
			addressedElsewhere := reply
			addressedElsewhere.ID = "dddddddddddddddddddddddddd"
			addressedElsewhere.Message = "@123support, check the draft"
			mm.posts = append(mm.posts, old, addressedElsewhere, reply)
			r := discoveryRuntime(t, api)
			e = &Engine{Config: e.Config, MM: mm, API: api, Bot: e.Bot, SourceID: e.SourceID}
			r.Engine = e
			r.cfg = e.Config
			r.channels[key.Channel] = ch
			r.Engine.MM = &channelReplaySource{MM: mm, channels: []mattermost.Channel{ch},
				replay: func(context.Context, string, time.Time) ([]mattermost.Post, error) {
					return []mattermost.Post{old, addressedElsewhere, reply}, nil
				}}
			if transport == "websocket" {
				r.event(mattermost.Event{Post: old})
				if r.jobs[key] != nil {
					t.Fatal("old reply entered the live queue")
				}
				r.event(mattermost.Event{Post: addressedElsewhere})
				if r.jobs[key] != nil {
					t.Fatal("reply addressed to another user entered the live queue")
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
	externalBot      string
	externalError    error
	mentionRecipient string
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

func (s *threadAuthorSource) MentionRecipientExists(_ context.Context, _ mattermost.Channel, _ mattermost.User, handles []string) (bool, error) {
	return slices.Contains(handles, s.mentionRecipient), nil
}

func TestAutoContinueAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, channel, responseKind                          string
		reply, mentionRecipient                              string
		disabled, secondAtRoot, externalRoot, fileOnly, want bool
	}{
		{name: "progress only", responseKind: "progress"},
		{name: "public", want: true},
		{name: "addressed to a shared-channel user", reply: "@orpheus:remote continue", mentionRecipient: "orpheus:remote"},
		{name: "unclaimed remote handle", reply: "@orpheus:remote continue", want: true},
		{name: "file only", fileOnly: true, want: true},
		{name: "second human predates answer", secondAtRoot: true},
		{name: "external bot root", externalRoot: true, want: true},
		{name: "opt out", disabled: true},
		{name: "private", channel: "P"},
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
			e.MM = &threadAuthorSource{fakeSource: mm, externalBot: bot, mentionRecipient: tc.mentionRecipient}
			if tc.externalRoot {
				mm.posts[0].UserID = bot
				w.TriggerBotIDs = []string{bot}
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
			if tc.reply != "" {
				reply.Message = tc.reply
			}
			if tc.secondAtRoot {
				reply.UserID = "dddddddddddddddddddddddddd"
			}
			if tc.fileOnly {
				reply.Message = ""
				reply.FileIDs = []string{"ffffffffffffffffffffffffff"}
			}
			webhook := reply
			webhook.ID, webhook.UserID = "wwwwwwwwwwwwwwwwwwwwwwwwww", "xxxxxxxxxxxxxxxxxxxxxxxxxx"
			webhook.Props = map[string]json.RawMessage{"from_webhook": json.RawMessage("true")}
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
			if tc.secondAtRoot {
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

func TestOpeningMentionConsidersRecipientsInPostChannel(t *testing.T) {
	for _, tc := range []struct {
		name      string
		userMatch bool
		member    bool
		group     bool
		permits   bool
		second    bool
		wantRun   bool
	}{
		{name: "competing user in the channel", userMatch: true, member: true},
		{name: "competing user outside the channel", userMatch: true, wantRun: true},
		{name: "author can mention group", group: true, permits: true},
		{name: "author cannot mention group", group: true, wantRun: true},
		{name: "same handle checked separately for different authors", group: true, permits: true, second: true, wantRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, api, mm, _, key := fixture(t)
			w := e.Config.Workflows[0]
			channel := mattermost.Channel{ID: key.Channel, Type: "O"}
			firstAuthor := mm.posts[0].UserID
			mm.posts[0].Message = "@orpheus. check"
			wantAnchor := key.Root
			if tc.second {
				wantAnchor = "ssssssssssssssssssssssssss"
				mm.posts = append(mm.posts, mattermost.Post{ID: wantAnchor, RootID: key.Root, ChannelID: key.Channel,
					UserID: "uuuuuuuuuuuuuuuuuuuuuuuuuu", CreateAt: 2000, Message: "@orpheus. check"})
			}
			mm.recipientClient = mattermost.New("http://mattermost", "", time.Second)
			mm.recipientClient.HTTP.Transport = recipientTransport(func(req *http.Request) (*http.Response, error) {
				body := "[]"
				memberPath := "/api/v4/channels/" + key.Channel + "/members/"
				switch req.URL.Path {
				case "/api/v4/users/usernames":
					if tc.userMatch {
						body = `[{"id":"recipient","username":"orpheus."}]`
					}
				case memberPath + "ids":
					if tc.member {
						body = `[{"user_id":"recipient"}]`
					}
				case "/api/v4/groups":
					if tc.group {
						body = `[{"name":"orpheus.","source":"custom","allow_reference":true}]`
					}
				case memberPath + firstAuthor:
					body = `{"roles":"limited"}`
					if tc.permits {
						body = `{"roles":"group_mentioner"}`
					}
				case memberPath + "uuuuuuuuuuuuuuuuuuuuuuuuuu":
					body = `{"roles":"limited"}`
				case "/api/v4/roles/names":
					var roles []string
					if err := json.NewDecoder(req.Body).Decode(&roles); err != nil {
						return nil, err
					}
					if slices.Contains(roles, "group_mentioner") {
						body = `[{"permissions":["use_group_mentions"]}]`
					}
				default:
					t.Errorf("unexpected endpoint %s", req.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			if err := e.Thread(t.Context(), w, key, channel, true); err != nil {
				t.Fatal(err)
			}
			if !tc.wantRun && len(api.submitted) != 0 || tc.wantRun &&
				(len(api.submitted) != 1 || api.submitted[0].Envelope.Anchor != wantAnchor) {
				t.Fatalf("unexpected runs for %s: %v", tc.name, api.submitted)
			}
		})
	}
}
