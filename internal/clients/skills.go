package clients

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

const skillManagedMarker = "managed_by: kernmd"

//go:embed skillpacks/*/SKILL.md
var embeddedSkillFS embed.FS

type SkillPack struct {
	Name    string
	RelPath string
	Content []byte
}

func EmbeddedSkills() ([]SkillPack, error) {
	entries, err := fs.Glob(embeddedSkillFS, "skillpacks/*/SKILL.md")
	if err != nil {
		return nil, fmt.Errorf("glob embedded skills: %w", err)
	}
	slices.Sort(entries)
	packs := make([]SkillPack, 0, len(entries))
	for _, entry := range entries {
		data, err := embeddedSkillFS.ReadFile(entry)
		if err != nil {
			return nil, fmt.Errorf("read embedded skill %q: %w", entry, err)
		}
		dir := path.Base(path.Dir(entry))
		if strings.TrimSpace(dir) == "" || len(data) == 0 {
			return nil, fmt.Errorf("invalid embedded skill %q", entry)
		}
		packs = append(packs, SkillPack{
			Name:    dir,
			RelPath: path.Join(dir, "SKILL.md"),
			Content: data,
		})
	}
	return packs, nil
}
