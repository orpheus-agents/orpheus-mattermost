package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/agentbox"
	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
	"github.com/orpheus-agents/orpheus-mattermost/internal/mattermost"
)

func TestWorkflowConnectionsDiscoverIdentityAndKeepRoutesSeparate(t *testing.T) {
	engine, api, _, _, _ := fixture(t)
	t.Setenv("AGENTBOX_API_KEY", "test-sdk-key")
	t.Setenv("FIRST_BOT_TOKEN", "first-token")
	t.Setenv("SECOND_BOT_TOKEN", "second-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/config/client" {
			_ = json.NewEncoder(w).Encode(map[string]string{"MaxPostSize": "4000"})
			return
		}
		if r.URL.Path != "/api/v4/users/me" {
			t.Error("unexpected request", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		bot := mattermost.User{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Username: "first"}
		switch r.Header.Get("Authorization") {
		case "Bearer first-token":
		case "Bearer second-token":
			bot.ID = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
			bot.Username = "second"
		default:
			t.Error("wrong credential")
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(bot)
	}))
	defer server.Close()
	cfg := engine.Config
	cfg.Workflows[0].Mattermost = config.Endpoint{BaseURL: server.URL, TokenEnv: "FIRST_BOT_TOKEN"}
	second := cfg.Workflows[0]
	second.ID = "second"
	second.Mattermost.TokenEnv = "SECOND_BOT_TOKEN"
	cfg.Workflows = append(cfg.Workflows, second)
	logger := slog.New(slog.DiscardHandler)
	manager := &Manager{Config: cfg, API: api, Logger: logger}
	if err := manager.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(manager.connections) != 2 {
		t.Fatal("connections not isolated")
	}
	for endpoint, c := range manager.connections {
		got := c.runtime.Engine
		access, ok := got.Sandbox.(*agentbox.Access)
		if !ok || access.Logger != logger {
			t.Fatal("manager logger not passed to sandbox access")
		}
		if got.SourceID != endpoint.Source(got.Bot.ID) || got.Config.Workflows[0].MaxPostChars != 4000 {
			t.Fatal("identity/limits not discovered")
		}
		workflow, err := got.Config.Route("cccccccccccccccccccccccccc", "O")
		if err != nil || workflow == nil || workflow.Mattermost != endpoint {
			t.Fatal("foreign workflow routed", err)
		}
	}
	rec := httptest.NewRecorder()
	manager.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 503 {
		t.Fatal("unreconciled connections are ready")
	}
	for _, c := range manager.connections {
		c.runtime.ready.Store(true)
	}
	rec = httptest.NewRecorder()
	manager.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/ready", nil))
	if rec.Code != 200 {
		t.Fatal("reconciled connections not ready")
	}
	rec = httptest.NewRecorder()
	manager.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if strings.Count(rec.Body.String(), "orpheus_mattermost_pending_inputs{source=") != 2 {
		t.Fatal("connection metrics missing")
	}
	if strings.Count(rec.Body.String(), "\ngo_goroutines ") != 1 {
		t.Fatal("process runtime metrics must be emitted once per Pod")
	}
	// An API URL alone does not require credentials or enable sandbox access.
	t.Setenv("AGENTBOX_API_KEY", "")
	optional := cfg
	optional.AgentBoxAPIURL = "https://unused.example.com"
	withoutSDK := &Manager{Config: optional, API: api}
	if err := withoutSDK.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, c := range withoutSDK.connections {
		if c.runtime.Engine.Sandbox != nil {
			t.Fatal("SDK enabled without key")
		}
	}
	// Whole-file validation and compatibility precede delivery to any runtime.
	invalid := cfg
	invalid.Workflows = slices.Clone(cfg.Workflows)
	invalid.Workflows[0].Mattermost.BaseURL = "https://other.example.com"
	if err := manager.reload(t.Context(), invalid, false); err == nil {
		t.Fatal("new transport reloaded")
	}
	for _, c := range manager.connections {
		if len(c.reload) != 0 {
			t.Fatal("partial reload")
		}
	}
	removed := cfg
	removed.Workflows = cfg.Workflows[:1]
	if err := manager.reload(t.Context(), removed, false); err != nil {
		t.Fatal(err)
	}
	for endpoint, c := range manager.connections {
		next := <-c.reload
		if endpoint == second.Mattermost && len(next.Workflows) != 0 {
			t.Fatal("removed connection still admits inputs")
		}
	}
}
func TestManagerShutdownStopsAllConnections(t *testing.T) {
	engine, _, source, _, key := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	engine.API = &runtimeAPI{cancel: cancel}
	engine.MM = runtimeSource{source, key.Channel}
	// The run has no new triggers, so shutdown is driven solely by the context.
	source.posts = nil
	manager := &Manager{API: &fakeAPI{}, connections: map[config.Endpoint]connection{{BaseURL: "https://chat.example.com"}: {runtime: &Runtime{Engine: engine}}}}
	done := make(chan error, 1)
	go func() { done <- manager.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("manager did not stop child runtime")
	}
}

type checkingAPI struct {
	API
	check func([]config.Workflow) (bool, error)
}

func (a checkingAPI) CheckWorkflows(_ context.Context, w []config.Workflow) (bool, error) {
	return a.check(w)
}

func TestManagerRejectsInvalidConfigurationBeforeRunning(t *testing.T) {
	bad := errors.New("bad selection")
	m := Manager{API: checkingAPI{check: func([]config.Workflow) (bool, error) { return false, bad }}, connections: map[config.Endpoint]connection{{}: {}}}
	if err := m.Run(t.Context()); !errors.Is(err, bad) {
		t.Fatal(err)
	}
}

func TestManagerWaitsForCatalog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, recoverCatalog := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			var calls atomic.Int32
			ch := make(chan config.Config, 1)
			m := Manager{Logger: slog.New(slog.DiscardHandler), Reload: ch, API: checkingAPI{check: func([]config.Workflow) (bool, error) {
				if calls.Add(1) == 1 {
					return true, errors.New("offline")
				}
				return false, nil
			}}}
			done := make(chan error, 1)
			go func() { done <- m.Run(ctx) }()
			synctest.Wait()
			if calls.Load() != 1 {
				t.Fatal(calls.Load())
			}
			if recoverCatalog {
				time.Sleep(5 * time.Second)
				synctest.Wait()
				ch <- config.Config{}
				synctest.Wait()
				if calls.Load() != 3 || len(ch) != 0 {
					t.Fatal("did not start after recovery", calls.Load())
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if !recoverCatalog && calls.Load() != 1 {
				t.Fatal("retried after cancellation")
			}
		}
	})
}

func TestManagerReloadChecksEveryConnectionBeforeDelivery(t *testing.T) {
	a, b := config.Endpoint{TokenEnv: "A"}, config.Endpoint{TokenEnv: "B"}
	cfg := config.Config{Workflows: []config.Workflow{{ID: "one", Mattermost: a, Profile: "old"}, {ID: "two", Mattermost: b, Profile: "old"}}}
	next := cfg
	next.Workflows = slices.Clone(cfg.Workflows)
	next.Workflows[1].Profile = "new"
	m := Manager{Config: cfg, connections: map[config.Endpoint]connection{a: {runtime: &Runtime{}, reload: make(chan config.Config, 1)}, b: {runtime: &Runtime{}, reload: make(chan config.Config, 1)}}}
	for _, temporary := range []bool{false, true} {
		m.API = checkingAPI{check: func(workflows []config.Workflow) (bool, error) {
			if len(workflows) != 2 || workflows[1].Profile != "new" {
				t.Fatal(workflows)
			}
			return temporary, errors.New("unavailable")
		}}
		if err := m.reload(t.Context(), next, false); err == nil || len(m.connections[a].reload) != 0 || len(m.connections[b].reload) != 0 || m.Config.Workflows[1].Profile != "old" {
			t.Fatal("partial reload", err)
		}
	}
	m.API = &fakeAPI{}
	if err := m.reload(t.Context(), next, false); err != nil || len(m.connections[a].reload) != 1 || (<-m.connections[b].reload).Workflows[0].Profile != "new" {
		t.Fatal("reload failed", err)
	}
}

func TestReloadWhileWaitingForCatalog(t *testing.T) {
	endpoint := config.Endpoint{TokenEnv: "A"}
	configFor := func(profile string) config.Config {
		return config.Config{Workflows: []config.Workflow{{ID: "one", Mattermost: endpoint, Profile: profile, MaxPostChars: 4000}}}
	}
	engine := &Engine{Config: configFor("old"), MaxPostChars: 3000}
	ch := make(chan config.Config, 2)
	ch <- configFor("wrong")
	ch <- configFor("fixed")
	var checked []string
	m := Manager{Config: engine.Config, Logger: slog.New(slog.DiscardHandler), Reload: ch,
		connections: map[config.Endpoint]connection{endpoint: {runtime: &Runtime{Engine: engine}, reload: make(chan config.Config, 1)}},
		API: checkingAPI{check: func(w []config.Workflow) (bool, error) {
			if engine.Config.Workflows[0].Profile != "old" {
				t.Fatal("unvalidated config installed")
			}
			checked = append(checked, w[0].Profile)
			switch w[0].Profile {
			case "old":
				return true, errors.New("offline")
			case "wrong":
				return false, errors.New("incompatible")
			default:
				return false, nil
			}
		}}}
	other := config.Endpoint{TokenEnv: "B"}
	m.Config.Workflows = append(m.Config.Workflows, config.Workflow{ID: "two", Mattermost: other, Profile: "old"})
	removed := &Runtime{Engine: &Engine{SourceID: "removed"}}
	m.connections[other] = connection{runtime: removed, reload: make(chan config.Config, 1)}
	handler := m.Handler()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := m.awaitCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(checked, []string{"old", "wrong", "fixed"}) || m.Config.Workflows[0].Profile != "fixed" || engine.Config.Workflows[0].Profile != "fixed" || engine.Config.Workflows[0].MaxPostChars != 3000 || len(m.connections[endpoint].reload) != 0 {
		t.Fatal("startup selection", checked)
	}
	if !removed.skipped.Load() {
		t.Fatal("removed connection should never run")
	}
	m.connections[endpoint].runtime.ready.Store(true)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 200 {
		t.Fatal("removed connection blocked readiness")
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if strings.Contains(rec.Body.String(), `source="removed"`) {
		t.Fatal("removed connection still exported")
	}
}

func TestStartupChecksQueuedReplacementBeforeReturning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := make(chan config.Config, 1)
		calls := 0
		m := Manager{Logger: slog.New(slog.DiscardHandler), Reload: ch, API: checkingAPI{check: func([]config.Workflow) (bool, error) {
			calls++
			switch calls {
			case 1:
				return true, errors.New("offline")
			case 2:
				ch <- config.Config{}
				return false, errors.New("missing profile")
			default:
				return false, nil
			}
		}}}
		if err := m.awaitCatalog(t.Context()); err != nil || calls != 3 || len(ch) > 0 {
			t.Fatal(err, calls)
		}
	})
}
