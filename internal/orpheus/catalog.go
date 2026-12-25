package orpheus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"

	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
	api "github.com/orpheus-agents/orpheus/client"
)

// CheckWorkflows reports every invalid selection. Retry only when all failures
// are transient. A bad configuration must not wait for a restart indefinitely.
func (c *Client) CheckWorkflows(ctx context.Context, workflows []config.Workflow) (retry bool, err error) {
	var failures []error
	permanent := false
	check := func(id, source, profile, template string) {
		if ctx.Err() != nil {
			return
		}
		if err := c.api.ValidateProfileTemplate(ctx, profile, template); err != nil {
			reason, temporary := catalogFailure(err)
			permanent = permanent || !temporary
			failures = append(failures, fmt.Errorf("workflow %q: %s: profile %q, template %q: %s", id, source, profile, template, reason))
		}
	}
	for _, w := range workflows {
		check(w.ID, "base", w.Profile, w.SandboxTemplate)
		for _, tag := range slices.Sorted(maps.Keys(w.ProfileByTag)) {
			target := w.ProfileByTag[tag]
			source := "profile_by_tag." + tag
			if target.SandboxTemplate == "" {
				source += " (inherited from sandbox_template)"
				target.SandboxTemplate = w.SandboxTemplate
			}
			check(w.ID, source, target.Profile, target.SandboxTemplate)
		}
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return len(failures) > 0 && !permanent, errors.Join(failures...)
}

// Catalog bodies and transport errors can include sensitive data.
func catalogFailure(err error) (reason string, retry bool) {
	if rejected, ok := errors.AsType[*api.ProfileTemplateError](err); ok {
		if rejected.Code == api.IncompatibleHarness {
			return fmt.Sprintf("incompatible_harness (profile requires %s)", rejected.Harness), false
		}
		return string(rejected.Code), false
	}
	if response, ok := errors.AsType[*api.CatalogResponseError](err); ok {
		status := response.StatusCode
		_, networkError := errors.AsType[net.Error](err)
		return response.Error(), networkError || errors.Is(err, io.ErrUnexpectedEOF) ||
			status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests
	}
	return "Orpheus catalog unavailable", true
}
