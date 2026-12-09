package vault

import (
	"path"
	"strings"
	"unicode"
)

// EffectiveVisibility resolves the note's effective visibility ("public", "internal",
// or "private"). Notes marked private or stored under a sensitive directory always
// resolve to "private", using Turkish-aware case and diacritic folding.
func EffectiveVisibility(relPath string, meta Metadata, sensitiveDirs []string) string {
	vis := strings.ToLower(strings.TrimSpace(meta.Visibility))
	if vis == "private" {
		return "private"
	}

	if isInSensitiveDir(relPath, sensitiveDirs) {
		return "private"
	}

	if vis == "public" {
		return "public"
	}
	return "internal"
}

// EffectiveTrust resolves the note's effective trust ("untrusted" or "trusted").
func EffectiveTrust(meta Metadata) string {
	if foldTurkish(strings.TrimSpace(meta.Trust)) == "untrusted" ||
		foldTurkish(strings.TrimSpace(meta.Kind)) == "untrusted" {
		return "untrusted"
	}
	return "trusted"
}

func isInSensitiveDir(relPath string, sensitiveDirs []string) bool {
	if len(sensitiveDirs) == 0 {
		return false
	}

	slash := path.Clean(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"))
	dir := path.Dir(slash)
	if dir == "." || dir == "/" {
		return false
	}

	foldedDir := foldTurkish(dir)
	dirSegs := strings.Split(foldedDir, "/")

	for _, rawSD := range sensitiveDirs {
		sd := strings.Trim(strings.TrimSpace(strings.ReplaceAll(rawSD, "\\", "/")), "/")
		if sd == "" {
			continue
		}
		foldedSD := foldTurkish(sd)
		if strings.Contains(foldedSD, "/") {
			if foldedDir == foldedSD ||
				strings.HasPrefix(foldedDir, foldedSD+"/") ||
				strings.Contains("/"+foldedDir+"/", "/"+foldedSD+"/") {
				return true
			}
			continue
		}
		for _, seg := range dirSegs {
			if seg == foldedSD {
				return true
			}
		}
	}
	return false
}

func foldTurkish(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case 'İ', 'I', 'ı', 'i':
			b.WriteByte('i')
		case 'Ç', 'ç':
			b.WriteByte('c')
		case 'Ğ', 'ğ':
			b.WriteByte('g')
		case 'Ö', 'ö':
			b.WriteByte('o')
		case 'Ş', 'ş':
			b.WriteByte('s')
		case 'Ü', 'ü':
			b.WriteByte('u')
		default:
			if unicode.Is(unicode.Mn, r) {
				continue
			}
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}
