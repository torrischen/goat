package react

import (
	"context"
	"sync"
	"testing"

	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/agent/tools"
)

func namedTool(name string) common.Tool { return &common.DefaultTool{ToolName: name} }

func TestPlanningToolsAreRunLocal(t *testing.T) {
	a := NewAgent(nil, 128, nil)
	names := []string{tools.InternalToolGeneratePlan, tools.InternalToolUpdatePlan}
	for _, name := range names {
		a.AddTool(t.Context(), namedTool(name))
		if !a.GetStableTools().Has(name + "_2") {
			t.Fatalf("run-local name %q was not reserved", name)
		}
	}
	for _, search := range []bool{false, true} {
		for _, planning := range []bool{true, false} {
			visible, _, _ := a.toolsForRun(&common.AgentDoArgs{EnablePlanning: planning, EnableToolSearch: search})
			for _, name := range names {
				if visible.Has(name) != planning || a.GetStableTools().Has(name) {
					t.Errorf("unexpected visibility for %s (planning=%t, search=%t)", name, planning, search)
				}
			}
		}
	}
}

func TestToolSearchVisibility(t *testing.T) {
	ctx := t.Context()
	a := NewAgent(nil, 128, nil)
	a.AddTool(ctx, namedTool("lookup_before"))
	a.AddAlwaysVisibleTools(ctx, namedTool("pinned"))
	a.EnableSkills()
	all, _, enabled := a.toolsForRun(&common.AgentDoArgs{})
	if enabled || all.Has("search_tools") || !all.Has("lookup_before") || all.Has(tools.InternalToolGeneratePlan) {
		t.Fatal("unexpected visibility with search disabled")
	}
	if err := a.EnableToolSearch(WithAlwaysVisibleTools("lookup_pinned"), WithToolSearchLimit(1)); err != nil {
		t.Fatal(err)
	}
	a.AddTools(ctx, namedTool("lookup_after"), namedTool("lookup_pinned"))
	visible, _, _ := a.toolsForRun(&common.AgentDoArgs{EnablePlanning: true})
	for _, name := range []string{"pinned", "lookup_pinned", "search_tools", "generate_plan", "update_plan", "list_available_skills", "load_skills", "read_specified_file_in_skill"} {
		if !visible.Has(name) {
			t.Errorf("missing %s", name)
		}
	}
	if visible.Has("lookup_before") || visible.Has("lookup_after") {
		t.Fatal("external tools visible before search")
	}
	search, _ := visible.Get("search_tools")
	search.Execute(common.NewAgentContext(ctx), map[string]any{"query": "lookup", "limit": float64(100)})
	if !visible.Has("lookup_after") || visible.Has("lookup_before") {
		t.Fatal("configured cap or ranking ignored")
	}
	clone := a.Clone()
	clone.AddTool(ctx, namedTool("lookup_clone"))
	other, _, _ := clone.toolsForRun(&common.AgentDoArgs{})
	if !other.Has("pinned") || other.Has("lookup_after") || a.registry.Has("lookup_clone") {
		t.Fatal("clone leaked state")
	}
}

type testRanker struct{ t *testing.T }

func (s testRanker) Upsert(context.Context, ...common.ToolDocument) error {
	s.t.Error("agent must not update a caller-managed index")
	return nil
}

func (s testRanker) Remove(context.Context, ...string) error {
	s.t.Error("agent must not remove from a caller-managed index")
	return nil
}

func (s testRanker) Search(_ context.Context, _ string, limit int) ([]common.ToolMatch, error) {
	if limit != 1 {
		s.t.Errorf("unexpected limit %d", limit)
	}
	return []common.ToolMatch{{Name: "unknown"}, {Name: "second"}, {Name: "first"}}, nil
}

func TestToolSearchUsesRegisteredInstancesOnly(t *testing.T) {
	a := NewAgent(nil, 128, nil)
	a.EnableSkills()
	a.AddAlwaysVisibleTools(t.Context(), namedTool("pinned"))
	a.AddTools(t.Context(), namedTool("first"), namedTool("second"))
	if err := a.EnableToolSearch(WithToolSearcher(testRanker{t})); err != nil {
		t.Fatal(err)
	}
	visible, _, _ := a.toolsForRun(&common.AgentDoArgs{ToolSearchLimit: 1, EnablePlanning: true})
	search, _ := visible.Get("search_tools")
	search.Execute(common.NewAgentContext(t.Context()), map[string]any{"query": "test"})
	got, ok := visible.Get("second")
	want, _ := a.registry.Get("second")
	if !ok || got != want || visible.Has("unknown") || visible.Has("first") {
		t.Fatal("ranker injected or exceeded tools")
	}
}

func TestParallelSearchIsRunLocal(t *testing.T) {
	a := NewAgent(nil, 128, nil)
	a.AddTools(t.Context(), namedTool("alpha"), namedTool("beta"))
	args := &common.AgentDoArgs{EnableToolSearch: true}
	visible, _, _ := a.toolsForRun(args)
	other, _, _ := a.toolsForRun(args)
	search, _ := visible.Get("search_tools")
	var wg sync.WaitGroup
	for _, query := range []string{"alpha", "beta", "alpha"} {
		wg.Go(func() { search.Execute(common.NewAgentContext(t.Context()), map[string]any{"query": query}) })
	}
	wg.Wait()
	if visible.Count() != 3 || other.Count() != 1 {
		t.Fatal("parallel results missing, duplicated or shared")
	}
}
