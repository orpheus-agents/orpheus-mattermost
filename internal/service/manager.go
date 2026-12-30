package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/agentbox"
	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
	"github.com/orpheus-agents/orpheus-mattermost/internal/mattermost"
)

type connection struct {
	runtime *Runtime
	reload  chan config.Config
}

// Manager shares one HTTP listener across independent Mattermost connections.
// Workflows using the same URL/token reference share routing and one event stream.
type Manager struct {
	Config      config.Config
	API         API
	Reload      <-chan config.Config
	Logger      *slog.Logger
	connections map[config.Endpoint]connection
}

func (m *Manager) Init(ctx context.Context) error {
	if m.Logger == nil {
		m.Logger = slog.Default()
	}
	m.connections = map[config.Endpoint]connection{}
	bots := map[string]bool{}
	for endpoint, cfg := range m.Config.Groups() {
		token, err := config.Secret(endpoint.TokenEnv)
		if err != nil {
			return err
		}
		mm := mattermost.New(endpoint.BaseURL, token, cfg.HTTPTimeout.Value())
		engine := &Engine{Config: cfg, MM: mm, API: m.API, logger: m.Logger}
		if os.Getenv("AGENTBOX_API_KEY") != "" {
			sandbox, err := agentbox.New(cfg, m.API, mm, m.Logger)
			if err != nil {
				return err
			}
			engine.Sandbox = sandbox
		}
		if err := engine.Validate(ctx); err != nil {
			return err
		}
		if bots[engine.SourceID] {
			return errors.New("workflows for the same Mattermost bot must share one token_env reference")
		}
		bots[engine.SourceID] = true
		reload := make(chan config.Config, 1)
		m.connections[endpoint] = connection{runtime: &Runtime{Engine: engine, Reload: reload, Logger: m.Logger}, reload: reload}
	}
	return nil
}
func (m *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	health := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	ready := func(w http.ResponseWriter, _ *http.Request) {
		for _, c := range m.connections {
			if !c.runtime.skipped.Load() && !c.runtime.ready.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	}
	mux.HandleFunc("GET /health", health)
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /ready", ready)
	mux.HandleFunc("GET /readyz", ready)
	sources := make([]metricSource, 0, len(m.connections))
	for _, c := range m.connections {
		sources = append(sources, metricSource{runtime: c.runtime, source: c.runtime.Engine.SourceID})
	}
	mux.Handle("GET /metrics", metricsHandler(sources, true))
	return mux
}
func (m *Manager) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := m.awaitCatalog(ctx); ctx.Err() != nil {
		return nil
	} else if err != nil {
		return err
	}
	var wg sync.WaitGroup
	done := make(chan error, len(m.connections))
	for _, connection := range m.connections {
		if connection.runtime.skipped.Load() {
			continue
		}
		wg.Go(func() { done <- connection.runtime.Run(ctx) })
	}
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-done:
			cancel()
			return err
		case cfg := <-m.Reload:
			if err := m.reload(ctx, cfg, false); err != nil {
				m.Logger.Error("configuration reload rejected", "reason", err.Error())
			}
		}
	}
}

// A corrected configuration can unblock startup without restarting the process.
func (m *Manager) awaitCatalog(ctx context.Context) error {
	accept := func(cfg config.Config) bool {
		if err := m.reload(ctx, cfg, true); err != nil {
			m.Logger.Error("configuration reload rejected", "reason", err.Error())
			return false
		}
		return true
	}
retryCatalog:
	for ctx.Err() == nil {
		retry, err := m.API.CheckWorkflows(ctx, m.Config.Workflows)
		if !retry {
			// A replacement may have arrived while the original pass was in flight.
			for ctx.Err() == nil {
				select {
				case cfg := <-m.Reload:
					if accept(cfg) {
						return nil
					}
				default:
					return err
				}
			}
			return ctx.Err()
		}
		m.Logger.Warn("waiting for Orpheus catalogs", "error", err)
		retryAt := time.After(5 * time.Second)
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-retryAt:
				continue retryCatalog
			case cfg := <-m.Reload:
				if accept(cfg) {
					return nil
				}
			}
		}
	}
	return ctx.Err()
}

func (m *Manager) reload(ctx context.Context, cfg config.Config, starting bool) error {
	if !reloadCompatible(m.Config, cfg) {
		return errors.New("process settings require restart")
	}
	if _, err := m.API.CheckWorkflows(ctx, cfg.Workflows); err != nil {
		return err
	}
	groups := cfg.Groups()
	for endpoint := range groups {
		if c, ok := m.connections[endpoint]; !ok || c.runtime.skipped.Load() {
			return errors.New("new Mattermost connections require restart")
		}
	}
	for _, c := range m.connections {
		if len(c.reload) != 0 {
			return errors.New("configuration reload already pending")
		}
	}
	for endpoint, c := range m.connections {
		if c.runtime.skipped.Load() {
			continue
		}
		group, ok := groups[endpoint]
		if starting && !ok {
			c.runtime.skipped.Store(true)
			continue
		}
		if !ok {
			group = cfg
			group.Workflows = nil
		}
		if starting {
			// Install the validated selection before Runtime.Run can reconcile any work.
			engine := c.runtime.Engine
			engine.limitPosts(&group)
			engine.Config = group
		} else {
			c.reload <- group
		}
	}
	m.Config = cfg
	return nil
}
