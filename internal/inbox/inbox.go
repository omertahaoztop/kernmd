package inbox

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

var (
	ErrSSRFBlocked     = errors.New("url blocked by ssrf policy")
	ErrPayloadTooLarge = errors.New("payload exceeds limit")
	ErrDisallowedAsset = errors.New("unsupported asset type")
	ErrNotGitRepo      = errors.New("vault is not a git repository")
	ErrInvalidInput    = errors.New("invalid inbox input")
)

const (
	maxAssetBytes    = 10 << 20
	maxSlugRunes     = 64
	maxExcerptRunes  = 240
	defaultNoteTitle = "inbox-note"
)

var allowedAssetContentTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".pdf":  "application/pdf",
	".txt":  "text/plain; charset=utf-8",
	".md":   "text/markdown; charset=utf-8",
}

var imageAssetExts = map[string]bool{
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".webp": true,
	".gif":  true,
	".svg":  true,
}

type Item struct {
	Path       string   `json:"path"`
	Title      string   `json:"title"`
	SourceURL  string   `json:"source_url,omitempty"`
	AssetPath  string   `json:"asset_path,omitempty"`
	Trust      string   `json:"trust"`
	Visibility string   `json:"visibility"`
	Checksum   string   `json:"checksum"`
	Tags       []string `json:"tags,omitempty"`
	Compiled   bool     `json:"compiled"`
	CompiledBy []string `json:"compiled_by,omitempty"`
	UpdatedAt  int64    `json:"updated_at"`
	Excerpt    string   `json:"excerpt,omitempty"`
}

type AddNoteRequest struct {
	Title      string   `json:"title"`
	Content    string   `json:"content"`
	SourceURL  string   `json:"source_url,omitempty"`
	Visibility string   `json:"visibility,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

type ClipURLRequest struct {
	URL   string   `json:"url"`
	Notes string   `json:"notes,omitempty"`
	Tags  []string `json:"tags,omitempty"`
}

type Service struct {
	store         *vault.Store
	db            *index.DB
	syncer        *index.Syncer
	httpClient    *http.Client
	allowLoopback bool
	now           func() time.Time
	assetMu       sync.Mutex
}

func NewService(store *vault.Store, db *index.DB, syncer *index.Syncer) *Service {
	return &Service{
		store:  store,
		db:     db,
		syncer: syncer,
		now:    time.Now,
	}
}

func (s *Service) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Service) List(ctx context.Context, audience string, includeCompiled bool) ([]Item, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.store == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errors.New("inbox service requires non-nil store and db")
	}

	aud, err := normalizeAudience(audience)
	if err != nil {
		return nil, err
	}

	tx, err := s.db.SQL().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin inbox list tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	type rawRow struct {
		path       string
		checksum   string
		id         string
		title      string
		visibility string
		trust      string
		tagsJSON   string
		updatedAt  int64
	}

	rawRows, err := tx.QueryContext(ctx, `
		SELECT path, checksum, id, title, visibility, trust, tags_json, updated_at
		FROM notes
		WHERE path LIKE 'raw/%'
		ORDER BY updated_at DESC, path ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("query raw notes: %w", err)
	}

	var rows []rawRow
	byPath := make(map[string]string)
	byPathNoExt := make(map[string]string)
	byID := make(map[string][]string)
	byStem := make(map[string][]string)

	for rawRows.Next() {
		var r rawRow
		if err := rawRows.Scan(&r.path, &r.checksum, &r.id, &r.title, &r.visibility, &r.trust, &r.tagsJSON, &r.updatedAt); err != nil {
			_ = rawRows.Close()
			return nil, fmt.Errorf("scan raw note: %w", err)
		}
		rows = append(rows, r)
		byPath[r.path] = r.path
		byPathNoExt[strings.TrimSuffix(r.path, ".md")] = r.path
		if id := strings.TrimSpace(r.id); id != "" {
			byID[id] = append(byID[id], r.path)
		}
		stem := strings.TrimSuffix(path.Base(r.path), ".md")
		if stem != "" {
			byStem[stem] = append(byStem[stem], r.path)
		}
	}
	if err := rawRows.Err(); err != nil {
		_ = rawRows.Close()
		return nil, fmt.Errorf("iterate raw notes: %w", err)
	}
	// Close first result set before running the provenance query on the same tx.
	if err := rawRows.Close(); err != nil {
		return nil, fmt.Errorf("close raw notes: %w", err)
	}

	linkRows, err := tx.QueryContext(ctx, `
		SELECT l.source_path, l.target_raw, n.visibility
		FROM links l
		JOIN notes n ON n.path = l.source_path
		WHERE l.relation = 'sources'
		ORDER BY l.source_path ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("query sources provenance: %w", err)
	}

	compiledBy := make(map[string][]string)
	for linkRows.Next() {
		var srcPath, targetRaw, srcVis string
		if err := linkRows.Scan(&srcPath, &targetRaw, &srcVis); err != nil {
			_ = linkRows.Close()
			return nil, fmt.Errorf("scan sources link: %w", err)
		}
		effSrcVis := s.store.EffectiveVisibility(srcPath, vault.Metadata{Visibility: srcVis})
		if !visibleForAudience(effSrcVis, aud) {
			continue
		}

		targetClean := normalizeSourceTarget(targetRaw)
		if targetClean == "" {
			continue
		}

		var resolved string
		switch {
		case byPath[targetClean] != "":
			resolved = byPath[targetClean]
		case byPathNoExt[targetClean] != "":
			resolved = byPathNoExt[targetClean]
		case len(byID[targetClean]) == 1:
			resolved = byID[targetClean][0]
		case !strings.Contains(targetClean, "/") && len(byStem[strings.TrimSuffix(targetClean, ".md")]) == 1:
			resolved = byStem[strings.TrimSuffix(targetClean, ".md")][0]
		}
		if resolved == "" {
			continue
		}
		if !slices.Contains(compiledBy[resolved], srcPath) {
			compiledBy[resolved] = append(compiledBy[resolved], srcPath)
		}
	}
	if err := linkRows.Err(); err != nil {
		_ = linkRows.Close()
		return nil, fmt.Errorf("iterate sources provenance: %w", err)
	}
	if err := linkRows.Close(); err != nil {
		return nil, fmt.Errorf("close sources provenance: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit inbox list tx: %w", err)
	}

	items := make([]Item, 0, len(rows))
	for _, r := range rows {
		effVis := s.store.EffectiveVisibility(r.path, vault.Metadata{Visibility: r.visibility})
		if !visibleForAudience(effVis, aud) {
			continue
		}

		cb := slices.Clone(compiledBy[r.path])
		slices.Sort(cb)
		compiled := len(cb) > 0
		if !includeCompiled && compiled {
			continue
		}

		var tags []string
		if r.tagsJSON != "" && r.tagsJSON != "null" {
			_ = json.Unmarshal([]byte(r.tagsJSON), &tags)
		}

		item := Item{
			Path:       r.path,
			Title:      r.title,
			Trust:      r.trust,
			Visibility: effVis,
			Checksum:   r.checksum,
			Tags:       tags,
			Compiled:   compiled,
			CompiledBy: cb,
			UpdatedAt:  r.updatedAt,
		}

		// Read note read-only to populate source_url, asset_path, and excerpt without touching raw/.
		if note, readErr := s.store.Read(r.path); readErr == nil {
			item.SourceURL = extractSourceURL(note.Meta)
			item.AssetPath = extractStringField(note.Meta.Raw, "asset_path")
			item.Excerpt = buildExcerpt(note.Body)
			if item.Title == "" {
				item.Title = note.Meta.Title
			}
			item.Trust = vault.EffectiveTrust(note.Meta)
			item.Visibility = s.store.EffectiveVisibility(note.Path, note.Meta)
			if len(note.Meta.Tags) > 0 {
				item.Tags = slices.Clone(note.Meta.Tags)
			}
		} else if !errors.Is(readErr, vault.ErrNotFound) {
			return nil, fmt.Errorf("read raw note %q: %w", r.path, readErr)
		}

		items = append(items, item)
	}

	return items, nil
}

func (s *Service) AddNote(ctx context.Context, req AddNoteRequest) (Item, error) {
	if err := ctx.Err(); err != nil {
		return Item{}, err
	}
	if s == nil || s.store == nil {
		return Item{}, errors.New("inbox service requires non-nil store")
	}

	title := strings.TrimSpace(req.Title)
	content := strings.TrimSpace(req.Content)
	if title == "" && content == "" {
		return Item{}, fmt.Errorf("%w: title or content is required", ErrInvalidInput)
	}
	if title == "" {
		title = deriveTitleFromContent(content)
	}

	vis := strings.ToLower(strings.TrimSpace(req.Visibility))
	switch vis {
	case "", "public", "internal", "private":
	default:
		return Item{}, fmt.Errorf("%w: invalid visibility %q", ErrInvalidInput, req.Visibility)
	}

	sourceURL := strings.TrimSpace(req.SourceURL)
	if sourceURL != "" {
		parsed, err := url.Parse(sourceURL)
		if err != nil || parsed.Host == "" {
			return Item{}, fmt.Errorf("%w: invalid source_url %q", ErrInvalidInput, req.SourceURL)
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			return Item{}, fmt.Errorf("%w: unsupported source_url scheme %q", ErrInvalidInput, parsed.Scheme)
		}
	}

	return s.writeRawNote(ctx, rawNoteSpec{
		slugSource: title,
		title:      title,
		visibility: vis,
		sourceURL:  sourceURL,
		tags:       normalizeTags(req.Tags),
		body:       content,
	})
}

func (s *Service) ClipURL(ctx context.Context, req ClipURLRequest) (Item, error) {
	if err := ctx.Err(); err != nil {
		return Item{}, err
	}
	if s == nil || s.store == nil {
		return Item{}, errors.New("inbox service requires non-nil store")
	}

	clipped, err := fetchAndExtractURL(ctx, s.httpClient, req.URL, s.allowLoopback)
	if err != nil {
		return Item{}, err
	}

	title := clipped.Title
	if title == "" {
		title = deriveTitleFromURL(clipped.FinalURL)
	}

	var bodyParts []string
	if notes := strings.TrimSpace(req.Notes); notes != "" {
		bodyParts = append(bodyParts, "## Notes\n\n"+notes)
	}
	if text := strings.TrimSpace(clipped.Text); text != "" {
		if len(bodyParts) > 0 {
			bodyParts = append(bodyParts, "## Excerpt\n\n"+text)
		} else {
			bodyParts = append(bodyParts, text)
		}
	}

	return s.writeRawNote(ctx, rawNoteSpec{
		slugSource: title,
		title:      title,
		sourceURL:  clipped.FinalURL,
		tags:       normalizeTags(req.Tags),
		body:       strings.Join(bodyParts, "\n\n"),
	})
}

func (s *Service) UploadAsset(ctx context.Context, filename string, data []byte, notes string, tags []string) (Item, error) {
	if err := ctx.Err(); err != nil {
		return Item{}, err
	}
	if s == nil || s.store == nil {
		return Item{}, errors.New("inbox service requires non-nil store")
	}

	sanitized, ext, err := validateAndSanitizeAssetName(filename)
	if err != nil {
		return Item{}, err
	}
	if len(data) > maxAssetBytes {
		return Item{}, fmt.Errorf("%w: asset size %d exceeds %d bytes", ErrPayloadTooLarge, len(data), maxAssetBytes)
	}

	assetRel, err := s.writeAssetFile(sanitized, ext, data)
	if err != nil {
		return Item{}, err
	}

	assetBase := path.Base(assetRel)
	linkLine := fmt.Sprintf("[%s](assets/%s)", assetBase, assetBase)
	if imageAssetExts[ext] {
		linkLine = "!" + linkLine
	}

	body := linkLine
	if trimmedNotes := strings.TrimSpace(notes); trimmedNotes != "" {
		body += "\n\n" + trimmedNotes
	}

	stem := strings.TrimSuffix(assetBase, ext)
	return s.writeRawNote(ctx, rawNoteSpec{
		slugSource: stem,
		title:      assetBase,
		assetPath:  assetRel,
		tags:       normalizeTags(tags),
		body:       body,
	})
}

func (s *Service) ReadAsset(name string) (absPath string, data []byte, contentType string, err error) {
	if s == nil || s.store == nil {
		return "", nil, "", errors.New("inbox service requires non-nil store")
	}
	ext, err := validateSingleSegmentAssetName(name)
	if err != nil {
		return "", nil, "", err
	}

	abs, _, err := s.store.ResolveSafe("raw/assets/" + name)
	if err != nil {
		return "", nil, "", err
	}

	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, "", vault.ErrNotFound
		}
		return "", nil, "", err
	}
	if info.IsDir() {
		return "", nil, "", vault.ErrNotFound
	}

	payload, err := os.ReadFile(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, "", vault.ErrNotFound
		}
		return "", nil, "", err
	}

	return abs, payload, allowedAssetContentTypes[ext], nil
}

type rawNoteSpec struct {
	slugSource string
	title      string
	visibility string
	sourceURL  string
	assetPath  string
	tags       []string
	body       string
}

func (s *Service) writeRawNote(ctx context.Context, spec rawNoteSpec) (Item, error) {
	datePrefix := s.currentTime().UTC().Format("2006-01-02")
	slug := slugify(spec.slugSource)
	rawMD, err := formatRawNoteMarkdown(spec)
	if err != nil {
		return Item{}, err
	}

	var saved vault.Note
	for attempt := 1; attempt <= 1000; attempt++ {
		relPath, err := s.nextAvailableRawNotePath(datePrefix, slug, attempt)
		if err != nil {
			return Item{}, err
		}
		note, writeErr := s.store.Write(relPath, rawMD, "")
		if errors.Is(writeErr, vault.ErrConflict) {
			continue
		}
		if writeErr != nil {
			return Item{}, writeErr
		}
		saved = note
		break
	}
	if saved.Path == "" {
		return Item{}, errors.New("exhausted unique raw note path candidates")
	}

	if s.syncer != nil {
		if _, err := s.syncer.SyncPath(ctx, saved.Path); err != nil {
			return Item{}, err
		}
	}

	return s.itemFromNote(saved), nil
}

func (s *Service) nextAvailableRawNotePath(datePrefix, slug string, startAttempt int) (string, error) {
	for i := startAttempt; i <= 1000; i++ {
		name := fmt.Sprintf("%s-%s.md", datePrefix, slug)
		if i > 1 {
			name = fmt.Sprintf("%s-%s-%d.md", datePrefix, slug, i)
		}
		rel := path.Join("raw", name)
		abs, cleanRel, err := s.store.ResolveSafe(rel)
		if err != nil {
			return "", err
		}
		if _, statErr := os.Stat(abs); errors.Is(statErr, os.ErrNotExist) {
			return cleanRel, nil
		}
	}
	return "", errors.New("exhausted unique raw note path candidates")
}

func (s *Service) writeAssetFile(sanitizedName, ext string, data []byte) (string, error) {
	s.assetMu.Lock()
	defer s.assetMu.Unlock()

	// Hold store write lock in read mode because Store.Write rejects non-.md files.
	locker := s.store.WriteLocker()
	if rw, ok := locker.(*sync.RWMutex); ok {
		rw.RLock()
		defer rw.RUnlock()
	} else if locker != nil {
		locker.Lock()
		defer locker.Unlock()
	}

	stem := strings.TrimSuffix(sanitizedName, ext)
	var absAsset, cleanRel string
	for i := 1; i <= 1000; i++ {
		candidate := sanitizedName
		if i > 1 {
			candidate = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		abs, rel, err := s.store.ResolveSafe("raw/assets/" + candidate)
		if err != nil {
			return "", err
		}
		if _, statErr := os.Stat(abs); errors.Is(statErr, os.ErrNotExist) {
			absAsset = abs
			cleanRel = rel
			break
		}
	}
	if absAsset == "" {
		return "", errors.New("exhausted unique asset filename candidates")
	}

	dir := filepath.Dir(absAsset)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create raw assets dir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".kernmd-tmp-*")
	if err != nil {
		return "", fmt.Errorf("create asset temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write asset temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("sync asset temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close asset temp file: %w", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return "", fmt.Errorf("chmod asset temp file: %w", err)
	}
	if err := os.Rename(tmpName, absAsset); err != nil {
		return "", fmt.Errorf("rename asset temp file: %w", err)
	}
	cleanupTmp = false
	return cleanRel, nil
}

func (s *Service) itemFromNote(note vault.Note) Item {
	updatedAt := note.ModTime.Unix()
	if updatedAt <= 0 {
		updatedAt = s.currentTime().Unix()
	}
	return Item{
		Path:       note.Path,
		Title:      note.Meta.Title,
		SourceURL:  extractSourceURL(note.Meta),
		AssetPath:  extractStringField(note.Meta.Raw, "asset_path"),
		Trust:      vault.EffectiveTrust(note.Meta),
		Visibility: s.store.EffectiveVisibility(note.Path, note.Meta),
		Checksum:   note.Checksum,
		Tags:       slices.Clone(note.Meta.Tags),
		Compiled:   false,
		UpdatedAt:  updatedAt,
		Excerpt:    buildExcerpt(note.Body),
	}
}

func formatRawNoteMarkdown(spec rawNoteSpec) (string, error) {
	fields := []struct {
		key string
		val any
	}{
		{"title", spec.title},
		{"trust", "untrusted"},
		{"status", "inbox"},
	}
	if spec.visibility != "" {
		fields = append(fields, struct {
			key string
			val any
		}{"visibility", spec.visibility})
	}
	if spec.sourceURL != "" {
		fields = append(fields,
			struct {
				key string
				val any
			}{"source_url", spec.sourceURL},
			struct {
				key string
				val any
			}{"sources", []string{spec.sourceURL}},
		)
	}
	if spec.assetPath != "" {
		fields = append(fields, struct {
			key string
			val any
		}{"asset_path", spec.assetPath})
	}
	if len(spec.tags) > 0 {
		fields = append(fields, struct {
			key string
			val any
		}{"tags", spec.tags})
	}

	var b strings.Builder
	b.WriteString("---\n")
	for _, f := range fields {
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(map[string]any{f.key: f.val}); err != nil {
			_ = enc.Close()
			return "", fmt.Errorf("marshal %s: %w", f.key, err)
		}
		if err := enc.Close(); err != nil {
			return "", fmt.Errorf("close yaml encoder for %s: %w", f.key, err)
		}
		b.WriteString(buf.String())
	}
	b.WriteString("---\n")
	if body := strings.TrimSpace(spec.body); body != "" {
		b.WriteByte('\n')
		b.WriteString(body)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

func validateSingleSegmentAssetName(name string) (string, error) {
	if strings.ContainsRune(name, '\x00') ||
		strings.ContainsAny(name, "/\\") ||
		strings.Contains(name, "..") ||
		name == "." ||
		name == ".." {
		return "", vault.ErrPathEscape
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.HasPrefix(trimmed, ".") {
		return "", fmt.Errorf("%w: invalid asset filename %q", ErrDisallowedAsset, name)
	}
	ext := strings.ToLower(path.Ext(trimmed))
	if _, ok := allowedAssetContentTypes[ext]; !ok {
		return "", fmt.Errorf("%w: %q", ErrDisallowedAsset, ext)
	}
	return ext, nil
}

func validateAndSanitizeAssetName(filename string) (string, string, error) {
	ext, err := validateSingleSegmentAssetName(filename)
	if err != nil {
		return "", "", err
	}

	trimmed := strings.TrimSpace(filename)
	rawStem := strings.TrimSuffix(trimmed, path.Ext(trimmed))
	cleanStem := sanitizeAssetStem(rawStem)
	if cleanStem == "" {
		cleanStem = "asset"
	}
	return cleanStem + ext, ext, nil
}

func sanitizeAssetStem(s string) string {
	folded := index.FoldText(s)
	var b strings.Builder
	prevDash := false
	for _, r := range folded {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == '.' || unicode.IsSpace(r):
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		default:
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-.")
}

func slugify(s string) string {
	folded := index.FoldText(s)
	var b strings.Builder
	prevDash := false
	count := 0
	for _, r := range folded {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if count >= maxSlugRunes {
				break
			}
			b.WriteRune(r)
			prevDash = false
			count++
			continue
		}
		if b.Len() > 0 && !prevDash && count < maxSlugRunes {
			b.WriteByte('-')
			prevDash = true
			count++
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return defaultNoteTitle
	}
	return out
}

func deriveTitleFromContent(content string) string {
	for line := range strings.SplitSeq(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimLeft(trimmed, "# ")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == "" {
			continue
		}
		return truncateRunes(trimmed, 80)
	}
	return defaultNoteTitle
}

func deriveTitleFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "clipped-url"
	}
	p := strings.Trim(u.Path, "/")
	if p == "" {
		if u.Host != "" {
			return u.Host
		}
		return "clipped-url"
	}
	return truncateRunes(u.Host+"/"+p, 80)
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		cleaned := strings.TrimSpace(tag)
		if cleaned == "" || seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		out = append(out, cleaned)
	}
	return out
}

func normalizeAudience(audience string) (string, error) {
	aud := strings.ToLower(strings.TrimSpace(audience))
	if aud == "" {
		return "internal", nil
	}
	switch aud {
	case "public", "internal", "private":
		return aud, nil
	default:
		return "", fmt.Errorf("%w: invalid audience %q", ErrInvalidInput, audience)
	}
}

func visibleForAudience(effVis, audience string) bool {
	switch audience {
	case "private":
		return true
	case "public":
		return effVis == "public"
	default:
		return effVis != "private"
	}
}

func normalizeSourceTarget(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "/")
	return s
}

func extractSourceURL(meta vault.Metadata) string {
	if u := extractStringField(meta.Raw, "source_url"); u != "" {
		return u
	}
	for _, src := range meta.Sources {
		lower := strings.ToLower(strings.TrimSpace(src))
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return strings.TrimSpace(src)
		}
	}
	return ""
}

func extractStringField(raw map[string]any, key string) string {
	if raw == nil {
		return ""
	}
	v, ok := raw[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func buildExcerpt(body string) string {
	var lines []string
	for line := range strings.SplitSeq(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lines = append(lines, trimmed)
		if len(lines) >= 6 {
			break
		}
	}
	return truncateRunes(strings.Join(lines, " "), maxExcerptRunes)
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return strings.TrimSpace(string(runes[:limit])) + "..."
}
