package hooks

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/omertahaoztop/kernmd/internal/doctor"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

var receiptsMu sync.Mutex

// ReceiptEntry records privacy-safe metadata for a Stop lifecycle hook without
// ever storing note body text or secret values.
type ReceiptEntry struct {
	Timestamp  string `json:"timestamp"`
	Client     string `json:"client,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	Path       string `json:"path,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Visibility string `json:"visibility,omitempty"`
	Trust      string `json:"trust,omitempty"`
	Action     string `json:"action"`
	Reason     string `json:"reason,omitempty"`
}

// RecordStopReceipt appends metadata-only receipts for a registered vault to
// <state-dir>/receipts/YYYY-MM.jsonl.
func RecordStopReceipt(registryPath string, input HookInput) ([]ReceiptEntry, error) {
	if isSkipEnv() {
		return nil, nil
	}

	baseEntry, hasBase, err := resolveHookVault(registryPath, input)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	ts := now.Format(time.RFC3339)
	paths := collectInputPaths(input)

	if len(paths) == 0 {
		if !hasBase {
			return nil, nil
		}
		entries := []ReceiptEntry{{
			Timestamp:  ts,
			Client:     input.Client,
			SessionID:  input.SessionID,
			Visibility: "internal",
			Trust:      "trusted",
			Action:     "session_stop",
			Reason:     "no_paths_reported",
		}}
		if err := appendReceiptLines(baseEntry.StateDir, now, entries); err != nil {
			return nil, err
		}
		return entries, nil
	}

	stores := make(map[string]*vault.Store)
	getStore := func(entry RegistryEntry) (*vault.Store, error) {
		if st, ok := stores[entry.VaultPath]; ok {
			return st, nil
		}
		cfg, cfgErr := loadVaultConfig(entry.VaultPath, entry.StateDir)
		if cfgErr != nil {
			return nil, cfgErr
		}
		st, stErr := vault.NewStore(entry.VaultPath, cfg.SensitiveDirs)
		if stErr != nil {
			return nil, stErr
		}
		stores[entry.VaultPath] = st
		return st, nil
	}

	var allEntries []ReceiptEntry
	byStateDir := make(map[string][]ReceiptEntry)
	var stateOrder []string
	seen := make(map[string]bool)

	for _, rawPath := range paths {
		var entry RegistryEntry
		var cleanRel string
		var matched bool

		if hasBase {
			if rel, inVault := resolveVaultRelative(baseEntry.VaultPath, input.Cwd, rawPath); inVault && rel != "" {
				entry = baseEntry
				cleanRel = rel
				matched = true
			}
		}
		if !matched {
			targetEntry, targetOK, lookupErr := resolveVaultForPath(registryPath, input.Cwd, rawPath, false)
			if lookupErr != nil {
				return nil, lookupErr
			}
			if targetOK {
				if rel, inVault := resolveVaultRelative(targetEntry.VaultPath, input.Cwd, rawPath); inVault && rel != "" {
					entry = targetEntry
					cleanRel = rel
					matched = true
				}
			}
		}
		if !matched {
			continue
		}

		seenKey := entry.VaultPath + "\x00" + cleanRel
		if seen[seenKey] {
			continue
		}
		seen[seenKey] = true

		store, stErr := getStore(entry)
		if stErr != nil {
			return nil, stErr
		}
		rec := buildPathReceipt(store, ts, input.Client, input.SessionID, cleanRel)
		allEntries = append(allEntries, rec)
		if _, exists := byStateDir[entry.StateDir]; !exists {
			stateOrder = append(stateOrder, entry.StateDir)
		}
		byStateDir[entry.StateDir] = append(byStateDir[entry.StateDir], rec)
	}

	if len(allEntries) == 0 {
		return nil, nil
	}

	for _, sd := range stateOrder {
		if err := appendReceiptLines(sd, now, byStateDir[sd]); err != nil {
			return nil, err
		}
	}
	return allEntries, nil
}

// ListReceipts returns up to limit receipts from <state-dir>/receipts/*.jsonl,
// ordered newest first. A non-positive limit returns all receipts.
func ListReceipts(stateDir string, limit int) ([]ReceiptEntry, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, errors.New("state dir is empty")
	}

	receiptsDir := filepath.Join(stateDir, "receipts")
	dirEntries, err := os.ReadDir(receiptsDir)
	if errors.Is(err, os.ErrNotExist) {
		return []ReceiptEntry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read receipts dir: %w", err)
	}

	var files []string
	for _, de := range dirEntries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".jsonl") {
			continue
		}
		files = append(files, de.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(files)))

	out := make([]ReceiptEntry, 0)
	for _, name := range files {
		fileEntries, err := readReceiptFile(filepath.Join(receiptsDir, name))
		if err != nil {
			return nil, err
		}
		for i := len(fileEntries) - 1; i >= 0; i-- {
			out = append(out, fileEntries[i])
			if limit > 0 && len(out) >= limit {
				return out, nil
			}
		}
	}
	return out, nil
}

func buildPathReceipt(store *vault.Store, ts, client, sessionID, cleanRel string) ReceiptEntry {
	rec := ReceiptEntry{
		Timestamp: ts,
		Client:    client,
		SessionID: sessionID,
		Path:      cleanRel,
		Trust:     "trusted",
	}

	if strings.EqualFold(filepath.Ext(cleanRel), ".md") {
		note, readErr := store.Read(cleanRel)
		switch {
		case readErr == nil:
			rec.SHA256 = note.Checksum
			rec.Visibility = store.EffectiveVisibility(note.Path, note.Meta)
			rec.Trust = vault.EffectiveTrust(note.Meta)
			if len(doctor.ScanSecrets(cleanRel, note.RawContent)) > 0 {
				rec.Action = "warn"
				rec.Reason = "secret_pattern_detected"
			} else if rec.Visibility == "private" {
				rec.Action = "isolated"
				rec.Reason = "visibility_private"
			} else {
				rec.Action = "recorded"
				rec.Reason = "verified"
			}
			return rec
		case errors.Is(readErr, vault.ErrNotFound):
			rec.Visibility = store.EffectiveVisibility(cleanRel, vault.Metadata{})
			rec.Action = "missing"
			rec.Reason = "not_found"
			return rec
		default:
			rec.Visibility = store.EffectiveVisibility(cleanRel, vault.Metadata{})
			if abs, _, resErr := store.ResolveSafe(cleanRel); resErr == nil {
				if data, fileErr := os.ReadFile(abs); fileErr == nil {
					rec.SHA256 = sha256HexBytes(data)
				}
			}
			rec.Action = "warn"
			rec.Reason = "frontmatter_error"
			return rec
		}
	}

	rec.Visibility = store.EffectiveVisibility(cleanRel, vault.Metadata{})
	abs, _, resErr := store.ResolveSafe(cleanRel)
	if resErr != nil {
		rec.Action = "missing"
		rec.Reason = "not_found"
		return rec
	}
	data, fileErr := os.ReadFile(abs)
	if fileErr != nil {
		rec.Action = "missing"
		rec.Reason = "not_found"
		return rec
	}
	rec.SHA256 = sha256HexBytes(data)
	rec.Action = "recorded"
	rec.Reason = "asset"
	return rec
}

func appendReceiptLines(stateDir string, now time.Time, entries []ReceiptEntry) error {
	receiptsDir := filepath.Join(stateDir, "receipts")

	receiptsMu.Lock()
	defer receiptsMu.Unlock()

	if err := os.MkdirAll(receiptsDir, 0o755); err != nil {
		return fmt.Errorf("create receipts dir: %w", err)
	}

	ledgerPath := filepath.Join(receiptsDir, now.UTC().Format("2006-01")+".jsonl")
	f, err := os.OpenFile(ledgerPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open receipt ledger %q: %w", ledgerPath, err)
	}
	defer func() {
		_ = f.Close()
	}()

	for _, entry := range entries {
		line, err := json.Marshal(entry)
		if err != nil {
			return fmt.Errorf("marshal receipt: %w", err)
		}
		line = append(line, '\n')
		if _, err := f.Write(line); err != nil {
			return fmt.Errorf("write receipt: %w", err)
		}
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync receipt ledger: %w", err)
	}
	return nil
}

func readReceiptFile(path string) ([]ReceiptEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open receipt file %q: %w", path, err)
	}
	defer func() {
		_ = f.Close()
	}()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var out []ReceiptEntry
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry ReceiptEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, fmt.Errorf("parse receipt line in %q: %w", path, err)
		}
		out = append(out, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan receipt file %q: %w", path, err)
	}
	return out, nil
}
