package doctor

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	secretPattern      = regexp.MustCompile(`(?i)\b(passw(?:or)?d|secret|api[_-]?key|token|private[_-]?key|parola)\b\s*[:=]\s*(\S+)`)
	secretAllowPattern = regexp.MustCompile(`(?i)^(?:[~/<$]|vault\b|redmine\b|-{1,2}$|\.\.\.$)`)
	pemHeaderPattern   = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9 ]* )?(?:PRIVATE KEY|PGP PRIVATE KEY BLOCK)-----`)
	providerTokPattern = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{20,}|sk-(?:proj-|ant-)?[A-Za-z0-9_-]{20,}|xox[baprs]-[A-Za-z0-9-]{16,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{35}|hvs\.[A-Za-z0-9_-]{20,})\b`)
	basicAuthPattern   = regexp.MustCompile(`(?i)\bauthorization\s*:\s*basic\s+[A-Za-z0-9+/=]{12,}`)
	urlCredsPattern    = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://([^/\s:@]*):([^/\s@]+)@`)
	urlCredAllowPair   = regexp.MustCompile(`(?i)^(?:|user|username|example|demo|placeholder|your[_-]?user):(?:pass|password|token|secret|example|demo|placeholder|<[^>]+>|xxx+)$`)
)

// ScanSecrets scans raw note content line-by-line for secret-like key/value
// pairs, PEM private key blocks, provider tokens, and HTTP Basic credentials.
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
		lineNo := idx + 1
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
				Line:     lineNo,
				Message:  fmt.Sprintf("secret-like value for %s; use a reference (e.g. vault kv get ...)", key),
			})
		}

		if pemHeaderPattern.MatchString(line) {
			issues = append(issues, Issue{
				Severity: "warning",
				Category: "secret",
				Path:     relPath,
				Line:     lineNo,
				Message:  "PEM/PGP private key header detected; store keys outside the vault",
			})
		}

		if providerTokPattern.MatchString(line) {
			issues = append(issues, Issue{
				Severity: "warning",
				Category: "secret",
				Path:     relPath,
				Line:     lineNo,
				Message:  "provider API token pattern detected; use a secret manager reference",
			})
		}

		if basicAuthPattern.MatchString(line) {
			issues = append(issues, Issue{
				Severity: "warning",
				Category: "secret",
				Path:     relPath,
				Line:     lineNo,
				Message:  "HTTP Basic Authorization header detected; remove inline credentials",
			})
		}

		for _, cred := range urlCredsPattern.FindAllStringSubmatch(line, -1) {
			if len(cred) < 3 {
				continue
			}
			pair := cred[1] + ":" + cred[2]
			if urlCredAllowPair.MatchString(pair) {
				continue
			}
			issues = append(issues, Issue{
				Severity: "warning",
				Category: "secret",
				Path:     relPath,
				Line:     lineNo,
				Message:  "inline URL credentials detected; remove user:password from URL",
			})
		}
	}

	return issues
}
