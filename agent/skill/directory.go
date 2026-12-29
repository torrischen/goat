package skill

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/torrischen/goat/agent/common"
	"gopkg.in/yaml.v3"
)

// DirectoryProvider exposes one skill per immediate subdirectory.
type DirectoryProvider struct {
	dir string
}

func NewDirectoryProvider(dir string) *DirectoryProvider {
	return &DirectoryProvider{dir: dir}
}

func (p *DirectoryProvider) List(ctx context.Context) ([]common.SkillHeader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var headers []common.SkillHeader
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() {
			continue
		}
		dir, s, err := openSkill(root, entry.Name())
		if err != nil {
			continue // Unrelated or malformed directories are not skills.
		}
		dir.Close()
		headers = append(headers, s.SkillHeader)
	}
	return headers, nil
}

// Use a separate root per skill so even a symlink cannot reach a sibling.
func openSkill(root *os.Root, name string) (*os.Root, *common.Skill, error) {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, `/\`) {
		return nil, nil, fs.ErrInvalid
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fs.ErrInvalid
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	s, err := readSkill(dir, name)
	if err != nil {
		dir.Close()
		return nil, nil, err
	}
	return dir, s, nil
}

func readSkill(dir *os.Root, name string) (*common.Skill, error) {
	data, err := dir.ReadFile(common.SkillMainFile)
	if err != nil {
		return nil, err
	}
	content := string(data)
	first, _, _ := strings.Cut(content, "\n")
	header, ok := common.ExtractSkillHeader(content)
	if !ok || strings.TrimSpace(first) != "---" {
		return nil, fmt.Errorf("missing frontmatter for skill %q", name)
	}
	var meta struct{ Name, Description string }
	if err := yaml.Unmarshal([]byte(header), &meta); err != nil {
		return nil, err
	}
	if meta.Name == "" {
		header = "name: " + name + "\n" + header
	} else if meta.Name != name {
		return nil, fmt.Errorf("skill name %q does not match directory %q", meta.Name, name)
	}
	return &common.Skill{
		SkillHeader: common.SkillHeader{Name: name, Description: meta.Description, Frontmatter: header},
		Content:     content,
	}, nil
}

func (p *DirectoryProvider) open(ctx context.Context, name string) (*os.Root, *common.Skill, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	return openSkill(root, name)
}

func (p *DirectoryProvider) Load(ctx context.Context, name string) (*common.Skill, error) {
	dir, s, err := p.open(ctx, name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	err = fs.WalkDir(dir.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() && path != common.SkillMainFile {
			s.Files = append(s.Files, path)
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (p *DirectoryProvider) ReadFile(ctx context.Context, name, path string) ([]byte, error) {
	if !fs.ValidPath(path) || path == "." || strings.Contains(path, `\`) {
		return nil, fs.ErrInvalid
	}
	dir, _, err := p.open(ctx, name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return fs.ReadFile(dir.FS(), path)
}
