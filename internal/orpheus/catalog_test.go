package orpheus

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
)

func catalogClient(t *testing.T, status int) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Error("missing auth")
		}
		if status != 200 {
			http.Error(w, "private details", status)
			return
		}
		name := r.URL.Query().Get("name")
		var item string
		switch r.URL.Path {
		case "/api/v1/profiles":
			harness := "codex"
			if name == "kimi" {
				harness = "opencode"
			}
			item = fmt.Sprintf(`{"name":%q,"active":%t,"account_active":%t,"harness":%q}`, name, name != "inactive", name != "disabled", harness)
		case "/api/v1/templates":
			harnesses := `["codex"]`
			if name == "both" {
				harnesses = `["codex","opencode"]`
			}
			item = fmt.Sprintf(`{"name":%q,"active":%t,"harnesses":%s}`, name, name != "retired", harnesses)
		default:
			t.Error(r.URL.Path)
		}
		if name == "missing" {
			item = ""
		}
		_, _ = fmt.Fprintf(w, `{"items":[%s],"next_cursor":null,"prev_cursor":null}`, item)
	}))
	t.Cleanup(server.Close)
	var cfg config.Config
	cfg.Orpheus.BaseURL = server.URL
	c, err := New(cfg, "key")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWorkflowCatalog(t *testing.T) {
	c := catalogClient(t, 200)
	workflows := []config.Workflow{
		{ID: "first", Profile: "default", SandboxTemplate: "base", ProfileByTag: map[string]config.TagTarget{
			"wrong": {Profile: "kimi"}, "explicit": {Profile: "kimi", SandboxTemplate: "both"}, "alias": {Profile: "kimi"}}},
		{ID: "second", Profile: "disabled", SandboxTemplate: "both"},
		{ID: "good", Profile: "kimi", SandboxTemplate: "both"},
	}
	retry, err := c.CheckWorkflows(t.Context(), workflows)
	if retry || err == nil {
		t.Fatal(retry, err)
	}
	for _, part := range []string{`workflow "first": profile_by_tag.wrong (inherited from sandbox_template): profile "kimi", template "base": incompatible_harness (profile requires opencode)`, "profile_by_tag.alias", `workflow "second": base: profile "disabled", template "both": account_inactive`} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("missing %s in %v", part, err)
		}
	}
	if strings.Count(err.Error(), "workflow ") != 3 {
		t.Fatal(err)
	}
	for _, tc := range []struct{ profile, template, code string }{
		{"missing", "both", "profile_not_found"}, {"inactive", "both", "profile_inactive"}, {"default", "missing", "template_not_found"}, {"default", "retired", "template_inactive"},
	} {
		retry, err := c.CheckWorkflows(t.Context(), []config.Workflow{{ID: "test", Profile: tc.profile, SandboxTemplate: tc.template}})
		if retry || err == nil || !strings.Contains(err.Error(), tc.code) {
			t.Fatal(tc, err)
		}
	}
}

func TestCatalogUnavailability(t *testing.T) {
	for status, want := range map[int]bool{401: false, 403: false, 422: false, 408: true, 429: true, 503: true} {
		c := catalogClient(t, status)
		retry, err := c.CheckWorkflows(t.Context(), []config.Workflow{{ID: "bot", Profile: "default", SandboxTemplate: "base"}})
		if retry != want || err == nil || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), fmt.Sprint(status)) {
			t.Fatal(status, retry, err)
		}
	}
}

// A connection reset after HTTP 200 is a transport failure, even though
// the client wraps the read error in a catalog response error.
type resetCatalogBody struct{}

func (resetCatalogBody) Do(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(iotest.ErrReader(syscall.ECONNRESET))}, nil
}

func TestCatalogConnectionResetAfterHeaders(t *testing.T) {
	c := catalogClient(t, 200)
	original := c.api.Client
	c.api.Client = resetCatalogBody{}
	workflows := []config.Workflow{{ID: "bot", Profile: "default", SandboxTemplate: "base"}}
	if retry, err := c.CheckWorkflows(t.Context(), workflows); err == nil || !retry {
		t.Fatal("expected retry", err)
	}
	c.api.Client = original
	if retry, err := c.CheckWorkflows(t.Context(), workflows); err != nil || retry {
		t.Fatal("expected recovery", err)
	}
}
