package common

import (
	"context"
	"maps"
	"slices"
	"sync"
)

// ToolDocument contains searchable metadata, never executable tool instances.
type ToolDocument struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  ToolParameters `json:"parameters"`
}

// ToolMatch identifies a registered tool. Result order determines rank; Score is optional.
type ToolMatch struct {
	Name  string  `json:"name"`
	Score float64 `json:"score"`
}

// ToolSearcher indexes metadata and returns ranked tool names. For custom
// searchers the caller manages Upsert and Remove; the agent only calls Search.
type ToolSearcher interface {
	Upsert(ctx context.Context, docs ...ToolDocument) error
	Remove(ctx context.Context, names ...string) error
	Search(ctx context.Context, query string, limit int) ([]ToolMatch, error)
}

type ToolVisibility uint8

const (
	ToolVisibilityDefault ToolVisibility = iota
	ToolVisibilityAlways
)

type registeredTool struct {
	tool       Tool
	visibility ToolVisibility
}

// ToolRegistry stores all tool sources under their final, model-facing names.
type ToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]registeredTool
}

func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: make(map[string]registeredTool)}
}

func (s *ToolRegistry) Clone() *ToolRegistry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return &ToolRegistry{tools: maps.Clone(s.tools)}
}

func (s *ToolRegistry) Add(tools ...Tool) {
	s.Register(ToolVisibilityDefault, tools...)
}

func (s *ToolRegistry) Register(visibility ToolVisibility, tools ...Tool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tool := range tools {
		if tool != nil {
			s.tools[tool.Name()] = registeredTool{tool, visibility}
		}
	}
}

func (s *ToolRegistry) Get(name string) (Tool, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.tools[name]
	return entry.tool, ok
}

// Partition returns a deterministic snapshot for a run. Only default tools can be deferred.
func (s *ToolRegistry) Partition(search bool) (visible, deferred []Tool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, name := range slices.Sorted(maps.Keys(s.tools)) {
		entry := s.tools[name]
		if search && entry.visibility != ToolVisibilityAlways {
			deferred = append(deferred, entry.tool)
		} else {
			visible = append(visible, entry.tool)
		}
	}
	return
}

func (s *ToolRegistry) List() []Tool {
	all, _ := s.Partition(false)
	return all
}

func (s *ToolRegistry) Has(name string) bool {
	_, ok := s.Get(name)
	return ok
}

func (s *ToolRegistry) Remove(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tools, name)
}

func (s *ToolRegistry) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.tools)
}

// StableToolSet is retained for callers of GetStableTools.
// Deprecated: use ToolRegistry.
type StableToolSet = ToolRegistry

// Deprecated: use NewToolRegistry.
func NewStableToolSet() *ToolRegistry { return NewToolRegistry() }
