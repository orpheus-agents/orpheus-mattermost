package orpheus

import (
	"context"
	"crypto/tls"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
	api "github.com/orpheus-agents/orpheus/client"
)

// CheckWorkflows reports every invalid selection. Retry only when all failures
// are transient. A bad configuration must not wait for a restart indefinitely.
func (c *Client) CheckWorkflows(ctx context.Context, workflows []config.Workflow) (retry bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, c.Config.HTTPTimeout.Value())
	defer cancel()
	type pair struct{ profile, template string }
	type check struct {
		pair
		sources []string
		err     error
	}
	byPair := make(map[pair]*check)
	var checks []*check
	add := func(id, source, profile, template string) {
		key := pair{profile, template}
		entry := byPair[key]
		if entry == nil {
			entry = &check{pair: key}
			byPair[key] = entry
			checks = append(checks, entry)
		}
		entry.sources = append(entry.sources, fmt.Sprintf("workflow %q: %s", id, source))
	}
	for _, w := range workflows {
		add(w.ID, "base", w.Profile, w.SandboxTemplate)
		for _, tag := range slices.Sorted(maps.Keys(w.ProfileByTag)) {
			target := w.ProfileByTag[tag]
			source := "profile_by_tag." + tag
			if target.SandboxTemplate == "" {
				source += " (inherited from sandbox_template)"
				target.SandboxTemplate = w.SandboxTemplate
			}
			add(w.ID, source, target.Profile, target.SandboxTemplate)
		}
	}
	// Keep the work and diagnostics ordered while bounding load on the core.
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, entry := range checks {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if ctx.Err() == nil {
				entry.err = c.api.ValidateProfileTemplate(ctx, entry.profile, entry.template)
			}
		})
	}
	wg.Wait()
	var failures []error
	permanent := false
	for _, entry := range checks {
		if entry.err == nil {
			continue
		}
		reason, temporary := catalogFailure(entry.err)
		permanent = permanent || !temporary
		for _, source := range entry.sources {
			failures = append(failures, fmt.Errorf("%s: profile %q, template %q: %s", source, entry.profile, entry.template, reason))
		}
	}
	if ctx.Err() != nil {
		failures = append(failures, ctx.Err())
	}
	return len(failures) > 0 && !permanent, errors.Join(failures...)
}

// Catalog bodies and transport errors can include sensitive data.
func catalogFailure(err error) (reason string, retry bool) {
	if errors.Is(err, http.ErrSchemeMismatch) {
		return "Orpheus URL scheme does not match the endpoint", false
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return "Orpheus TLS certificate verification failed", false
	}
	if rejected, ok := errors.AsType[*api.ProfileTemplateError](err); ok {
		if rejected.Code == api.IncompatibleHarness {
			return fmt.Sprintf("incompatible_harness (profile requires %s)", rejected.Harness), false
		}
		return string(rejected.Code), false
	}
	if response, ok := errors.AsType[*api.CatalogResponseError](err); ok {
		status := response.StatusCode
		if status == http.StatusOK && response.Unwrap() != nil {
			// HTTP/2 stream resets need not implement net.Error. Retry interrupted
			// reads, but fail on complete, malformed catalog responses.
			_, syntax := errors.AsType[*jsontext.SyntacticError](err)
			_, semantic := errors.AsType[*json.SemanticError](err)
			return response.Error(), !syntax && !semantic
		}
		return response.Error(), status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests
	}
	return "Orpheus catalog unavailable", true
}
