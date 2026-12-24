package orpheus

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/orpheus-agents/orpheus-mattermost/internal/attachments"
	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
	"github.com/orpheus-agents/orpheus-mattermost/internal/conversation"
	api "github.com/orpheus-agents/orpheus/client"
)

func TestPaginationBeyond200Items(t *testing.T) {
	for _, kind := range []string{"sessions", "discovery", "active", "runs", "history"} {
		t.Run(kind, func(t *testing.T) {
			sid, rid := uuid.NewString(), uuid.NewString()
			to := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
			from := to.Add(-7 * 24 * time.Hour)
			pages := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				pages++
				if kind == "sessions" || kind == "discovery" || kind == "active" {
					if !slices.Equal(r.URL.Query()["exclude"], []string{"configuration.agent.instructions,configuration.hooks,final_message"}) {
						t.Error("unexpected session exclusions", r.URL.RawQuery)
					}
				} else if r.URL.Query().Has("exclude") {
					t.Error("unexpected exclusion on run or history page", r.URL.RawQuery)
				}
				offset := 0
				if cursor := r.URL.Query().Get("cursor"); cursor != "" {
					var err error
					offset, err = strconv.Atoi(cursor)
					if err != nil {
						t.Error(err)
					}
				}
				if r.URL.Query().Get("limit") != "200" || offset != (pages-1)*200 {
					t.Error("unexpected pagination", r.URL.RawQuery)
				}
				if kind == "discovery" || kind == "active" {
					q := r.URL.Query()
					if q.Get("namespace") != "mattermost/assistant" || q.Get("last_run_created_from") != from.Format(time.RFC3339Nano) || q.Get("last_run_created_to") != to.Format(time.RFC3339Nano) || q.Has("external_key") || (kind == "active" && q.Get("activity") != "active") || (kind == "discovery" && q.Has("activity")) {
						t.Error("discovery window or namespace changed between pages", r.URL.RawQuery)
					}
				}
				items := []any{}
				for i := offset; i < min(offset+200, 405); i++ {
					id := uuid.NewSHA1(uuid.Nil, []byte(strconv.Itoa(i))).String()
					var item any
					switch kind {
					case "sessions", "discovery", "active":
						// Even sessions created years ago can have a run at the inclusive lower bound.
						item = map[string]any{"id": id, "allow_multiple_runs": i%2 == 0, "namespace": "mattermost/assistant", "created_at": time.Unix(1, 0), "last_run_created_at": from, "active_run_id": id, "external_key": "thread-" + id, "configuration": map[string]any{"limits": map[string]int{"max_session_tokens": 100}}}
					case "runs":
						item = map[string]any{"id": id, "session_id": sid, "number": i + 1, "status": "completed"}
					case "history":
						item = map[string]any{"type": "message", "message": map[string]any{"id": id, "run_id": rid, "role": "assistant", "kind": "answer", "text": strconv.Itoa(i), "position": map[string]int{"item_index": i}}}
					}
					items = append(items, item)
				}
				var next *string
				if offset+200 < 405 {
					next = new(strconv.Itoa(offset + 200))
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "next_cursor": next, "event_cursor": "500"})
			}))
			defer server.Close()
			client, err := New(config.Config{Orpheus: config.Endpoint{BaseURL: server.URL}}, "token")
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			switch kind {
			case "sessions":
				items, e := client.Sessions(t.Context(), "mattermost/assistant", "")
				err = e
				for i, item := range items {
					if item.MaxTokens != 100 || item.AllowMultipleRuns != (i%2 == 0) {
						t.Fatal("session limits or run policy changed", i, item.MaxTokens, item.AllowMultipleRuns)
					}
					ids = append(ids, item.ID)
				}
			case "discovery":
				items, e := client.DiscoverSessions(t.Context(), "mattermost/assistant", from, to)
				err = e
				for _, item := range items {
					if !item.CreatedAt.Equal(time.Unix(1, 0)) {
						t.Fatal("session creation time changed", item.CreatedAt)
					}
					ids = append(ids, item.ID)
				}
			case "active":
				items, e := client.ActiveRuns(t.Context(), "mattermost/assistant", from, to)
				err = e
				for _, item := range items {
					if item.RunID != item.SessionID || item.ExternalKey != "thread-"+item.SessionID {
						t.Fatal("active run reference was not preserved", item)
					}
					ids = append(ids, item.SessionID)
				}
			case "runs":
				items, e := client.Runs(t.Context(), sid)
				err = e
				for _, item := range items {
					ids = append(ids, item.ID)
				}
			case "history":
				items, e := client.History(t.Context(), sid)
				err = e
				for _, item := range items {
					ids = append(ids, item.ID)
				}
			}
			if err != nil || len(ids) != 405 || pages != 3 {
				t.Fatalf("items=%d pages=%d err=%v", len(ids), pages, err)
			}
			for i, id := range ids {
				if id != uuid.NewSHA1(uuid.Nil, []byte(strconv.Itoa(i))).String() {
					t.Fatal("item skipped, reordered or duplicated", i)
				}
			}
		})
	}
}

func TestSubmitUsesTypedClientAndStableKey(t *testing.T) {
	var bodies [][]byte
	var keys []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private" {
			t.Error("missing bearer")
		}
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
		}
		bodies = append(bodies, b)
		w.WriteHeader(202)
		_ = json.NewEncoder(w).Encode(map[string]string{"session_id": uuid.NewString(), "run_id": uuid.NewString(), "message_id": uuid.NewString()})
	}))
	defer s.Close()
	t.Setenv("ORPHEUS_BASE_URL", "http://orpheus:8080")
	t.Setenv("WORKFLOWS_DIR", "../../workflows")
	t.Setenv("AUTO_CONTINUE_FROM", "2026-12-01T12:00:00Z")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Orpheus.BaseURL = s.URL
	c, err := New(cfg, "private")
	if err != nil {
		t.Fatal(err)
	}
	env := conversation.Envelope{Schema: 1, Source: "chat", Workflow: "assistant", Channel: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Root: "bbbbbbbbbbbbbbbbbbbbbbbbbb", Anchor: "cccccccccccccccccccccccccc", Kind: "initial", Render: conversation.Render{Version: 1, MaxChars: 64}, TriggerIDs: []string{"cccccccccccccccccccccccccc"}, Request: attachments.Request{Schema: 1, SourceID: "chat"}}
	text := "hello"
	for range 2 {
		if _, err = c.Submit(t.Context(), cfg.Workflows[0], env, []conversation.InputMessage{{Text: text}}, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if keys[0] != keys[1] || string(bodies[0]) != string(bodies[1]) {
		t.Fatal("retry changed request")
	}
	if strings.Contains(string(bodies[0]), "private") {
		t.Fatal("bearer included in request body")
	}
	var body map[string]json.RawMessage
	_ = json.Unmarshal(bodies[0], &body)
	if string(body["services"]) != `["mattermost"]` || body["env_from"] != nil || len(body["input_fingerprint"]) == 0 {
		t.Fatal("unexpected file service, token reference or missing fingerprint")
	}
	var submitted struct {
		Text     string                `json:"text"`
		Metadata conversation.Envelope `json:"metadata"`
	}
	var request struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(bodies[0], &request); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request.Messages[0], &submitted); err != nil {
		t.Fatal(err)
	}
	if submitted.Text != "hello" || submitted.Metadata.Anchor != env.Anchor || strings.Contains(submitted.Text, "orpheus_mattermost_input") {
		t.Fatalf("metadata leaked into model text: %+v", submitted)
	}
	changed := env
	changed.Render.Commentary = !env.Render.Commentary
	if _, err := c.Submit(t.Context(), cfg.Workflows[0], changed, []conversation.InputMessage{{Text: text}}, "", "", ""); err != nil {
		t.Fatal(err)
	}
	var changedBody map[string]json.RawMessage
	if err := json.Unmarshal(bodies[2], &changedBody); err != nil {
		t.Fatal(err)
	}
	if string(changedBody["input_fingerprint"]) == string(body["input_fingerprint"]) {
		t.Fatal("metadata change did not change input fingerprint")
	}
	var session struct {
		Configuration struct {
			Agent struct {
				Instructions string `json:"instructions"`
			} `json:"agent"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(bodies[0], &session); err != nil {
		t.Fatal(err)
	}
	if session.Configuration.Agent.Instructions != cfg.Workflows[0].Instructions {
		t.Fatal("connector changed workflow instructions")
	}
}
func TestSessionPagination(t *testing.T) {
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		if pages == 2 && r.URL.Query().Get("cursor") != "next" {
			t.Error("cursor not propagated")
		}
		var next *string
		if pages == 1 {
			next = new("next")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"id": uuid.NewString(), "namespace": "mattermost/assistant", "created_at": time.Now(), "configuration": map[string]any{"limits": map[string]int{"max_session_tokens": 100}}}}, "next_cursor": next})
	}))
	defer server.Close()
	c, err := New(config.Config{Orpheus: config.Endpoint{BaseURL: server.URL}, HTTPTimeout: config.Duration(time.Second)}, "token")
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := c.Sessions(t.Context(), "mattermost/assistant", "")
	if err != nil || len(sessions) != 2 || pages != 2 {
		t.Fatal(len(sessions), pages, err)
	}
}

func TestSnapshotReadsMessageMetadata(t *testing.T) {
	key := conversation.Key{Source: "chat", Workflow: "assistant", Channel: strings.Repeat("a", 26), Root: strings.Repeat("b", 26)}
	envelope := conversation.Envelope{Schema: 1, Source: key.Source, Workflow: key.Workflow, Channel: key.Channel, Root: key.Root, Anchor: strings.Repeat("c", 26), Kind: "initial", TriggerIDs: []string{strings.Repeat("c", 26)}, Render: conversation.Render{Version: 2, MaxChars: 12000},
		Profile: "alternate", SandboxTemplate: "opencode"}
	sid, rid := uuid.NewString(), uuid.NewString()
	includeMetadata := true
	sessionServices := []map[string]any{{"code": "agent-service", "id": uuid.NewString()}, {"code": "removed", "id": nil}}
	hookServices := []map[string]any{{"code": "chat-files", "id": uuid.NewString()}, {"code": "registry", "id": nil}}
	runWithServices := map[string]any{"id": rid, "session_id": sid, "number": 1, "status": "completed", "services": hookServices, "env_names": []string{}, "env_from": []string{}, "harness_env_names": []string{"HOST"}, "hooks": []any{map[string]any{"name": "after_run", "status": "completed", "env_names": []string{"HOOK_TOKEN"}}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"id": sid, "namespace": key.Namespace(), "external_key": key.External(), "created_at": time.Now(), "configuration": map[string]any{"sandbox": map[string]any{"services": sessionServices, "env_names": []string{}, "env_from": []string{}}, "limits": map[string]int{"max_session_tokens": 1000}}}}})
		case strings.HasSuffix(r.URL.Path, "/runs"):
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{runWithServices}})
		case strings.HasSuffix(r.URL.Path, "/runs/"+rid):
			_ = json.NewEncoder(w).Encode(runWithServices)
		case strings.HasSuffix(r.URL.Path, "/history"):
			message := map[string]any{"id": uuid.NewString(), "run_id": rid, "role": "user", "text": "clean task", "external_key": key.MessageKey(envelope.Anchor)}
			if includeMetadata {
				message["metadata"] = envelope
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"type": "message", "message": message}}, "event_cursor": "1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c, err := New(config.Config{Orpheus: config.Endpoint{BaseURL: server.URL}}, "token")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := c.Snapshot(t.Context(), key)
	if err != nil || len(snapshot.Sessions) != 1 || len(snapshot.Sessions[0].Messages) != 1 {
		t.Fatalf("metadata snapshot missing: %+v %v", snapshot, err)
	}
	detail, err := c.Run(t.Context(), sid, rid)
	if err != nil || len(detail.Hooks) != 1 || detail.Hooks[0].Name != "after_run" {
		t.Fatal(detail, err)
	}
	message := snapshot.Sessions[0].Messages[0]
	decoded, err := conversation.Decode(message.Metadata)
	if err != nil || decoded.Anchor != envelope.Anchor || message.Text != "clean task" || snapshot.Sessions[0].TagTarget != envelope.TagTarget {
		t.Fatalf("bad input snapshot: %+v %v", message, err)
	}
	// Earlier inputs stored only profile_override. Their next session inherits
	// the workflow template even after the operator adds a template to that tag.
	envelope.SandboxTemplate = ""
	snapshot, err = c.Snapshot(t.Context(), key)
	if err != nil || len(snapshot.Sessions) != 1 || snapshot.Sessions[0].TagTarget != (config.TagTarget{Profile: "alternate"}) {
		t.Fatal("missing legacy profile selection", err)
	}
	includeMetadata = false
	if _, err := c.Snapshot(t.Context(), key); err == nil {
		t.Fatal("owned input without metadata accepted")
	}
}

func TestSnapshotPreservesHistoryOrder(t *testing.T) {
	key := conversation.Key{Source: "chat", Workflow: "assistant", Channel: strings.Repeat("a", 26), Root: strings.Repeat("b", 26)}
	envelope := conversation.Envelope{Schema: 1, Source: key.Source, Workflow: key.Workflow, Channel: key.Channel, Root: key.Root, Anchor: strings.Repeat("c", 26), Kind: "initial", TriggerIDs: []string{strings.Repeat("c", 26)}, Render: conversation.Render{Version: 2, MaxChars: 12000}}
	sid, rid := uuid.NewString(), uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"id": sid, "namespace": key.Namespace(), "external_key": key.External(), "created_at": time.Now(), "configuration": map[string]any{"limits": map[string]int{"max_session_tokens": 1000}}}}})
		case strings.HasSuffix(r.URL.Path, "/runs"):
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"id": rid, "session_id": sid, "number": 1, "status": "completed"}}})
		case strings.HasSuffix(r.URL.Path, "/history"):
			// The core history endpoint orders injected and turn input messages.
			last := map[string]any{"id": uuid.NewString(), "run_id": rid, "role": "user", "text": "second", "external_key": key.MessageKey(envelope.Anchor), "metadata": envelope, "registered_sequence": "2", "position": map[string]int{"run_number": 1, "item_index": 1}}
			first := map[string]any{"id": uuid.NewString(), "run_id": rid, "role": "user", "text": "first", "registered_sequence": "1"}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{
				map[string]any{"type": "message", "sort_key": "a", "message": first},
				map[string]any{"type": "compaction", "sort_key": "b", "compaction": map[string]any{"id": uuid.NewString(), "session_id": sid, "run_id": rid, "position": map[string]int{"run_number": 1, "item_index": 0}, "registered_sequence": "3", "created_at": time.Now()}},
				map[string]any{"type": "message", "sort_key": "c", "message": last},
			}, "event_cursor": "3"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c, err := New(config.Config{Orpheus: config.Endpoint{BaseURL: server.URL}}, "token")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := c.Snapshot(t.Context(), key)
	if err != nil || len(snapshot.Sessions) != 1 || len(snapshot.Sessions[0].Messages) != 2 || snapshot.Sessions[0].Messages[0].Text != "first" || snapshot.Sessions[0].Messages[1].Text != "second" {
		t.Fatalf("batch order lost: %+v %v", snapshot, err)
	}
}
func TestErrorsDoNotEchoServerSecrets(t *testing.T) {
	res := &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"bad", "message":"TOP_SECRET"}}`))}
	_, err := decode[map[string]any](res, nil)
	if err == nil || strings.Contains(err.Error(), "TOP_SECRET") || Code(err) != "bad" {
		t.Fatal(err)
	}
}

func TestSSEReconnectRetainsCursor(t *testing.T) {
	sid, now := uuid.New(), time.Now().UTC()
	event := api.RunEvent{ID: "42", SessionID: sid, CreatedAt: now, Type: api.RunUpdated,
		Data: api.Run{ID: uuid.New(), SessionID: sid, CreatedAt: now, Number: 1, Status: api.RunStatusAccepted,
			Hooks: []api.HookResult{}, EnvNames: []string{}, EnvFrom: []string{},
			Services: []api.ServiceRef{{Code: "chat-files", ID: new(uuid.New())}, {Code: "removed"}},
		},
	}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		want := "0"
		if calls > 1 {
			want = "42"
		}
		if r.URL.Query().Get("after") != want {
			t.Error("SSE cursor not retained")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls == 1 {
			_, _ = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", event.ID, event.Type, raw)
		}
	}))
	defer s.Close()
	c, e := New(config.Config{Orpheus: config.Endpoint{BaseURL: s.URL}}, "token")
	if e != nil {
		t.Fatal(e)
	}
	notifications := 0
	for range 2 {
		if e = c.Watch(t.Context(), sid.String(), func() { notifications++ }); e != nil {
			t.Fatal(e)
		}
	}
	if notifications != 1 {
		t.Fatal(notifications)
	}
}

func TestHistoryWatermarkSeedsFirstSSESubscription(t *testing.T) {
	history := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/history") {
			history++
			var next *string
			cursor := "17"
			if history == 1 {
				next = new("page2")
			} else {
				cursor = "21"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "event_cursor": cursor, "next_cursor": next})
			return
		}
		if r.URL.Query().Get("after") != "17" {
			t.Error("SSE did not start from history snapshot watermark", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/event-stream")
	}))
	defer server.Close()
	c, err := New(config.Config{Orpheus: config.Endpoint{BaseURL: server.URL}}, "token")
	if err != nil {
		t.Fatal(err)
	}
	sid := uuid.NewString()
	if _, err = c.History(t.Context(), sid); err != nil {
		t.Fatal(err)
	}
	if err = c.Watch(t.Context(), sid, func() {}); err != nil {
		t.Fatal(err)
	}
}

func TestSubmitSeparatesSessionAndRunEnvironment(t *testing.T) {
	for _, selection := range []struct{ refs, services []string }{
		{},
		{refs: []string{"WORKER_TOKEN_A", "WORKER_TOKEN_B"}},
		{services: []string{"gitlab", "redmine"}},
		{services: []string{"chat-files"}},
		{refs: []string{"WORKER_TOKEN_A"}, services: []string{"gitlab"}},
	} {
		refs, services := selection.refs, selection.services
		for _, operation := range []string{"session", "run", "message"} {
			t.Run(operation+strconv.Itoa(len(refs))+strconv.Itoa(len(services)), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						AllowMultipleRuns *bool `json:"allow_multiple_runs"`
						Messages          []struct {
							Text     string         `json:"text"`
							Metadata map[string]any `json:"metadata"`
						} `json:"messages"`
						Configuration *struct {
							Sandbox struct {
								EnvFrom  []string `json:"env_from"`
								Services []string `json:"services"`
							} `json:"sandbox"`
						} `json:"configuration"`
						Env      map[string]string `json:"env"`
						EnvFrom  []string          `json:"env_from"`
						Services []string          `json:"services"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if len(body.Messages) != 2 || body.Messages[0].Text != "first" || body.Messages[0].Metadata != nil || body.Messages[1].Text != "hello" || body.Messages[1].Metadata == nil {
						t.Error("batch order, text or metadata changed")
					}
					if operation == "session" {
						if body.AllowMultipleRuns == nil || !*body.AllowMultipleRuns {
							t.Error("Mattermost sessions must allow subsequent runs")
						}
						if body.Configuration == nil || !slices.Equal(body.Configuration.Sandbox.EnvFrom, refs) || !slices.Equal(body.Configuration.Sandbox.Services, services) {
							t.Error("session environment or service references missing")
						}
					} else if body.Configuration != nil {
						t.Error("session configuration sent with run or message")
					}
					if operation != "session" && body.AllowMultipleRuns != nil {
						t.Error("session run policy sent with run or message")
					}
					if body.EnvFrom != nil {
						t.Error("connector token must not be passed via env_from")
					}
					if operation == "message" {
						if body.Services != nil || body.Env != nil {
							t.Error("active-run message must not override services or environment")
						}
					} else {
						if !slices.Equal(body.Services, []string{"chat-files"}) {
							t.Error("only the file service belongs at run scope")
						}
						if len(body.Env) != 5 || body.Env["MM_INPUT_MANIFEST"] == "" {
							t.Error("unexpected hook environment")
						}
						for _, name := range []string{"MM_BASE_URL", "MM_TOKEN_ENV", "MATTERMOST_URL", "MATTERMOST_BOT_TOKEN", "BOT_KEY"} {
							if _, ok := body.Env[name]; ok {
								t.Errorf("unexpected hook variable %s", name)
							}
						}
					}
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(map[string]string{"session_id": uuid.NewString(), "run_id": uuid.NewString(), "message_id": uuid.NewString()})
				}))
				defer server.Close()
				client, err := New(config.Config{Orpheus: config.Endpoint{BaseURL: server.URL}, MaxRequestBytes: 1 << 20}, "token")
				if err != nil {
					t.Fatal(err)
				}
				workflow := config.Workflow{EnvFrom: refs, Services: services, Files: config.Files{Service: "chat-files"}, Mattermost: config.Endpoint{BaseURL: "https://chat.example.com", TokenEnv: "BOT_KEY"}}
				var sessionID, runID string
				if operation != "session" {
					sessionID = uuid.NewString()
				}
				if operation == "message" {
					runID = uuid.NewString()
				}
				if _, err := client.Submit(t.Context(), workflow, conversation.Envelope{}, []conversation.InputMessage{{Text: "first"}, {Text: "hello"}}, sessionID, runID, ""); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestCreateSessionTagTarget(t *testing.T) {
	for _, tc := range []struct {
		overrides                 config.TagTarget
		wantProfile, wantTemplate string
	}{
		{config.TagTarget{}, "default", "codex"},
		{config.TagTarget{Profile: "alternate"}, "alternate", "codex"},
		{config.TagTarget{Profile: "default", SandboxTemplate: "opencode"}, "default", "opencode"},
		{config.TagTarget{Profile: "alternate", SandboxTemplate: "opencode"}, "alternate", "opencode"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Configuration struct {
					Agent   struct{ Profile string }
					Sandbox struct{ Template string }
				}
				Messages []struct{ Metadata map[string]any }
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			if body.Configuration.Agent.Profile != tc.wantProfile || body.Configuration.Sandbox.Template != tc.wantTemplate {
				t.Errorf("configuration %+v, want profile %q and template %q", body.Configuration, tc.wantProfile, tc.wantTemplate)
			}
			metadata := body.Messages[0].Metadata
			for key, want := range map[string]string{"profile_override": tc.overrides.Profile, "sandbox_template_override": tc.overrides.SandboxTemplate} {
				if value, exists := metadata[key]; exists != (want != "") || exists && value != want {
					t.Errorf("%s = %v (present %t), want %q", key, value, exists, want)
				}
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]string{"session_id": uuid.NewString(), "run_id": uuid.NewString(), "message_id": uuid.NewString()})
		}))
		c, err := New(config.Config{Orpheus: config.Endpoint{BaseURL: server.URL}, MaxRequestBytes: 1 << 20}, "token")
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Submit(t.Context(), config.Workflow{Profile: "default", SandboxTemplate: "codex"}, conversation.Envelope{TagTarget: tc.overrides}, []conversation.InputMessage{{Text: "task"}}, "", "", "")
		server.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}
