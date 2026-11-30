package mattermost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestUserEmail(t *testing.T) {
	for _, tc := range []struct{ name, body, email string }{
		{"present", `{"id":"user","username":"alice","email":"alice@example.com"}`, "alice@example.com"},
		{"hidden", `{"id":"user","username":"alice"}`, ""},
		{"empty", `{"id":"user","username":"alice","email":""}`, ""},
		{"null", `{"id":"user","username":"alice","email":null}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v4/users/user" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			user, err := New(server.URL, "token", time.Second).User(t.Context(), "user")
			if err != nil || user.ID != "user" || user.Email != tc.email {
				t.Fatalf("user=%+v err=%v", user, err)
			}
		})
	}
}

func TestRemoveChannelMember(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/v4/channels/channel/members/bot" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Error("missing auth")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	if err := New(server.URL, "token", time.Second).RemoveChannelMember(t.Context(), "channel", "bot"); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveChannelMemberError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"id":"not_found"}`, http.StatusNotFound)
	}))
	defer server.Close()
	err := New(server.URL, "token", time.Second).RemoveChannelMember(t.Context(), "channel", "bot")
	if Status(err) != http.StatusNotFound {
		t.Fatalf("err=%v", err)
	}
}

func TestThreadPaginationRequiresTimestamp(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Error("missing auth")
		}
		if strings.HasSuffix(r.URL.Path, "/thread") {
			calls++
			if r.URL.Query().Get("fromCreateAt") == "" {
				t.Error("timestamp missing")
			}
			posts := map[string]Post{"root": {ID: "root", ChannelID: "ch", CreateAt: 1}}
			if calls == 1 {
				for i := range 199 {
					id := fmt.Sprintf("r%03d", i)
					posts[id] = Post{ID: id, RootID: "root", ChannelID: "ch", CreateAt: int64(i + 2)}
				}
			} else {
				posts["target"] = Post{ID: "target", RootID: "root", ChannelID: "ch", CreateAt: 500}
			}
			order := []string{}
			for id := range posts {
				order = append(order, id)
			}
			_ = json.NewEncoder(w).Encode(PostList{Posts: posts, Order: order, HasNext: new(calls == 1)})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/v4/posts/")
		root := "root"
		created := int64(500)
		if id == "root" {
			root = ""
			created = 1
		}
		_ = json.NewEncoder(w).Encode(Post{ID: id, RootID: root, ChannelID: "ch", CreateAt: created})
	}))
	defer s.Close()
	c := New(s.URL, "token", time.Second)
	posts, e := c.Thread(t.Context(), "target")
	if e != nil || len(posts) != 201 || calls != 2 {
		t.Fatal(len(posts), calls, e)
	}
}
func TestRedirectAndActualDownloadLimit(t *testing.T) {
	escaped := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { escaped = true }))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "redirect") {
			http.Redirect(w, r, other.URL, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("123456"))
	}))
	defer server.Close()
	c := New(server.URL, "secret", time.Second)
	if _, e := c.Download(t.Context(), "redirect", 100); Status(e) != 302 {
		t.Fatal(e)
	}
	if escaped {
		t.Fatal("credentialed redirect followed")
	}
	if _, e := c.Download(t.Context(), "large", 3); e == nil {
		t.Fatal("oversized body accepted")
	}
}

func TestChannelPaginationPreservesEqualTimestamps(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("before") != "" || r.URL.Query().Get("since") != "" {
			t.Error("lossy cursor used")
		}
		page := r.URL.Query().Get("page")
		result := PostList{Posts: map[string]Post{}}
		start, count := 0, 200
		if page == "1" {
			start, count = 200, 5
		}
		for i := start; i < start+count; i++ {
			id := fmt.Sprintf("%026d", i)
			result.Order = append(result.Order, id)
			result.Posts[id] = Post{ID: id, ChannelID: "ch", CreateAt: 1000}
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer s.Close()
	c := New(s.URL, "token", time.Second)
	posts, err := c.Posts(t.Context(), "ch", time.Unix(0, 0))
	if err != nil || len(posts) != 205 || calls != 2 {
		t.Fatal(len(posts), calls, err)
	}
}

func TestChannelPaginationStopsAtCreationBoundary(t *testing.T) {
	for _, failSecondPage := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed_page=%v", failSecondPage), func(t *testing.T) {
			cutoff := time.Now().Add(-7 * 24 * time.Hour).Truncate(time.Millisecond)
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				q := r.URL.Query()
				if q.Get("per_page") != "200" || q.Get("skipFetchThreads") != "true" || q.Has("since") || q.Has("before") {
					t.Error("unexpected channel pagination", r.URL.RawQuery)
				}
				page := q.Get("page")
				if page != "0" && page != "1" {
					t.Error("read a page beyond the creation-time boundary", page)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if page == "1" && failSecondPage {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				result := PostList{Posts: map[string]Post{}}
				for i := range 200 {
					id := fmt.Sprintf("%s%025d", page, i)
					post := Post{ID: id, ChannelID: "ch", CreateAt: cutoff.Add(time.Hour).UnixMilli()}
					if page == "1" {
						post.CreateAt = cutoff.UnixMilli()
						if i >= 2 {
							post.CreateAt--
							post.EditAt = time.Now().UnixMilli() // A fresh edit cannot move an old post into the window.
						}
					}
					result.Order = append(result.Order, id)
					result.Posts[id] = post
				}
				_ = json.NewEncoder(w).Encode(result)
			}))
			defer server.Close()
			client := New(server.URL, "token", time.Second)
			posts, err := client.Posts(t.Context(), "ch", cutoff)
			if calls != 2 {
				t.Fatal("expected exactly two pages", calls)
			}
			if failSecondPage {
				if err == nil || len(posts) != 0 {
					t.Fatal("partial channel history was accepted", len(posts), err)
				}
				return
			}
			if err != nil || len(posts) != 202 {
				t.Fatal("boundary posts were skipped or old posts included", len(posts), err)
			}
			for _, p := range posts {
				if p.CreateAt < cutoff.UnixMilli() {
					t.Fatal("old edited post entered replay", p)
				}
			}
		})
	}
}

func TestWebSocketAuthenticationAndHint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		_, raw, err := conn.Read(r.Context())
		if err != nil {
			t.Error(err)
			return
		}
		var challenge struct {
			Action string            `json:"action"`
			Data   map[string]string `json:"data"`
		}
		if json.Unmarshal(raw, &challenge) != nil || challenge.Action != "authentication_challenge" || challenge.Data["token"] != "private" {
			t.Error("invalid auth challenge")
		}
		post, _ := json.Marshal(Post{ID: "post", ChannelID: "channel"})
		event, _ := json.Marshal(map[string]any{"event": "posted", "data": map[string]string{"post": string(post)}})
		if err := conn.Write(r.Context(), websocket.MessageText, event); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	c := New(server.URL, "private", time.Second)
	notified := ""
	_ = c.Watch(t.Context(), func(event Event) { notified = event.Post.ChannelID })
	if notified != "channel" {
		t.Fatal("WebSocket hint lost")
	}
}

func TestMentionRecipientExists(t *testing.T) {
	for _, tc := range []struct {
		name, users, groups string
		handle              string
		groupStatus         int
		want                bool
	}{
		{name: "exact account", users: `[{"id":"recipient","username":"orpheus."}]`, want: true},
		{name: "remote account", handle: "orpheus:remote", users: `[{"id":"recipient","username":"orpheus:remote"}]`, want: true},
		{name: "unclaimed remote handle", handle: "orpheus:remote", users: "[]"},
		{name: "mentionable group", users: "[]", groups: `[{"name":"orpheus.","allow_reference":true}]`, groupStatus: 200, want: true},
		{name: "unmentionable group", users: "[]", groups: `[{"name":"orpheus.","allow_reference":false}]`, groupStatus: 200},
		{name: "partial group match", users: "[]", groups: `[{"name":"orpheus.other","allow_reference":true}]`, groupStatus: 200},
		{name: "archived group", users: "[]", groups: `[{"name":"orpheus.","allow_reference":true,"delete_at":1}]`, groupStatus: 200},
		{name: "groups unavailable to bot", users: "[]", groupStatus: 403},
		{name: "unlicensed groups", users: "[]", groupStatus: 501},
		{name: "missing route", users: "[]", groupStatus: 404},
		{name: "retry rate limit", users: "[]", groupStatus: 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handle := tc.handle
			if handle == "" {
				handle = "orpheus."
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v4/users/usernames":
					var handles []string
					if err := json.NewDecoder(r.Body).Decode(&handles); r.Method != http.MethodPost || err != nil || !slices.Equal(handles, []string{handle}) {
						t.Errorf("unexpected user lookup request: %s %s %v", r.Method, r.URL.Path, handles)
					}
					_, _ = fmt.Fprint(w, tc.users)
				case "/api/v4/channels/channel/members/ids":
					_, _ = fmt.Fprint(w, `[{"user_id":"recipient"}]`)
				case "/api/v4/channels/channel/members/author":
					_, _ = fmt.Fprint(w, `{"roles":"channel_user"}`)
				case "/api/v4/roles/names":
					_, _ = fmt.Fprint(w, `[{"permissions":["use_group_mentions"]}]`)
				case "/api/v4/groups":
					query := r.URL.Query()
					if r.Method != http.MethodGet || query.Get("q") != handle || query.Get("filter_allow_reference") != "true" || query.Get("page") != "0" {
						t.Errorf("unexpected group lookup request: %s %s", r.Method, r.URL)
					}
					if tc.groupStatus == 0 {
						t.Error("group lookup should be skipped after an exact user match")
						w.WriteHeader(500)
						return
					}
					w.WriteHeader(tc.groupStatus)
					_, _ = fmt.Fprint(w, tc.groups)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			got, err := New(server.URL, "token", time.Second).MentionRecipientExists(t.Context(), Channel{ID: "channel"}, User{ID: "author"}, []string{handle})
			wantErr := tc.groupStatus == 404 || tc.groupStatus == 429
			if got != tc.want || (err != nil) != wantErr || err != nil && Status(err) != tc.groupStatus {
				t.Fatalf("recipient exists = %t, want %t, err = %v", got, tc.want, err)
			}
		})
	}
}

func TestMentionRecipientExistsSearchesAllGroupPages(t *testing.T) {
	const partialGroup = `{"name":"orpheus.example","allow_reference":true}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/users/usernames":
			_, _ = fmt.Fprint(w, "[]")
		case "/api/v4/channels/channel/members/author":
			_, _ = fmt.Fprint(w, `{"roles":"channel_user"}`)
		case "/api/v4/roles/names":
			_, _ = fmt.Fprint(w, `[{"permissions":["use_group_mentions"]}]`)
		case "/api/v4/groups":
			q := r.URL.Query()
			if r.Method != http.MethodGet || q.Get("q") != "orpheus." || q.Get("per_page") != "100" {
				t.Errorf("unexpected group search: %s %s", r.Method, r.URL)
			}
			switch q.Get("page") {
			case "0":
				_, _ = fmt.Fprint(w, "["+strings.Repeat(partialGroup+",", 99)+partialGroup+"]")
			case "1":
				_, _ = fmt.Fprint(w, `[{"name":"orpheus._","allow_reference":true}]`)
			default:
				t.Error("unexpected page")
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	got, err := New(server.URL, "token", time.Second).MentionRecipientExists(t.Context(), Channel{ID: "channel"}, User{ID: "author"}, []string{"orpheus._", "orpheus."})
	if !got || err != nil {
		t.Fatalf("recipient exists = %t, err = %v", got, err)
	}
}

func TestMentionRecipientRespectsGroupScope(t *testing.T) {
	const (
		teamID        = "tttttttttttttttttttttttttt"
		channelID     = "cccccccccccccccccccccccccc"
		teamPath      = "/api/v4/teams/" + teamID
		channelGroups = "/api/v4/channels/" + channelID + "/groups"
		teamGroups    = teamPath + "/groups"
		ldapGroup     = `{"name":"orpheus.","source":"ldap","allow_reference":true}`
		customGroup   = `{"name":"orpheus.","source":"custom","allow_reference":true}`
	)
	for _, tc := range []struct {
		name, global, scoped                    string
		channelRestricted, teamRestricted, want bool
		extraPaths                              []string
	}{
		{name: "unrelated LDAP group in a restricted channel", global: ldapGroup, channelRestricted: true, teamRestricted: true, extraPaths: []string{channelGroups}},
		{name: "associated channel group", global: ldapGroup, scoped: ldapGroup, channelRestricted: true, want: true, extraPaths: []string{channelGroups}},
		{name: "unrelated LDAP group in a restricted team", global: ldapGroup, teamRestricted: true, extraPaths: []string{teamPath, teamGroups}},
		{name: "associated team group", global: ldapGroup, scoped: ldapGroup, teamRestricted: true, want: true, extraPaths: []string{teamPath, teamGroups}},
		{name: "global LDAP group in unrestricted team", global: ldapGroup, want: true, extraPaths: []string{teamPath}},
		{name: "custom group in restricted channel", global: customGroup, channelRestricted: true, want: true},
		{name: "no match skips scope requests", channelRestricted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				paths = append(paths, req.URL.Path)
				switch req.URL.Path {
				case "/api/v4/users/usernames":
					_, _ = fmt.Fprint(w, "[]")
				case "/api/v4/groups":
					_, _ = fmt.Fprintf(w, "[%s]", tc.global)
				case "/api/v4/channels/" + channelID + "/members/author":
					_, _ = fmt.Fprint(w, `{"roles":"channel_user"}`)
				case teamPath + "/members/author":
					_, _ = fmt.Fprint(w, `{"roles":"team_user"}`)
				case "/api/v4/roles/names":
					_, _ = fmt.Fprint(w, `[{"permissions":["use_group_mentions"]}]`)
				case teamPath:
					_, _ = fmt.Fprintf(w, `{"group_constrained":%t}`, tc.teamRestricted)
				case channelGroups, teamGroups:
					if req.URL.Query().Get("q") != "orpheus." || req.URL.Query().Get("filter_allow_reference") != "true" {
						t.Errorf("unexpected group filters: %s", req.URL.RawQuery)
					}
					_, _ = fmt.Fprintf(w, `{"groups":[%s]}`, tc.scoped)
				default:
					t.Errorf("unexpected endpoint %s", req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			channel := Channel{ID: channelID, TeamID: teamID, GroupConstrained: tc.channelRestricted}
			got, err := New(server.URL, "test", time.Second).MentionRecipientExists(t.Context(), channel, User{ID: "author"}, []string{"orpheus."})
			server.Close()
			if got != tc.want || err != nil {
				t.Fatalf("recipient exists = %t, want %t, err = %v", got, tc.want, err)
			}
			wantPaths := append([]string{"/api/v4/users/usernames", "/api/v4/groups"}, tc.extraPaths...)
			if tc.want {
				wantPaths = append(wantPaths, "/api/v4/channels/"+channelID+"/members/author", teamPath+"/members/author", "/api/v4/roles/names")
			}
			if !slices.Equal(paths, wantPaths) {
				t.Fatalf("requested %v, want %v", paths, wantPaths)
			}
		})
	}
}
