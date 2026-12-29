package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/agent/skill"
)

func TestSkillToolsUseRunProvider(t *testing.T) {
	for _, user := range []string{"alice", "bob"} {
		t.Run(user, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := filepath.Join(root, "review")
			if err := os.MkdirAll(filepath.Join(dir, "references"), 0o755); err != nil {
				t.Fatal(err)
			}
			for path, content := range map[string]string{
				common.SkillMainFile:  "---\ndescription: Review for " + user + "\ncustom: value\n---\nUse the reference.",
				"references/guide.md": "guide for " + user,
			} {
				if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			actx := common.NewAgentContext(t.Context())
			actx.SkillProvider = skill.NewDirectoryProvider(root)
			listed := ListAvailableSkills().Execute(actx, nil).String()
			if listed != "name: review\ndescription: Review for "+user+"\ncustom: value" {
				t.Fatalf("unexpected listing: %q", listed)
			}
			loaded := LoadSkills().Execute(actx, map[string]any{"skills": []any{"review"}}).String()
			if !strings.Contains(loaded, "Use the reference.") || !strings.Contains(loaded, "references/guide.md") || strings.Contains(loaded, root) {
				t.Fatalf("unexpected load: %q", loaded)
			}
			read := ReadSpecifiedFileInSkill().Execute(actx, map[string]any{"skill": "review", "path": "references/guide.md"}).String()
			if read != "guide for "+user {
				t.Fatalf("unexpected resource: %q", read)
			}
			outside := ReadSpecifiedFileInSkill().Execute(actx, map[string]any{"skill": "review", "path": filepath.Join(dir, common.SkillMainFile)}).String()
			if !strings.HasPrefix(outside, "Failed to read file:") || strings.Contains(outside, root) {
				t.Fatalf("unexpected path error: %q", outside)
			}
		})
	}
}

func TestSkillToolsWithoutProvider(t *testing.T) {
	actx := common.NewAgentContext(t.Context())
	for _, tool := range []common.Tool{ListAvailableSkills(), LoadSkills(), ReadSpecifiedFileInSkill()} {
		if got := tool.Execute(actx, nil).String(); got != noSkills {
			t.Fatalf("expected no skills, got %q", got)
		}
	}
}
