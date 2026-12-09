package doctor

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	secretPattern      = regexp.MustCompile(`(?i)\b(passw(?:or)?d|secret|api[_-]?key|token|private[_-]?key|parola)\b\s*[:=]\s*(\S+)`)
	secretAllowPattern = regexp.MustCompile(`(?i)^(?:[~/<$]|vault\b|redmine\b|-{1,2}$|\.\.\.$)`)
)

// ScanSecrets scans raw note content line-by-line for secret-like key/value
// pairs while ignoring known reference patterns (vault, Redmine, paths, env vars).
// Matched secret values are never included in returned issue messages.
func ScanSecrets(relPath, content string) []Issue {
	if content == "" {
		return nil
	}

	normalized := strings.TrimSuffix(content, "\n")
	lines := strings.Split(normalized, "\n")
	var issues []Issue

	for idx, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r")
		matches := secretPattern.FindAllStringSubmatch(line, -1)
		for _, match := range matches {
			if len(match) < 3 {
				continue
			}

			key := match[1]
			val := strings.Trim(match[2], "\"'`")
			if val == "" || secretAllowPattern.MatchString(val) {
				continue
			}

			issues = append(issues, Issue{
				Severity: "warning",
				Category: "secret",
				Path:     relPath,
				Line:     idx + 1,
				Message:  fmt.Sprintf("secret-like value for %s; use a reference (e.g. vault kv get ...)", key),
			})
		}
	}

	return issues
}
