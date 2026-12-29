package skill

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/torrischen/goat/agent/common"
)

func TestDirectoryProvider(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{
		"one/SKILL.md":         "---\nname: one\ndescription: |\n  First skill\n---\nBody",
		"one/ref/a.md":         "a",
		"two/SKILL.md":         "---\ndescription: Second skill\n---\nBody",
		"two/private.md":       "secret",
		"invalid/SKILL.md":     "preamble\n---\nname: invalid\n---\nBody",
		"mismatch/SKILL.md":    "---\nname: one\n---\nBody",
		"unrelated/private.md": "secret",
	} {
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var p common.SkillProvider = NewDirectoryProvider(root)
	ctx := t.Context()
	headers, err := p.List(ctx)
	if err != nil || len(headers) != 2 || headers[0].Name != "one" || headers[0].Description != "First skill" || headers[1].Name != "two" {
		t.Fatalf("List: %+v, %v", headers, err)
	}
	s, err := p.Load(ctx, "one")
	if err != nil || !slices.Equal(s.Files, []string{"ref/a.md"}) {
		t.Fatalf("Load: %+v, %v", s, err)
	}
	for _, name := range []string{"", ".", "..", "../one", "one/ref", "invalid", "unrelated", "mismatch"} {
		if _, err := p.Load(ctx, name); err == nil {
			t.Errorf("loaded %q", name)
		}
		if _, err := p.ReadFile(ctx, name, "private.md"); err == nil {
			t.Errorf("read from %q", name)
		}
	}
	for _, path := range []string{"../two/private.md", `..\two\private.md`, filepath.Join(root, "two/private.md")} {
		if _, err := p.ReadFile(ctx, "one", path); err == nil {
			t.Errorf("read %q", path)
		}
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink("../two/private.md", filepath.Join(root, "one/link")); err != nil {
			t.Skip(err)
		}
		if _, err := p.ReadFile(ctx, "one", "link"); err == nil {
			t.Fatal("read sibling skill via symlink")
		}
	})
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.List(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("List after cancellation: %v", err)
	}
}
