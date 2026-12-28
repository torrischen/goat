package react

import (
	"context"
	"errors"
	"slices"

	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/agent/tools"
)

const defaultToolSearchLimit = 10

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
	cfg := toolSearchConfig{enabled: true, limit: defaultToolSearchLimit}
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

type runToolSearch struct {
	searcher   common.ToolSearcher
	candidates map[string]common.Tool
	visible    *common.ToolRegistry
}

func (cfg toolSearchConfig) addSearchTool(visible *common.ToolRegistry, deferred []common.Tool, limit int) {
	if limit <= 0 {
		limit = cfg.limit
	}
	if limit == 0 {
		limit = defaultToolSearchLimit
	}

	search := runToolSearch{
		searcher:   cfg.searcher,
		candidates: make(map[string]common.Tool, len(deferred)),
		visible:    visible,
	}
	for _, t := range deferred {
		if slices.Contains(cfg.always, t.Name()) {
			visible.Add(t)
			continue
		}
		search.candidates[t.Name()] = t
	}
	if search.searcher == nil {
		search.searcher = tools.NewKeywordSearcher(search.candidates)
	}
	visible.Add(tools.SearchTools(search.searchAndExpose, limit))
}

// searchAndExpose makes ranked matches callable for the rest of this run.
func (s *runToolSearch) searchAndExpose(ctx context.Context, query string, limit int) ([]common.Tool, error) {
	matches, err := s.searcher.Search(ctx, query, limit)
	if err != nil {
		return nil, err
	}

	// A custom index may return unknown names, duplicates or more than the limit.
	seen := make(map[string]bool)
	var found []common.Tool
	for _, match := range matches {
		t := s.candidates[match.Name]
		if t == nil || seen[match.Name] {
			continue
		}
		seen[match.Name] = true
		found = append(found, t)
		if len(found) == limit {
			break
		}
	}
	s.visible.Add(found...)
	return found, nil
}
