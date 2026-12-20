package react

import (
	"context"
	"errors"
	"slices"

	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/agent/tools"
)

type toolSearchConfig struct {
	enabled  bool
	searcher common.ToolSearcher
	limit    int
	always   []string
}

type ToolSearchOption func(*toolSearchConfig)

// WithToolSearcher uses a caller-managed index. The agent only calls Search.
func WithToolSearcher(searcher common.ToolSearcher) ToolSearchOption {
	return func(c *toolSearchConfig) { c.searcher = searcher }
}

func WithToolSearchLimit(limit int) ToolSearchOption {
	return func(c *toolSearchConfig) { c.limit = limit }
}

// WithAlwaysVisibleTools pins final (sanitized) tool names, including tools registered later.
func WithAlwaysVisibleTools(names ...string) ToolSearchOption {
	return func(c *toolSearchConfig) { c.always = append(c.always, names...) }
}

// EnableToolSearch configures discovery for subsequent runs.
func (a *Agent) EnableToolSearch(opts ...ToolSearchOption) error {
	cfg := toolSearchConfig{enabled: true, limit: 10}
	for _, opt := range opts {
		if opt == nil {
			return errors.New("nil tool search option")
		}
		opt(&cfg)
	}
	if cfg.limit <= 0 {
		return errors.New("tool search requires a positive limit")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.search = cfg
	return nil
}

// Snapshot registration and feature flags together. Only the run's visible set grows.
func (a *Agent) toolsForRun(args *common.AgentDoArgs) (*common.ToolRegistry, bool, bool) {
	a.mu.RLock()
	cfg, skills := a.search, a.skillsEnabled
	enabled := cfg.enabled || args.EnableToolSearch
	initial, deferred := a.registry.Partition(enabled)
	a.mu.RUnlock()

	visible := common.NewToolRegistry()
	visible.Add(initial...)
	if !args.EnablePlanning {
		visible.Remove(tools.InternalToolGeneratePlan)
		visible.Remove(tools.InternalToolUpdatePlan)
	}
	if !enabled {
		return visible, skills, false
	}
	if cfg.limit == 0 {
		cfg.limit = 10
	}
	if args.ToolSearchLimit > 0 {
		cfg.limit = args.ToolSearchLimit
	}

	byName := make(map[string]common.Tool, len(deferred))
	for _, t := range deferred {
		if slices.Contains(cfg.always, t.Name()) {
			visible.Add(t)
			continue
		}
		byName[t.Name()] = t
	}
	if cfg.searcher == nil {
		cfg.searcher = tools.NewKeywordSearcher(byName)
	}
	discover := func(ctx context.Context, query string, limit int) ([]common.Tool, error) {
		matches, err := cfg.searcher.Search(ctx, query, limit)
		if err != nil {
			return nil, err
		}
		// Resolve only registered candidates, never arbitrary names returned by an index.
		seen := make(map[string]bool)
		var found []common.Tool
		for _, match := range matches {
			if t := byName[match.Name]; t != nil && !seen[match.Name] {
				seen[match.Name] = true
				found = append(found, t)
				if len(found) == limit {
					break
				}
			}
		}
		visible.Add(found...)
		return found, nil
	}
	visible.Add(tools.SearchTools(discover, cfg.limit))
	return visible, skills, true
}
