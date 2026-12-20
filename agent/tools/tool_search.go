package tools

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/torrischen/goat/agent/common"
)

const InternalToolSearchTools = "search_tools"

// KeywordSearcher ranks name matches above description matches, breaking ties by name.
type KeywordSearcher struct {
	mu   sync.RWMutex
	docs map[string]keywordDocument
}

type keywordDocument struct{ name, description string }

// NewKeywordSearcher builds the default keyword searcher for a run.
func NewKeywordSearcher(candidates map[string]common.Tool) *KeywordSearcher {
	s := &KeywordSearcher{docs: make(map[string]keywordDocument, len(candidates))}
	for name, t := range candidates {
		s.docs[name] = keywordDocument{strings.ToLower(name), strings.ToLower(t.Description())}
	}
	return s
}

func (s *KeywordSearcher) Upsert(ctx context.Context, docs ...common.ToolDocument) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.docs == nil {
		s.docs = make(map[string]keywordDocument)
	}
	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.docs[doc.Name] = keywordDocument{strings.ToLower(doc.Name), strings.ToLower(doc.Description)}
	}
	return nil
}

func (s *KeywordSearcher) Remove(ctx context.Context, names ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		delete(s.docs, name)
	}
	return nil
}

func (s *KeywordSearcher) Search(ctx context.Context, query string, limit int) ([]common.ToolMatch, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	terms := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	var matches []common.ToolMatch
	for name, doc := range s.docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		score := 0.0
		for _, term := range terms {
			if strings.Contains(doc.name, term) {
				score += 3
			} else if strings.Contains(doc.description, term) {
				score++
			}
		}
		if score > 0 {
			matches = append(matches, common.ToolMatch{Name: name, Score: score})
		}
	}
	slices.SortFunc(matches, func(a, b common.ToolMatch) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), strings.Compare(a.Name, b.Name))
	})
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	return matches, nil
}

// SearchTools binds discovery to the current run. Full schemas are sent with the next model call.
func SearchTools(discover func(context.Context, string, int) ([]common.Tool, error), maxResults int) common.Tool {
	return &common.DefaultTool{
		ToolName:        InternalToolSearchTools,
		ToolDescription: "Search for missing capabilities by tool name or description. Matching tools become callable on the next turn of this run.",
		ToolParameters: common.NewToolParameters(
			common.ToolProperty{Name: "query", Type: "string", Description: "Keywords describing the desired capability", Required: true},
			common.ToolProperty{Name: "limit", Type: "integer", Description: fmt.Sprintf("Maximum results (default and cap: %d)", maxResults)},
		),
		F: func(ctx *common.AgentContext, args map[string]any) common.ToolResult {
			query, _ := args["query"].(string)
			query = strings.TrimSpace(query)
			if query == "" {
				return common.NewDefaultToolResult("query parameter is missing or invalid.")
			}
			limit := maxResults
			if n, ok := args["limit"].(float64); ok && n >= 1 && n < float64(limit) {
				limit = int(n)
			}
			matches, err := discover(ctx, query, limit)
			if err != nil {
				return common.NewDefaultToolResult("Failed to search tools: " + err.Error())
			}
			if len(matches) == 0 {
				return common.NewDefaultToolResult("No tools found for query: " + query)
			}
			var result strings.Builder
			result.WriteString("Available on the next turn:\n")
			for _, t := range matches {
				fmt.Fprintf(&result, "%s: %s\n", t.Name(), t.Description())
			}
			return common.NewDefaultToolResult(result.String())
		},
	}
}
