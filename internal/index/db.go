package index

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const schemaVersion = "2"

var ErrVaultMismatch = errors.New("index database belongs to a different vault root")

type DB struct {
	sqlDB *sql.DB
}

// Open opens or initializes the SQLite index database at stateDir/index.sqlite.
func Open(stateDir string) (*DB, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, errors.New("state dir is empty")
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}

	dbPath := filepath.Join(stateDir, "index.sqlite")
	dsn := (&url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(dbPath),
		RawQuery: "_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)",
	}).String()

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dbPath, err)
	}
	sqlDB.SetMaxOpenConns(4)

	if err := sqlDB.Ping(); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping sqlite %q: %w", dbPath, err)
	}

	if _, err := sqlDB.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA foreign_keys=ON;
		PRAGMA busy_timeout=5000;
	`); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("configure sqlite pragmas: %w", err)
	}

	if err := initSchema(sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	return &DB{sqlDB: sqlDB}, nil
}

func initSchema(sqlDB *sql.DB) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS notes (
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
	aliases_json TEXT NOT NULL DEFAULT '[]',
	description TEXT NOT NULL DEFAULT '',
	confidence TEXT NOT NULL DEFAULT '',
	mod_time INTEGER NOT NULL DEFAULT 0,
	size INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS chunks (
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

CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(
	note_path UNINDEXED,
	title,
	path_tokens,
	tags,
	raw_text,
	folded_text,
	content='',
	tokenize='unicode61'
);

CREATE TABLE IF NOT EXISTS links (
	source_path TEXT NOT NULL,
	target_raw TEXT NOT NULL,
	relation TEXT NOT NULL,
	line INTEGER NOT NULL DEFAULT 0,
	FOREIGN KEY(source_path) REFERENCES notes(path) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_chunks_note_path ON chunks(note_path);
CREATE INDEX IF NOT EXISTS idx_links_source_path ON links(source_path);
CREATE INDEX IF NOT EXISTS idx_links_target_raw ON links(target_raw);
CREATE INDEX IF NOT EXISTS idx_notes_id ON notes(id);
CREATE INDEX IF NOT EXISTS idx_notes_permalink ON notes(permalink);
CREATE INDEX IF NOT EXISTS idx_notes_kind ON notes(kind);
CREATE INDEX IF NOT EXISTS idx_notes_status ON notes(status);
`
	if _, err := sqlDB.Exec(ddl); err != nil {
		return fmt.Errorf("init sqlite schema: %w", err)
	}
	var prevVersion string
	_ = sqlDB.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&prevVersion)

	migratedCols, err := migrateNotesColumns(sqlDB)
	if err != nil {
		return err
	}
	if migratedCols || (prevVersion != "" && prevVersion != schemaVersion) {
		if _, err := sqlDB.Exec(
			`INSERT INTO meta(key, value) VALUES('metadata_backfill_pending', '1') ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		); err != nil {
			return fmt.Errorf("mark metadata backfill pending: %w", err)
		}
	}
	if _, err := sqlDB.Exec(
		`INSERT INTO meta(key, value) VALUES('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		schemaVersion,
	); err != nil {
		return fmt.Errorf("update schema_version: %w", err)
	}
	return nil
}

func migrateNotesColumns(sqlDB *sql.DB) (bool, error) {
	rows, err := sqlDB.Query(`PRAGMA table_info(notes)`)
	if err != nil {
		return false, fmt.Errorf("inspect notes columns: %w", err)
	}
	existing := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return false, fmt.Errorf("scan notes column info: %w", err)
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, fmt.Errorf("iterate notes column info: %w", err)
	}
	_ = rows.Close()

	additions := []struct {
		name string
		def  string
	}{
		{"aliases_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"description", "TEXT NOT NULL DEFAULT ''"},
		{"confidence", "TEXT NOT NULL DEFAULT ''"},
	}
	addedAny := false
	for _, col := range additions {
		if existing[col.name] {
			continue
		}
		if _, err := sqlDB.Exec(`ALTER TABLE notes ADD COLUMN ` + col.name + ` ` + col.def); err != nil {
			return false, fmt.Errorf("add notes.%s column: %w", col.name, err)
		}
		addedAny = true
	}
	return addedAny, nil
}

func (d *DB) Close() error {
	if d == nil || d.sqlDB == nil {
		return nil
	}
	return d.sqlDB.Close()
}

func (d *DB) SQL() *sql.DB {
	if d == nil {
		return nil
	}
	return d.sqlDB
}

func (d *DB) GetMeta(key string) (string, error) {
	if d == nil || d.sqlDB == nil {
		return "", errors.New("db is nil")
	}
	var val string
	err := d.sqlDB.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get meta %q: %w", key, err)
	}
	return val, nil
}

func (d *DB) SetMeta(key, val string) error {
	if d == nil || d.sqlDB == nil {
		return errors.New("db is nil")
	}
	_, err := d.sqlDB.Exec(
		`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, val,
	)
	if err != nil {
		return fmt.Errorf("set meta %q: %w", key, err)
	}
	return nil
}

// BindVaultRoot records vaultRoot in meta.vault_root on first binding and
// rejects opening an index populated from a different canonical vault path.
func (d *DB) BindVaultRoot(vaultRoot string) error {
	canonical, err := canonicalVaultRoot(vaultRoot)
	if err != nil {
		return err
	}
	existing, err := d.GetMeta("vault_root")
	if err != nil {
		return err
	}
	if existing == "" {
		return d.SetMeta("vault_root", canonical)
	}
	if existing != canonical {
		return fmt.Errorf("%w: db=%q, requested=%q", ErrVaultMismatch, existing, canonical)
	}
	return nil
}

// CheckVaultRoot rejects if meta.vault_root is already bound to a different path.
func (d *DB) CheckVaultRoot(vaultRoot string) error {
	if strings.TrimSpace(vaultRoot) == "" {
		return nil
	}
	canonical, err := canonicalVaultRoot(vaultRoot)
	if err != nil {
		return err
	}
	existing, err := d.GetMeta("vault_root")
	if err != nil {
		return err
	}
	if existing != "" && existing != canonical {
		return fmt.Errorf("%w: db=%q, requested=%q", ErrVaultMismatch, existing, canonical)
	}
	return nil
}

func canonicalVaultRoot(vaultRoot string) (string, error) {
	if strings.TrimSpace(vaultRoot) == "" {
		return "", errors.New("vault root is empty")
	}
	abs, err := filepath.Abs(vaultRoot)
	if err != nil {
		return "", fmt.Errorf("resolve vault root: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("canonicalize vault root: %w", err)
	}
	return realPath, nil
}
