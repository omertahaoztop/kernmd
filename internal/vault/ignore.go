package vault

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

type ignoreRule struct {
	negate bool
	re     *regexp.Regexp
	dirRe  *regexp.Regexp
}

type ignoreMatcher struct {
	rules       []ignoreRule
	hasNegation bool
}

func loadIgnoreMatcher(vaultRoot string) (*ignoreMatcher, error) {
	m := &ignoreMatcher{}
	// Default exclusions applied even when .kernignore is absent.
	m.addLine(".git/")
	m.addLine("node_modules/")

	ignorePath := filepath.Join(vaultRoot, ".kernignore")
	info, err := os.Lstat(ignorePath)
	if err != nil {
		if os.IsNotExist(err) {
			return m, nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(ignorePath)
		if err != nil || !isWithinRoot(vaultRoot, resolved) {
			return nil, ErrPathEscape
		}
	}

	data, err := os.ReadFile(ignorePath)
	if err != nil {
		if os.IsNotExist(err) {
			return m, nil
		}
		return nil, err
	}

	for _, line := range strings.Split(string(data), "\n") {
		m.addLine(line)
	}
	return m, nil
}

func (m *ignoreMatcher) addLine(raw string) {
	line := strings.TrimSuffix(raw, "\r")
	line = trimTrailingUnescapedSpaces(line)
	if line == "" {
		return
	}
	if strings.HasPrefix(line, "#") {
		return
	}

	negate := false
	if strings.HasPrefix(line, "!") {
		negate = true
		line = line[1:]
	}
	if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
		line = line[1:]
	}
	if line == "" {
		return
	}

	dirOnly := false
	if strings.HasSuffix(line, "/") {
		dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if line == "" {
		return
	}

	anchored := false
	if strings.HasPrefix(line, "/") {
		anchored = true
		line = strings.TrimLeft(line, "/")
	} else if strings.Contains(line, "/") {
		anchored = true
	}
	if line == "" {
		return
	}

	bodyRe := globToRegex(line)
	var fileExpr, dirExpr string
	if anchored {
		if dirOnly {
			dirExpr = `^` + bodyRe + `(?:$|/)`
			fileExpr = `^` + bodyRe + `/`
		} else {
			dirExpr = `^` + bodyRe + `(?:$|/)`
			fileExpr = `^` + bodyRe + `(?:$|/)`
		}
	} else {
		if dirOnly {
			dirExpr = `(?:^|/)` + bodyRe + `(?:$|/)`
			fileExpr = `(?:^|/)` + bodyRe + `/`
		} else {
			dirExpr = `(?:^|/)` + bodyRe + `(?:$|/)`
			fileExpr = `(?:^|/)` + bodyRe + `(?:$|/)`
		}
	}

	re, err := regexp.Compile(fileExpr)
	if err != nil {
		return
	}
	dirRe, err := regexp.Compile(dirExpr)
	if err != nil {
		return
	}

	if negate {
		m.hasNegation = true
	}
	m.rules = append(m.rules, ignoreRule{
		negate: negate,
		re:     re,
		dirRe:  dirRe,
	})
}

func (m *ignoreMatcher) Match(relPath string, isDir bool) bool {
	if m == nil || len(m.rules) == 0 {
		return false
	}
	clean := strings.TrimPrefix(path.Clean(strings.ReplaceAll(relPath, "\\", "/")), "./")
	ignored := false
	for _, r := range m.rules {
		var matched bool
		if isDir {
			matched = r.dirRe.MatchString(clean)
		} else {
			matched = r.re.MatchString(clean)
		}
		if matched {
			ignored = !r.negate
		}
	}
	return ignored
}

func trimTrailingUnescapedSpaces(s string) string {
	for len(s) > 0 && s[len(s)-1] == ' ' {
		if len(s) >= 2 && s[len(s)-2] == '\\' {
			s = s[:len(s)-2] + " "
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

func globToRegex(pattern string) string {
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '\\':
			if i+1 < len(pattern) {
				i++
				b.WriteString(regexp.QuoteMeta(string(pattern[i])))
			} else {
				b.WriteString(`\\`)
			}
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				// Handle **/, /**/, /**, and standalone **
				hasLeadingSlash := i > 0 && pattern[i-1] == '/'
				hasTrailingSlash := i+2 < len(pattern) && pattern[i+2] == '/'
				if hasLeadingSlash && hasTrailingSlash {
					b.WriteString(`(?:.*/)?`)
					i += 2
				} else if hasTrailingSlash {
					b.WriteString(`(?:.*/)?`)
					i += 2
				} else {
					b.WriteString(`.*`)
					i++
				}
			} else {
				b.WriteString(`[^/]*`)
			}
		case '?':
			b.WriteString(`[^/]`)
		case '[':
			end := strings.IndexByte(pattern[i+1:], ']')
			if end == -1 {
				b.WriteString(`\[`)
				continue
			}
			cls := pattern[i+1 : i+1+end]
			if strings.HasPrefix(cls, "!") {
				cls = "^" + cls[1:]
			}
			b.WriteByte('[')
			b.WriteString(cls)
			b.WriteByte(']')
			i = i + 1 + end
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}
