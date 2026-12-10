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
	HooksSupported    bool              `json:"hooks_supported"`
	DefaultCharBudget int               `json:"default_char_budget"`
	ToolMap           map[string]string `json:"tool_map"`
	WorkflowNotes     []string          `json:"workflow_notes,omitempty"`
}

var clientRegistry = map[ClientName]AdapterSpec{
	ClientAgy: {
		Name:              ClientAgy,
		ConfigRelPath:     ".gemini/config/mcp_config.json",
		HooksRelPath:      ".gemini/config/hooks.json",
		SkillsRelDir:      ".gemini/config/skills",
		ConfigFormat:      "json",
		HooksSupported:    true,
		DefaultCharBudget: 8000,
		ToolMap: map[string]string{
			"grep":  "grep_search",
			"glob":  "find_by_name",
			"shell": "run_command",
			"read":  "read_file",
			"edit":  "edit_file",
			"write": "write_file",
		},
		WorkflowNotes: []string{
			"MCP is configured in ~/.gemini/config/mcp_config.json and lifecycle hooks in ~/.gemini/config/hooks.json.",
			"For cross-project capture and recall habits, add rules to ~/.gemini/config/AGENTS.md.",
		},
	},
	ClientOMP: {
		Name:              ClientOMP,
		ConfigRelPath:     ".omp/agent/mcp.json",
		HooksRelPath:      "",
		SkillsRelDir:      ".omp/agent/skills",
		ConfigFormat:      "json",
		HooksSupported:    false,
		DefaultCharBudget: 8000,
		ToolMap: map[string]string{
			"grep":  "grep",
			"glob":  "glob",
			"shell": "bash",
			"read":  "read",
			"edit":  "edit",
			"write": "write",
		},
		WorkflowNotes: []string{
			"omp loads MCP servers from ~/.omp/agent/mcp.json and skills from ~/.omp/agent/skills/; it does not read settings.json hooks.",
			"For automatic capture and recall workflows, add rules to ~/.omp/agent/AGENTS.md or a TypeScript extension under ~/.omp/agent/extensions/.",
		},
	},
	ClientClaude: {
		Name:              ClientClaude,
		ConfigRelPath:     ".claude/settings.json",
		HooksRelPath:      ".claude/settings.json",
		SkillsRelDir:      ".claude/skills",
		ConfigFormat:      "json",
		HooksSupported:    true,
		DefaultCharBudget: 8000,
		ToolMap: map[string]string{
			"grep":  "Grep",
			"glob":  "Glob",
			"shell": "Bash",
			"read":  "Read",
			"edit":  "Edit",
			"write": "Write",
		},
		WorkflowNotes: []string{
			"Hooks trigger automatically inside registered vaults or when targeting registered vault paths (set KERNMD_SKIP=1 to silence).",
			"For cross-project capture and recall habits, add rules to ~/.claude/CLAUDE.md.",
		},
	},
	ClientCodex: {
		Name:              ClientCodex,
		ConfigRelPath:     ".codex/config.toml",
		HooksRelPath:      "",
		SkillsRelDir:      ".agents/skills",
		ConfigFormat:      "toml",
		HooksSupported:    false,
		DefaultCharBudget: 5000,
		ToolMap: map[string]string{
			"grep":  "grep",
			"glob":  "glob",
			"shell": "shell",
			"read":  "read_file",
			"edit":  "apply_patch",
			"write": "write_file",
		},
		WorkflowNotes: []string{
			"codex loads MCP servers from ~/.codex/config.toml and skills from ~/.agents/skills/; hooks are not configured in config.toml.",
			"For automatic capture and recall workflows, add rules to ~/.codex/AGENTS.md.",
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
	spec.WorkflowNotes = slices.Clone(spec.WorkflowNotes)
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
