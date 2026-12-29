package tools

import (
	"fmt"
	"strings"

	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/util/logging"
)

const (
	InternalToolListAvailableSkills      = "list_available_skills"
	InternalToolLoadSkills               = "load_skills"
	InternalToolReadSpecifiedFileInSkill = "read_specified_file_in_skill"
	noSkills                             = "No skills are currently available."
)

func ListAvailableSkills() common.Tool {
	f := func(actx *common.AgentContext, _ map[string]any) common.ToolResult {
		if actx.SkillProvider == nil {
			return common.NewDefaultToolResult(noSkills)
		}
		headers, err := actx.SkillProvider.List(actx)
		if err != nil {
			logging.Errorf("Failed to list skills: %v", err)
			return common.NewDefaultToolResult("Failed to list skills.")
		}
		if len(headers) == 0 {
			return common.NewDefaultToolResult(noSkills)
		}
		result := make([]string, 0, len(headers))
		for _, h := range headers {
			text := h.Frontmatter
			if text == "" {
				text = fmt.Sprintf("name: %s\ndescription: %s", h.Name, h.Description)
			}
			result = append(result, text)
		}
		return common.NewDefaultToolResult(strings.Join(result, "\n\n"))
	}

	return &common.DefaultTool{
		ToolName:        InternalToolListAvailableSkills,
		ToolDescription: `List all available skills with their descriptions. This tool should be called when you need to discover what skills are available or when starting a task that might require specialized capabilities.`,
		ToolParameters:  common.NewToolParameters(),
		F:               f,
	}
}

func DisclosedSkillsCount(a map[string]any) int {
	skillNames, _ := a["skills"].([]any)
	return len(skillNames)
}

func DisclosedSkillsNames(a map[string]any) []string {
	skillNames, _ := a["skills"].([]any)
	result := make([]string, 0, len(skillNames))
	for _, sn := range skillNames {
		if name, ok := sn.(string); ok && name != "" {
			result = append(result, name)
		}
	}
	return result
}

func LoadSkills() common.Tool {
	f := func(actx *common.AgentContext, a map[string]any) common.ToolResult {
		if actx.SkillProvider == nil {
			return common.NewDefaultToolResult(noSkills)
		}
		names := DisclosedSkillsNames(a)
		if len(names) == 0 {
			return common.NewDefaultToolResult("skills parameter is missing or invalid.")
		}
		var result []string
		for _, name := range names {
			s, err := actx.SkillProvider.Load(actx, name)
			if err != nil {
				logging.Errorf("Failed to load skill %q: %v", name, err)
				result = append(result, fmt.Sprintf("Failed to load skill %q.", name))
				continue
			}
			text := "Skill: " + name + "\n\n" + s.Content
			if len(s.Files) > 0 {
				text += "\n\nAvailable files:\n- " + strings.Join(s.Files, "\n- ")
			}
			result = append(result, text)
		}
		return common.NewDefaultToolResult(strings.Join(result, "\n\n"))
	}

	return &common.DefaultTool{
		ToolName:        InternalToolLoadSkills,
		ToolDescription: `Load the instructions and relative resource paths for the chosen skills.`,
		ToolParameters: common.NewToolParameters(
			common.ToolProperty{Name: "skills", Type: "array", Items: &common.ToolProperty{Type: "string"}, Required: true},
		),
		F: f,
	}
}

func ReadSpecifiedFileInSkill() common.Tool {
	f := func(actx *common.AgentContext, a map[string]any) common.ToolResult {
		if actx.SkillProvider == nil {
			return common.NewDefaultToolResult(noSkills)
		}
		name, _ := a["skill"].(string)
		path, _ := a["path"].(string)
		if name == "" || path == "" {
			return common.NewDefaultToolResult("skill and path are required.")
		}
		result, err := actx.SkillProvider.ReadFile(actx, name, path)
		if err != nil {
			logging.Errorf("Failed to read skill file: %v", err)
			return common.NewDefaultToolResult("Failed to read file: check the skill name and relative path from load_skills.")
		}
		return common.NewDefaultToolResult(string(result))
	}

	return &common.DefaultTool{
		ToolName:        InternalToolReadSpecifiedFileInSkill,
		ToolDescription: `Read only a file referenced by a loaded skill. Use the skill name and the relative path listed by load_skills.`,
		ToolParameters: common.NewToolParameters(
			common.ToolProperty{Name: "skill", Type: "string", Required: true},
			common.ToolProperty{Name: "path", Type: "string", Required: true},
		),
		F: f,
	}
}
