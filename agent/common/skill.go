package common

import (
	"context"
	"strings"
)

const SkillMainFile = "SKILL.md"

// SkillProvider supplies the skills accessible to a run. Implementations must
// enforce access on every operation and support concurrent tool calls.
type SkillProvider interface {
	List(ctx context.Context) ([]SkillHeader, error)
	Load(ctx context.Context, name string) (*Skill, error)
	ReadFile(ctx context.Context, name, path string) ([]byte, error)
}

type SkillHeader struct {
	Name        string
	Description string
	// Frontmatter optionally preserves additional discovery metadata.
	Frontmatter string
}

type Skill struct {
	SkillHeader
	Content string
	// Files contains slash-separated paths relative to this skill.
	Files []string
}

func ExtractSkillHeader(text string) (string, bool) {
	lines := strings.Split(text, "\n")

	start := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "---" {
			start = i
			break
		}
	}
	if start == -1 {
		return "", false
	}
	end := -1
	for i := start + 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end == -1 {
		return "", false
	}

	return strings.Join(lines[start+1:end], "\n"), true
}
