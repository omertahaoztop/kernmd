package index_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"testing"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
	_ "modernc.org/sqlite"
)

func TestOpenMigratesV1SchemaToV2IdempotentlyAndSyncPathPersistsNewColumns(t *testing.T) {
	ctx := context.Background()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	// Seed a v1 SQLite database lacking schema v2 columns.
	dbPath := filepath.Join(stateDir, "index.sqlite")
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(dbPath)}).String()
	rawSQL, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open seed sqlite: %v", err)
	}
	_, err = rawSQL.Exec(`
		CREATE TABLE notes (
			path TEXT PRIMARY KEY,
			checksum TEXT NOT NULL,
			id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL DEFAULT '',
			doc_type TEXT NOT NULL DEFAULT '',
			permalink TEXT NOT NULL DEFAULT '',
			project TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			visibility TEXT NOT NULL DEFAULT 'internal',
			trust TEXT NOT NULL DEFAULT 'trusted',
			review_at TEXT NOT NULL DEFAULT '',
			due_at TEXT NOT NULL DEFAULT '',
			priority TEXT NOT NULL DEFAULT '',
			tags_json TEXT NOT NULL DEFAULT '[]',
			mod_time INTEGER NOT NULL DEFAULT 0,
			size INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO meta(key, value) VALUES('schema_version', '1');
	`)
	if err != nil {
		_ = rawSQL.Close()
		t.Fatalf("seed v1 schema: %v", err)
	}
	_ = rawSQL.Close()

	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("index.Open(v1): %v", err)
	}
	ver, err := db.GetMeta("schema_version")
	if err != nil || ver != "2" {
		_ = db.Close()
		t.Fatalf("schema_version = (%q, %v), want (\"2\", nil)", ver, err)
	}
	_ = db.Close()

	// Re-open to verify idempotency.
	db, err = index.Open(stateDir)
	if err != nil {
		t.Fatalf("index.Open(v2 idempotent): %v", err)
	}
	defer db.Close()

	store, err := vault.NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	noteContent := `---
id: dc1-fw1
title: DC1 Firewall
description: Edge firewall serving DC1
confidence: low
aliases:
  - dc1-edge
  - İstanbul Güvenlik Duvarı
---
Body.
`
	if _, err := store.Write("wiki/dc1-fw1.md", noteContent, ""); err != nil {
		t.Fatalf("store.Write: %v", err)
	}

	syncer := index.NewSyncer(store, db)
	changed, err := syncer.SyncPath(ctx, "wiki/dc1-fw1.md")
	if err != nil || !changed {
		t.Fatalf("SyncPath = (%v, %v), want (true, nil)", changed, err)
	}

	var aliasesJSON, desc, conf string
	if err := db.SQL().QueryRow(
		`SELECT aliases_json, description, confidence FROM notes WHERE path = ?`,
		"wiki/dc1-fw1.md",
	).Scan(&aliasesJSON, &desc, &conf); err != nil {
		t.Fatalf("query migrated note columns: %v", err)
	}

	var gotAliases []string
	if err := json.Unmarshal([]byte(aliasesJSON), &gotAliases); err != nil {
		t.Fatalf("unmarshal aliases_json %q: %v", aliasesJSON, err)
	}
	if !slices.Equal(gotAliases, []string{"dc1-edge", "İstanbul Güvenlik Duvarı"}) {
		t.Errorf("aliases_json = %v", gotAliases)
	}
	if desc != "Edge firewall serving DC1" {
		t.Errorf("description = %q", desc)
	}
	if conf != "low" {
		t.Errorf("confidence = %q", conf)
	}
}

func TestV1ToV2MigrationBackfillsMetadataPreservingEmbeddings(t *testing.T) {
	ctx := context.Background()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	store, err := vault.NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	legacyContent := `---
id: legacy-entity
title: Legacy Entity
description: Existing v1 description
confidence: medium
aliases:
  - legacy-alias
  - Eski Varlık
sources:
  - raw/source-clip.md
---
# Legacy Entity

Body text for embedding preservation.
`
	saved, err := store.Write("wiki/legacy.md", legacyContent, "")
	if err != nil {
		t.Fatalf("store.Write legacy: %v", err)
	}
	syncOnlySaved, err := store.Write("wiki/legacy-sync-only.md", `---
id: legacy-sync-only
title: Legacy Sync Only
description: Backfilled by full Sync
confidence: high
aliases:
  - sync-only-alias
sources:
  - raw/source-clip.md
---
Sync only body.
`, "")
	if err != nil {
		t.Fatalf("store.Write legacy-sync-only: %v", err)
	}
	if _, err := store.Write("raw/source-clip.md", "---\ntitle: Clip\ntrust: untrusted\n---\nClip body.\n", ""); err != nil {
		t.Fatalf("store.Write clip: %v", err)
	}

	// Seed a v1 SQLite database with pre-existing note + chunk embedding blob + FTS row.
	dbPath := filepath.Join(stateDir, "index.sqlite")
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(dbPath)}).String()
	rawSQL, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open seed sqlite: %v", err)
	}
	wantEmbedding := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	_, err = rawSQL.Exec(`
		CREATE TABLE notes (
			path TEXT PRIMARY KEY,
			checksum TEXT NOT NULL,
			id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL DEFAULT '',
			doc_type TEXT NOT NULL DEFAULT '',
			permalink TEXT NOT NULL DEFAULT '',
			project TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			visibility TEXT NOT NULL DEFAULT 'internal',
			trust TEXT NOT NULL DEFAULT 'trusted',
			review_at TEXT NOT NULL DEFAULT '',
			due_at TEXT NOT NULL DEFAULT '',
			priority TEXT NOT NULL DEFAULT '',
			tags_json TEXT NOT NULL DEFAULT '[]',
			mod_time INTEGER NOT NULL DEFAULT 0,
			size INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE chunks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			note_path TEXT NOT NULL,
			chunk_index INTEGER NOT NULL,
			heading_path TEXT NOT NULL DEFAULT '',
			start_line INTEGER NOT NULL DEFAULT 0,
			end_line INTEGER NOT NULL DEFAULT 0,
			raw_text TEXT NOT NULL DEFAULT '',
			folded_text TEXT NOT NULL DEFAULT '',
			embed_text TEXT NOT NULL DEFAULT '',
			embedding BLOB,
			FOREIGN KEY(note_path) REFERENCES notes(path) ON DELETE CASCADE
		);
		CREATE VIRTUAL TABLE chunks_fts USING fts5(
			note_path UNINDEXED,
			title,
			path_tokens,
			tags,
			raw_text,
			folded_text,
			content='',
			tokenize='unicode61'
		);
		CREATE TABLE links (
			source_path TEXT NOT NULL,
			target_raw TEXT NOT NULL,
			relation TEXT NOT NULL,
			line INTEGER NOT NULL DEFAULT 0,
			FOREIGN KEY(source_path) REFERENCES notes(path) ON DELETE CASCADE
		);
		CREATE TABLE meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO meta(key, value) VALUES('schema_version', '1');
	`)
	if err == nil {
		_, err = rawSQL.Exec(
			`INSERT INTO notes(path, checksum, id, title, visibility, trust, updated_at) VALUES('wiki/legacy.md', ?, 'legacy-entity', 'Legacy Entity', 'internal', 'trusted', 100)`,
			saved.Checksum,
		)
	}
	if err == nil {
		_, err = rawSQL.Exec(
			`INSERT INTO chunks(id, note_path, chunk_index, heading_path, start_line, end_line, raw_text, folded_text, embed_text, embedding) VALUES(1, 'wiki/legacy.md', 0, 'Legacy Entity', 12, 14, 'Body text for embedding preservation.', 'body text for embedding preservation.', 'Body text for embedding preservation.', ?)`,
			wantEmbedding,
		)
	}
	if err == nil {
		_, err = rawSQL.Exec(
			`INSERT INTO chunks_fts(rowid, note_path, title, path_tokens, tags, raw_text, folded_text) VALUES(1, 'wiki/legacy.md', 'Legacy Entity', 'wiki/legacy.md', '', 'Body text for embedding preservation.', 'body text for embedding preservation.')`,
		)
	}
	if err == nil {
		_, err = rawSQL.Exec(
			`INSERT INTO notes(path, checksum, id, title, visibility, trust, updated_at) VALUES('wiki/legacy-sync-only.md', ?, 'legacy-sync-only', 'Legacy Sync Only', 'internal', 'trusted', 100)`,
			syncOnlySaved.Checksum,
		)
	}
	if err == nil {
		_, err = rawSQL.Exec(
			`INSERT INTO chunks(id, note_path, chunk_index, heading_path, start_line, end_line, raw_text, folded_text, embed_text, embedding) VALUES(2, 'wiki/legacy-sync-only.md', 0, 'Legacy Sync Only', 11, 11, 'Sync only body.', 'sync only body.', 'Sync only body.', ?)`,
			wantEmbedding,
		)
	}
	if err == nil {
		_, err = rawSQL.Exec(
			`INSERT INTO chunks_fts(rowid, note_path, title, path_tokens, tags, raw_text, folded_text) VALUES(2, 'wiki/legacy-sync-only.md', 'Legacy Sync Only', 'wiki/legacy-sync-only.md', '', 'Sync only body.', 'sync only body.')`,
		)
	}
	if err != nil {
		_ = rawSQL.Close()
		t.Fatalf("seed v1 db: %v", err)
	}
	_ = rawSQL.Close()

	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer db.Close()

	pending, err := db.GetMeta("metadata_backfill_pending")
	if err != nil || pending != "1" {
		t.Fatalf("metadata_backfill_pending = (%q, %v), want (\"1\", nil)", pending, err)
	}

	syncer := index.NewSyncer(store, db)

	// Verify SyncPath backfills unchanged legacy note without wiping chunks.embedding.
	changed, err := syncer.SyncPath(ctx, "wiki/legacy.md")
	if err != nil || !changed {
		t.Fatalf("SyncPath legacy = (%v, %v), want (true, nil)", changed, err)
	}
	// Second SyncPath on already-backfilled note should be a no-op.
	changed, err = syncer.SyncPath(ctx, "wiki/legacy.md")
	if err != nil || changed {
		t.Fatalf("SyncPath repeat = (%v, %v), want (false, nil)", changed, err)
	}

	// Full Sync should also complete cleanly and clear metadata_backfill_pending.
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	pendingAfter, err := db.GetMeta("metadata_backfill_pending")
	if err != nil || pendingAfter != "" {
		t.Fatalf("metadata_backfill_pending after Sync = (%q, %v), want (\"\", nil)", pendingAfter, err)
	}

	var aliasesJSON, desc, conf string
	if err := db.SQL().QueryRow(
		`SELECT aliases_json, description, confidence FROM notes WHERE path = ?`,
		"wiki/legacy.md",
	).Scan(&aliasesJSON, &desc, &conf); err != nil {
		t.Fatalf("query backfilled note: %v", err)
	}
	var gotAliases []string
	if err := json.Unmarshal([]byte(aliasesJSON), &gotAliases); err != nil {
		t.Fatalf("unmarshal aliases_json: %v", err)
	}
	if !slices.Equal(gotAliases, []string{"legacy-alias", "Eski Varlık"}) {
		t.Errorf("aliases_json = %v", gotAliases)
	}
	if desc != "Existing v1 description" || conf != "medium" {
		t.Errorf("desc=%q conf=%q", desc, conf)
	}

	var gotEmb []byte
	if err := db.SQL().QueryRow(`SELECT embedding FROM chunks WHERE note_path = ?`, "wiki/legacy.md").Scan(&gotEmb); err != nil {
		t.Fatalf("query embedding: %v", err)
	}
	if !slices.Equal(gotEmb, wantEmbedding) {
		t.Errorf("chunks.embedding was mutated/wiped: got %x, want %x", gotEmb, wantEmbedding)
	}

	var srcTarget string
	if err := db.SQL().QueryRow(`SELECT target_raw FROM links WHERE source_path = ? AND relation = 'sources'`, "wiki/legacy.md").Scan(&srcTarget); err != nil {
		t.Fatalf("query backfilled sources link: %v", err)
	}
	if srcTarget != "raw/source-clip.md" {
		t.Errorf("sources link target = %q, want raw/source-clip.md", srcTarget)
	}

	var syncOnlyDesc, syncOnlyConf, syncOnlyAliases string
	if err := db.SQL().QueryRow(
		`SELECT aliases_json, description, confidence FROM notes WHERE path = ?`,
		"wiki/legacy-sync-only.md",
	).Scan(&syncOnlyAliases, &syncOnlyDesc, &syncOnlyConf); err != nil {
		t.Fatalf("query sync-only backfilled note: %v", err)
	}
	if syncOnlyDesc != "Backfilled by full Sync" || syncOnlyConf != "high" || syncOnlyAliases != `["sync-only-alias"]` {
		t.Errorf("sync-only backfill got aliases=%s desc=%q conf=%q", syncOnlyAliases, syncOnlyDesc, syncOnlyConf)
	}
	var syncOnlyEmb []byte
	if err := db.SQL().QueryRow(`SELECT embedding FROM chunks WHERE note_path = ?`, "wiki/legacy-sync-only.md").Scan(&syncOnlyEmb); err != nil {
		t.Fatalf("query sync-only embedding: %v", err)
	}
	if !slices.Equal(syncOnlyEmb, wantEmbedding) {
		t.Errorf("sync-only chunks.embedding mutated: got %x, want %x", syncOnlyEmb, wantEmbedding)
	}
}
