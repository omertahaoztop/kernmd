package clients

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

type ClientName string

const (
	ClientAgy    ClientName = "agy"
	ClientOMP    ClientName = "omp"
	ClientClaude ClientName = "claude"
	ClientCodex  ClientName = "codex"
)

type AdapterSpec struct {
	Name              ClientName        `json:"name"`
	ConfigRelPath     string            `json:"config_rel_path"`
	HooksRelPath      string            `json:"hooks_rel_path"`
	SkillsRelDir      string            `json:"skills_rel_dir"`
	ConfigFormat      string            `json:"config_format"`
	DefaultCharBudget int               `json:"default_char_budget"`
	ToolMap           map[string]string `json:"tool_map"`
}

var clientRegistry = map[ClientName]AdapterSpec{
	ClientAgy: {
		Name:              ClientAgy,
		ConfigRelPath:     ".gemini/settings.json",
		HooksRelPath:      ".gemini/settings.json",
		SkillsRelDir:      ".gemini/skills",
		ConfigFormat:      "json",
		DefaultCharBudget: 8000,
		ToolMap: map[string]string{
			"grep":  "grep_search",
			"glob":  "find_by_name",
			"shell": "run_command",
			"read":  "read_file",
			"edit":  "edit_file",
			"write": "write_file",
		},
	},
	ClientOMP: {
		Name:              ClientOMP,
		ConfigRelPath:     ".omp/settings.json",
		HooksRelPath:      ".omp/settings.json",
		SkillsRelDir:      ".omp/skills",
		ConfigFormat:      "json",
		DefaultCharBudget: 8000,
		ToolMap: map[string]string{
			"grep":  "grep",
			"glob":  "find",
			"shell": "bash",
			"read":  "read",
			"edit":  "edit",
			"write": "write",
		},
	},
	ClientClaude: {
		Name:              ClientClaude,
		ConfigRelPath:     ".claude/settings.json",
		HooksRelPath:      ".claude/settings.json",
		SkillsRelDir:      ".claude/skills",
		ConfigFormat:      "json",
		DefaultCharBudget: 8000,
		ToolMap: map[string]string{
			"grep":  "Grep",
			"glob":  "Glob",
			"shell": "Bash",
			"read":  "Read",
			"edit":  "Edit",
			"write": "Write",
		},
	},
	ClientCodex: {
		Name:              ClientCodex,
		ConfigRelPath:     ".codex/config.toml",
		HooksRelPath:      ".codex/config.toml",
		SkillsRelDir:      ".agents/skills",
		ConfigFormat:      "toml",
		DefaultCharBudget: 5000,
		ToolMap: map[string]string{
			"grep":  "grep",
			"glob":  "glob",
			"shell": "shell",
			"read":  "read_file",
			"edit":  "apply_patch",
			"write": "write_file",
		},
	},
}

func SupportedClients() []ClientName {
	return []ClientName{ClientAgy, ClientOMP, ClientClaude, ClientCodex}
}

func GetAdapter(name ClientName) (AdapterSpec, error) {
	normalized := ClientName(strings.ToLower(strings.TrimSpace(string(name))))
	spec, ok := clientRegistry[normalized]
	if !ok {
		return AdapterSpec{}, fmt.Errorf("unsupported client %q (supported: %s)", name, strings.Join(clientNamesStrings(), ", "))
	}
	spec.ToolMap = maps.Clone(spec.ToolMap)
	return spec, nil
}

func clientNamesStrings() []string {
	supported := SupportedClients()
	out := make([]string, len(supported))
	for i, c := range supported {
		out[i] = string(c)
	}
	slices.Sort(out)
	return out
}
