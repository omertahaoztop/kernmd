package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/omertahaoztop/kernmd/internal/vault"
)

type SyncStats struct {
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Deleted int `json:"deleted"`
	Skipped int `json:"skipped"`
	Errors  int `json:"errors"`
}

type Syncer struct {
	store         *vault.Store
	db            *DB
	syncMu        sync.Mutex
	cbMu          sync.RWMutex
	callbacks     []func(relPath, op string)
	postSyncHooks []func(ctx context.Context) error
}

type existingNoteRow struct {
	path        string
	checksum    string
	title       string
	permalink   string
	tagsJSON    string
	aliasesJSON string
	description string
	confidence  string
	visibility  string
	trust       string
}

type changeEvent struct {
	relPath string
	op      string
}

func NewSyncer(store *vault.Store, db *DB) *Syncer {
	return &Syncer{
		store: store,
		db:    db,
	}
}

func (s *Syncer) OnChange(fn func(relPath, op string)) {
	if fn == nil {
		return
	}
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.callbacks = append(s.callbacks, fn)
}

func (s *Syncer) OnPostSync(fn func(ctx context.Context) error) {
	if fn == nil {
		return
	}
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.postSyncHooks = append(s.postSyncHooks, fn)
}

func (s *Syncer) runPostSyncHooks(ctx context.Context) error {
	s.cbMu.RLock()
	hooks := append([]func(context.Context) error{}, s.postSyncHooks...)
	s.cbMu.RUnlock()

	for _, fn := range hooks {
		if err := fn(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) emitChanges(events []changeEvent) {
	if len(events) == 0 {
		return
	}
	s.cbMu.RLock()
	cbs := append([]func(string, string){}, s.callbacks...)
	s.cbMu.RUnlock()

	for _, ev := range events {
		for _, fn := range cbs {
			fn(ev.relPath, ev.op)
		}
	}
}

func (s *Syncer) Sync(ctx context.Context) (SyncStats, error) {
	if err := ctx.Err(); err != nil {
		return SyncStats{}, err
	}
	if s.store == nil || s.db == nil || s.db.SQL() == nil {
		return SyncStats{}, errors.New("syncer requires non-nil store and db")
	}

	stats, events, err := s.syncLocked(ctx)
	if err != nil {
		return stats, err
	}
	s.emitChanges(events)
	if err := s.runPostSyncHooks(ctx); err != nil {
		return stats, err
	}
	return stats, nil
}

func (s *Syncer) syncLocked(ctx context.Context) (SyncStats, []changeEvent, error) {
	var stats SyncStats
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	if err := s.db.BindVaultRoot(s.store.Root()); err != nil {
		return stats, nil, err
	}
	if err := s.refreshFTSEnrichmentIfNeeded(ctx); err != nil {
		return stats, nil, err
	}

	existingMap, err := loadExistingNotes(ctx, s.db.SQL())
	if err != nil {
		return stats, nil, err
	}
	backfillVal, err := s.db.GetMeta("metadata_backfill_pending")
	if err != nil {
		return stats, nil, err
	}
	backfillPending := backfillVal == "1"

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return stats, nil, fmt.Errorf("begin sync tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	seen := make(map[string]bool, len(existingMap))
	var events []changeEvent

	walkErr := s.store.Walk(func(relPath string, _ fs.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !isMarkdownPath(relPath) {
			return nil
		}
		seen[relPath] = true

		note, readErr := s.store.Read(relPath)
		if readErr != nil {
			stats.Errors++
			return nil
		}

		vis := s.store.EffectiveVisibility(note.Path, note.Meta)
		trust := vault.EffectiveTrust(note.Meta)
		existing, existed := existingMap[relPath]
		if existed && existing.checksum == note.Checksum && existing.visibility == vis && existing.trust == trust {
			if backfillPending {
				if _, err := backfillNoteMetadataTx(ctx, tx, note, existing); err != nil {
					return err
				}
			}
			stats.Skipped++
			return nil
		}

		if err := upsertNoteTx(ctx, tx, s.store, note, existing, existed); err != nil {
			return err
		}
		if existed {
			stats.Updated++
			events = append(events, changeEvent{relPath: relPath, op: "updated"})
		} else {
			stats.Added++
			events = append(events, changeEvent{relPath: relPath, op: "added"})
		}
		return nil
	})
	if walkErr != nil {
		return stats, nil, walkErr
	}

	for relPath, existing := range existingMap {
		if seen[relPath] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return stats, nil, err
		}
		if err := deleteNoteTx(ctx, tx, existing); err != nil {
			return stats, nil, err
		}
		stats.Deleted++
		events = append(events, changeEvent{relPath: relPath, op: "deleted"})
	}

	if backfillPending {
		if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = 'metadata_backfill_pending'`); err != nil {
			return stats, nil, fmt.Errorf("clear metadata backfill marker: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return stats, nil, fmt.Errorf("commit sync tx: %w", err)
	}
	committed = true
	return stats, events, nil
}

func (s *Syncer) SyncPath(ctx context.Context, relPath string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if s.store == nil || s.db == nil || s.db.SQL() == nil {
		return false, errors.New("syncer requires non-nil store and db")
	}

	_, cleanRel, err := s.store.ResolveSafe(relPath)
	if err != nil {
		return false, err
	}
	if !isMarkdownPath(cleanRel) {
		return false, nil
	}

	changed, events, err := s.syncPathLocked(ctx, cleanRel)
	if err != nil {
		return false, err
	}
	s.emitChanges(events)
	if changed {
		if err := s.runPostSyncHooks(ctx); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

func (s *Syncer) syncPathLocked(ctx context.Context, cleanRel string) (bool, []changeEvent, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	if err := s.db.BindVaultRoot(s.store.Root()); err != nil {
		return false, nil, err
	}

	ignored, err := s.store.IsIgnored(cleanRel)
	if err != nil {
		return false, nil, err
	}

	existing, existed, err := loadExistingNote(ctx, s.db.SQL(), cleanRel)
	if err != nil {
		return false, nil, err
	}

	if ignored {
		if !existed {
			return false, nil, nil
		}
		return s.deleteExistingNoteTx(ctx, existing)
	}

	note, readErr := s.store.Read(cleanRel)
	if errors.Is(readErr, vault.ErrNotFound) {
		if !existed {
			return false, nil, nil
		}
		return s.deleteExistingNoteTx(ctx, existing)
	}
	if readErr != nil {
		return false, nil, readErr
	}

	vis := s.store.EffectiveVisibility(note.Path, note.Meta)
	trust := vault.EffectiveTrust(note.Meta)
	if existed && existing.checksum == note.Checksum && existing.visibility == vis && existing.trust == trust {
		backfillVal, err := s.db.GetMeta("metadata_backfill_pending")
		if err != nil {
			return false, nil, err
		}
		if backfillVal != "1" {
			return false, nil, nil
		}
		tx, err := s.db.SQL().BeginTx(ctx, nil)
		if err != nil {
			return false, nil, err
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()
		updated, err := backfillNoteMetadataTx(ctx, tx, note, existing)
		if err != nil {
			return false, nil, err
		}
		if err := tx.Commit(); err != nil {
			return false, nil, err
		}
		committed = true
		if !updated {
			return false, nil, nil
		}
		return true, []changeEvent{{relPath: cleanRel, op: "updated"}}, nil
	}

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := upsertNoteTx(ctx, tx, s.store, note, existing, existed); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	committed = true

	op := "added"
	if existed {
		op = "updated"
	}
	return true, []changeEvent{{relPath: cleanRel, op: op}}, nil
}

func (s *Syncer) deleteExistingNoteTx(ctx context.Context, existing existingNoteRow) (bool, []changeEvent, error) {
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := deleteNoteTx(ctx, tx, existing); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	committed = true
	return true, []changeEvent{{relPath: existing.path, op: "deleted"}}, nil
}

func loadExistingNotes(ctx context.Context, sqlDB *sql.DB) (map[string]existingNoteRow, error) {
	rows, err := sqlDB.QueryContext(ctx, `SELECT path, checksum, title, permalink, tags_json, aliases_json, description, confidence, visibility, trust FROM notes`)
	if err != nil {
		return nil, fmt.Errorf("query existing notes: %w", err)
	}
	defer rows.Close()

	out := make(map[string]existingNoteRow)
	for rows.Next() {
		var r existingNoteRow
		if err := rows.Scan(&r.path, &r.checksum, &r.title, &r.permalink, &r.tagsJSON, &r.aliasesJSON, &r.description, &r.confidence, &r.visibility, &r.trust); err != nil {
			return nil, fmt.Errorf("scan existing note: %w", err)
		}
		out[r.path] = r
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate existing notes: %w", err)
	}
	return out, nil
}

func loadExistingNote(ctx context.Context, sqlDB *sql.DB, relPath string) (existingNoteRow, bool, error) {
	var r existingNoteRow
	err := sqlDB.QueryRowContext(
		ctx,
		`SELECT path, checksum, title, permalink, tags_json, aliases_json, description, confidence, visibility, trust FROM notes WHERE path = ?`,
		relPath,
	).Scan(&r.path, &r.checksum, &r.title, &r.permalink, &r.tagsJSON, &r.aliasesJSON, &r.description, &r.confidence, &r.visibility, &r.trust)
	if errors.Is(err, sql.ErrNoRows) {
		return existingNoteRow{}, false, nil
	}
	if err != nil {
		return existingNoteRow{}, false, fmt.Errorf("query existing note %q: %w", relPath, err)
	}
	return r, true, nil
}

// backfillNoteMetadataTx updates v2 metadata columns and links in place so a
// v1->v2 migration preserves chunks and chunks.embedding blobs.
func backfillNoteMetadataTx(ctx context.Context, tx *sql.Tx, note vault.Note, existing existingNoteRow) (bool, error) {
	aliases := note.Meta.Aliases
	if aliases == nil {
		aliases = []string{}
	}
	aliasesBytes, err := json.Marshal(aliases)
	if err != nil {
		return false, fmt.Errorf("marshal aliases %q: %w", note.Path, err)
	}
	aliasesJSON := string(aliasesBytes)

	metaChanged := existing.aliasesJSON != aliasesJSON ||
		existing.description != note.Meta.Description ||
		existing.confidence != note.Meta.Confidence

	if metaChanged {
		if _, err := tx.ExecContext(ctx, `
			UPDATE notes
			SET aliases_json = ?, description = ?, confidence = ?
			WHERE path = ?
		`, aliasesJSON, note.Meta.Description, note.Meta.Confidence, note.Path); err != nil {
			return false, fmt.Errorf("backfill note metadata %q: %w", note.Path, err)
		}
	}

	links := vault.ExtractLinks(note)
	var hasSources bool
	for _, ln := range links {
		if ln.Relation == "sources" {
			hasSources = true
			break
		}
	}
	var existingSourcesCount int
	if hasSources {
		if err := tx.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM links WHERE source_path = ? AND relation = 'sources'`,
			note.Path,
		).Scan(&existingSourcesCount); err != nil {
			return false, fmt.Errorf("check existing sources links %q: %w", note.Path, err)
		}
	}
	linksChanged := hasSources && existingSourcesCount == 0
	if linksChanged {
		if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE source_path = ?`, note.Path); err != nil {
			return false, fmt.Errorf("delete links for backfill %q: %w", note.Path, err)
		}
		for _, ln := range links {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO links(source_path, target_raw, relation, line)
				VALUES(?, ?, ?, ?)
			`, note.Path, ln.TargetRaw, ln.Relation, ln.Line); err != nil {
				return false, fmt.Errorf("insert backfilled link %q: %w", note.Path, err)
			}
		}
	}

	return metaChanged || linksChanged, nil
}

func upsertNoteTx(ctx context.Context, tx *sql.Tx, store *vault.Store, note vault.Note, existing existingNoteRow, existed bool) error {
	if existed {
		if err := deleteNoteFTSAndChildrenTx(ctx, tx, existing); err != nil {
			return err
		}
	}

	tags := note.Meta.Tags
	if tags == nil {
		tags = []string{}
	}
	tagsBytes, err := json.Marshal(tags)
	if err != nil {
		return fmt.Errorf("marshal tags %q: %w", note.Path, err)
	}
	tagsJSON := string(tagsBytes)

	aliases := note.Meta.Aliases
	if aliases == nil {
		aliases = []string{}
	}
	aliasesBytes, err := json.Marshal(aliases)
	if err != nil {
		return fmt.Errorf("marshal aliases %q: %w", note.Path, err)
	}
	aliasesJSON := string(aliasesBytes)

	visibility := store.EffectiveVisibility(note.Path, note.Meta)
	trust := vault.EffectiveTrust(note.Meta)
	modTime := note.ModTime.UnixNano()
	updatedAt := note.ModTime.Unix()
	if updatedAt <= 0 {
		updatedAt = time.Now().Unix()
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO notes(
			path, checksum, id, title, kind, doc_type, permalink, project, status,
			visibility, trust, review_at, due_at, priority, tags_json, aliases_json,
			description, confidence, mod_time, size, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			checksum = excluded.checksum,
			id = excluded.id,
			title = excluded.title,
			kind = excluded.kind,
			doc_type = excluded.doc_type,
			permalink = excluded.permalink,
			project = excluded.project,
			status = excluded.status,
			visibility = excluded.visibility,
			trust = excluded.trust,
			review_at = excluded.review_at,
			due_at = excluded.due_at,
			priority = excluded.priority,
			tags_json = excluded.tags_json,
			aliases_json = excluded.aliases_json,
			description = excluded.description,
			confidence = excluded.confidence,
			mod_time = excluded.mod_time,
			size = excluded.size,
			updated_at = excluded.updated_at
	`,
		note.Path, note.Checksum, note.Meta.ID, note.Meta.Title, note.Meta.Kind, note.Meta.Type,
		note.Meta.Permalink, note.Meta.Project, note.Meta.Status, visibility, trust,
		note.Meta.ReviewAt, note.Meta.DueAt, note.Meta.Priority, tagsJSON, aliasesJSON,
		note.Meta.Description, note.Meta.Confidence, modTime, note.Size, updatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert note %q: %w", note.Path, err)
	}

	ftsTitle := buildFTSTitle(note.Meta.Title)
	ftsPathTokens := buildFTSPathTokens(note.Path, note.Meta.Permalink)
	ftsTags := buildFTSTags(tags)

	chunks := vault.ChunkNote(note, 0, 0)
	for _, ch := range chunks {
		folded := EnrichFoldedTokens(ch.Text)
		res, err := tx.ExecContext(ctx, `
			INSERT INTO chunks(note_path, chunk_index, heading_path, start_line, end_line, raw_text, folded_text, embed_text)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?)
		`, note.Path, ch.Index, ch.HeadingPath, ch.StartLine, ch.EndLine, ch.Text, folded, ch.EmbedText)
		if err != nil {
			return fmt.Errorf("insert chunk %q[%d]: %w", note.Path, ch.Index, err)
		}
		chunkID, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("chunk rowid %q[%d]: %w", note.Path, ch.Index, err)
		}

		// Explicit rowid links contentless chunks_fts rows 1:1 with chunks.id so updates/deletes can issue FTS5 'delete' commands.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO chunks_fts(rowid, note_path, title, path_tokens, tags, raw_text, folded_text)
			VALUES(?, ?, ?, ?, ?, ?, ?)
		`, chunkID, note.Path, ftsTitle, ftsPathTokens, ftsTags, ch.Text, folded); err != nil {
			return fmt.Errorf("insert fts chunk %q[%d]: %w", note.Path, ch.Index, err)
		}
	}

	links := vault.ExtractLinks(note)
	for _, ln := range links {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO links(source_path, target_raw, relation, line)
			VALUES(?, ?, ?, ?)
		`, note.Path, ln.TargetRaw, ln.Relation, ln.Line); err != nil {
			return fmt.Errorf("insert link %q: %w", note.Path, err)
		}
	}
	return nil
}

func deleteNoteTx(ctx context.Context, tx *sql.Tx, existing existingNoteRow) error {
	if err := deleteNoteFTSAndChildrenTx(ctx, tx, existing); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM notes WHERE path = ?`, existing.path); err != nil {
		return fmt.Errorf("delete note %q: %w", existing.path, err)
	}
	return nil
}

func deleteNoteFTSAndChildrenTx(ctx context.Context, tx *sql.Tx, existing existingNoteRow) error {
	type oldChunk struct {
		id         int64
		rawText    string
		foldedText string
	}

	rows, err := tx.QueryContext(ctx, `SELECT id, raw_text, folded_text FROM chunks WHERE note_path = ?`, existing.path)
	if err != nil {
		return fmt.Errorf("query old chunks %q: %w", existing.path, err)
	}
	var oldChunks []oldChunk
	for rows.Next() {
		var c oldChunk
		if err := rows.Scan(&c.id, &c.rawText, &c.foldedText); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan old chunk %q: %w", existing.path, err)
		}
		oldChunks = append(oldChunks, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	if len(oldChunks) > 0 {
		var oldTags []string
		if existing.tagsJSON != "" {
			_ = json.Unmarshal([]byte(existing.tagsJSON), &oldTags)
		}
		ftsTitle := buildFTSTitle(existing.title)
		ftsPathTokens := buildFTSPathTokens(existing.path, existing.permalink)
		ftsTags := buildFTSTags(oldTags)

		for _, c := range oldChunks {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO chunks_fts(chunks_fts, rowid, note_path, title, path_tokens, tags, raw_text, folded_text)
				VALUES('delete', ?, ?, ?, ?, ?, ?, ?)
			`, c.id, existing.path, ftsTitle, ftsPathTokens, ftsTags, c.rawText, c.foldedText); err != nil {
				return fmt.Errorf("delete fts chunk %d for %q: %w", c.id, existing.path, err)
			}
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM chunks WHERE note_path = ?`, existing.path); err != nil {
		return fmt.Errorf("delete chunks %q: %w", existing.path, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE source_path = ?`, existing.path); err != nil {
		return fmt.Errorf("delete links %q: %w", existing.path, err)
	}
	return nil
}

// FoldText normalizes to NFC and folds Turkish characters and combining marks
// into lowercase ASCII equivalents while preserving punctuation and digits.
func FoldText(s string) string {
	normalized := norm.NFC.String(s)
	var b strings.Builder
	b.Grow(len(normalized))
	for _, r := range normalized {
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

var (
	isoDatePattern     = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})\b`)
	dottedDatePattern  = regexp.MustCompile(`\b(\d{1,2})\.(\d{1,2})\.(\d{4})\b`)
	trTextDatePattern  = regexp.MustCompile(`\b(\d{1,2})\s+([a-z]{3,12})\b`)
	groupedNumPattern  = regexp.MustCompile(`\b(\d{1,3}(?:[.,]\d{3})+)\b`)
	shortCodePattern   = regexp.MustCompile(`\b([A-Za-z]{1,4})-(\d{1,6})\b`)
	ipv4AddrPattern    = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	turkishMonthPrefix = map[string]string{
		"ocak": "oca", "oca": "oca",
		"subat": "sub", "sub": "sub",
		"mart": "mar", "mar": "mar",
		"nisan": "nis", "nis": "nis",
		"mayis": "may", "may": "may",
		"haziran": "haz", "haz": "haz",
		"temmuz": "tem", "tem": "tem",
		"agustos": "agu", "agu": "agu",
		"eylul": "eyl", "eyl": "eyl",
		"ekim": "eki", "eki": "eki",
		"kasim": "kas", "kas": "kas",
		"aralik": "ara", "ara": "ara",
	}
	monthNumToCode = [13]string{"", "oca", "sub", "mar", "nis", "may", "haz", "tem", "agu", "eyl", "eki", "kas", "ara"}
)

func matchTurkishMonthCode(word string) (string, bool) {
	for prefix, code := range turkishMonthPrefix {
		if len(prefix) >= 4 && strings.HasPrefix(word, prefix) {
			return code, true
		}
		if word == prefix {
			return code, true
		}
	}
	return "", false
}

// EnrichFoldedTokens folds text to lowercase ASCII and appends canonical tokens
// for dates (d3_ara), grouped numbers (18500), and short hyphenated codes (d68).
func EnrichFoldedTokens(raw string) string {
	folded := FoldText(raw)
	if folded == "" {
		return ""
	}
	seen := make(map[string]bool)
	var extra []string
	add := func(tok string) {
		if tok == "" || seen[tok] {
			return
		}
		seen[tok] = true
		extra = append(extra, tok)
	}

	for _, m := range isoDatePattern.FindAllStringSubmatch(folded, -1) {
		month, err1 := strconv.Atoi(m[2])
		day, err2 := strconv.Atoi(m[3])
		if err1 == nil && err2 == nil && month >= 1 && month <= 12 && day >= 1 && day <= 31 {
			add(fmt.Sprintf("d%d_%s", day, monthNumToCode[month]))
		}
	}
	for _, m := range dottedDatePattern.FindAllStringSubmatch(folded, -1) {
		day, err1 := strconv.Atoi(m[1])
		month, err2 := strconv.Atoi(m[2])
		if err1 == nil && err2 == nil && month >= 1 && month <= 12 && day >= 1 && day <= 31 {
			add(fmt.Sprintf("d%d_%s", day, monthNumToCode[month]))
			add(fmt.Sprintf("%s-%02d-%02d", m[3], month, day))
		}
	}
	for _, m := range trTextDatePattern.FindAllStringSubmatch(folded, -1) {
		day, err := strconv.Atoi(m[1])
		if err != nil || day < 1 || day > 31 {
			continue
		}
		if code, ok := matchTurkishMonthCode(m[2]); ok {
			add(fmt.Sprintf("d%d_%s", day, code))
		}
	}

	noIP := ipv4AddrPattern.ReplaceAllString(folded, " ")
	for _, m := range groupedNumPattern.FindAllStringSubmatch(noIP, -1) {
		stripped := strings.ReplaceAll(strings.ReplaceAll(m[1], ".", ""), ",", "")
		if len(stripped) >= 4 {
			add(stripped)
		}
	}
	for _, m := range shortCodePattern.FindAllStringSubmatch(raw, -1) {
		add(strings.ToLower(m[1] + m[2]))
	}

	if len(extra) == 0 {
		return folded
	}
	return folded + "\n" + strings.Join(extra, " ")
}

const (
	metaFTSEnrichmentVersion = "fts_enrichment_version"
	currentFTSEnrichVersion  = "2"
)

func (s *Syncer) refreshFTSEnrichmentIfNeeded(ctx context.Context) error {
	val, err := s.db.GetMeta(metaFTSEnrichmentVersion)
	if err != nil {
		return err
	}
	if val == currentFTSEnrichVersion {
		return nil
	}

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin fts refresh tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	rows, err := tx.QueryContext(ctx, `
		SELECT c.id, c.note_path, c.raw_text, c.folded_text,
		       n.title, n.permalink, n.tags_json
		FROM chunks c
		JOIN notes n ON n.path = c.note_path
	`)
	if err != nil {
		return fmt.Errorf("query chunks for fts refresh: %w", err)
	}
	type chunkRow struct {
		id         int64
		notePath   string
		rawText    string
		oldFolded  string
		newFolded  string
		title      string
		permalink  string
		tagsJSON   string
	}
	var toUpdate []chunkRow
	for rows.Next() {
		var r chunkRow
		if err := rows.Scan(&r.id, &r.notePath, &r.rawText, &r.oldFolded, &r.title, &r.permalink, &r.tagsJSON); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan chunk for fts refresh: %w", err)
		}
		r.newFolded = EnrichFoldedTokens(r.rawText)
		if r.newFolded != r.oldFolded {
			toUpdate = append(toUpdate, r)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate chunks for fts refresh: %w", err)
	}
	_ = rows.Close()

	for _, r := range toUpdate {
		var tags []string
		_ = json.Unmarshal([]byte(r.tagsJSON), &tags)
		ftsTitle := buildFTSTitle(r.title)
		ftsPathTokens := buildFTSPathTokens(r.notePath, r.permalink)
		ftsTags := buildFTSTags(tags)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO chunks_fts(chunks_fts, rowid, note_path, title, path_tokens, tags, raw_text, folded_text)
			VALUES('delete', ?, ?, ?, ?, ?, ?, ?)
		`, r.id, r.notePath, ftsTitle, ftsPathTokens, ftsTags, r.rawText, r.oldFolded); err != nil {
			return fmt.Errorf("delete stale fts row %d: %w", r.id, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE chunks SET folded_text = ? WHERE id = ?`, r.newFolded, r.id); err != nil {
			return fmt.Errorf("update chunk folded_text %d: %w", r.id, err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO chunks_fts(rowid, note_path, title, path_tokens, tags, raw_text, folded_text)
			VALUES(?, ?, ?, ?, ?, ?, ?)
		`, r.id, r.notePath, ftsTitle, ftsPathTokens, ftsTags, r.rawText, r.newFolded); err != nil {
			return fmt.Errorf("insert refreshed fts row %d: %w", r.id, err)
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO meta(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, metaFTSEnrichmentVersion, currentFTSEnrichVersion); err != nil {
		return fmt.Errorf("set fts enrichment version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit fts refresh tx: %w", err)
	}
	committed = true
	return nil
}

func appendFoldedIfDifferent(raw string) string {
	if raw == "" {
		return ""
	}
	folded := FoldText(raw)
	if folded != strings.ToLower(raw) {
		return raw + "\n" + folded
	}
	return raw
}

func buildFTSTitle(title string) string {
	return appendFoldedIfDifferent(strings.TrimSpace(title))
}

func buildFTSPathTokens(relPath, permalink string) string {
	stem := strings.TrimSuffix(relPath, path.Ext(relPath))
	parts := []string{relPath, stem, strings.ReplaceAll(stem, "/", " ")}
	if p := strings.TrimSpace(permalink); p != "" {
		parts = append(parts, p, strings.ReplaceAll(strings.Trim(p, "/"), "/", " "))
	}
	return appendFoldedIfDifferent(strings.Join(parts, " "))
}

func buildFTSTags(tags []string) string {
	if len(tags) == 0 {
		return ""
	}
	return appendFoldedIfDifferent(strings.Join(tags, " "))
}

func isMarkdownPath(relPath string) bool {
	return strings.EqualFold(path.Ext(relPath), ".md")
}

func hasHiddenSegment(relPath string) bool {
	for seg := range strings.SplitSeq(relPath, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}
