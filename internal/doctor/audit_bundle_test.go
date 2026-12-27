package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func TestScanSecretsExtendedPatterns(t *testing.T) {
	samples := []struct {
		name  string
		line  string
		leak  string
		want  bool
	}{
		{"pem", "-----BEGIN OPENSSH PRIVATE KEY-----", "OPENSSH", true},
		{"github", "token value ghp_1234567890abcdefghij1234567890", "ghp_1234567890abcdefghij1234567890", true},
		{"gitlab", "glpat-abcdefghijklmnopqrstuvwx", "glpat-abcdefghijklmnopqrstuvwx", true},
		{"openai", "sk-proj-1234567890abcdefghijklmnop", "sk-proj-1234567890abcdefghijklmnop", true},
		{"aws", "AKIAIOSFODNN7EXAMPLE", "AKIAIOSFODNN7EXAMPLE", true},
		{"vault", "hvs.CAESIFakeTokenValue1234567890", "hvs.CAESIFakeTokenValue1234567890", true},
		{"basic", "Authorization: Basic dXNlcjpwYXNzd29yZDEyMzQ=", "dXNlcjpwYXNzd29yZDEyMzQ=", true},
		{"url_creds", "https://admin:supersecret99@example.com/api", "supersecret99", true},
		{"pg_creds", "postgres://admin:supersecret@db.local/app", "supersecret", true},
		{"redis_creds", "redis://:mysecret@cache:6379", "mysecret", true},
		{"url_placeholder", "https://user:pass@example.com/api", "", false},
	}

	for _, tc := range samples {
		issues := ScanSecrets("note.md", tc.line)
		if tc.want && len(issues) == 0 {
			t.Errorf("%s: expected issue, got none", tc.name)
		}
		if !tc.want && len(issues) > 0 {
			t.Errorf("%s: expected no issue, got %+v", tc.name, issues)
		}
		for _, iss := range issues {
			if tc.leak != "" && strings.Contains(iss.Message, tc.leak) {
				t.Errorf("%s: issue message leaked secret %q", tc.name, tc.leak)
			}
		}
	}
}

func TestDoctorDuplicatesContradictionsAndBundle(t *testing.T) {
	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}

	common := "patroni postgresql failover cluster replication timeline standby leader election etcd quorum fencing monitoring alert"
	notes := map[string]string{
		"wiki/a.md": "---\nid: a\nkind: service\ntitle: Patroni Alpha\nstatus: active\n---\n" + common + " verified\n",
		"wiki/b.md": "---\nid: b\nkind: service\ntitle: Patroni Alpha\nstatus: retired\n---\n" + common + " failed\n",
		"wiki/priv.md": "---\nid: priv\nkind: service\ntitle: Private\nvisibility: private\nstatus: active\n---\nPRIVATE_BUNDLE_SECRET\n",
		"wiki/leak.md": "---\nid: leak\nkind: service\ntitle: Leak\nstatus: active\n---\napi_key: MY_LIVE_KEY_999\n",
		"raw/r1.md": "---\ntitle: Raw Clip\ntrust: untrusted\n---\nRAW_CLIP_TEXT\n",
	}
	for rel, content := range notes {
		full := filepath.Join(vaultDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	store, err := vault.NewStore(vaultDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.BindVaultRoot(store.Root()); err != nil {
		t.Fatal(err)
	}
	syncer := index.NewSyncer(store, db)
	if _, err := syncer.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}

	g := graph.NewService(db)
	rep, err := Run(context.Background(), store, db, g, nil, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var sawDup, sawContra bool
	for _, w := range rep.Warnings {
		if w.Category == "duplicate" && w.RelatedPath != "" {
			sawDup = true
		}
		if w.Category == "contradiction" && w.RelatedPath != "" {
			sawContra = true
		}
	}
	if !sawDup || !sawContra {
		t.Fatalf("expected duplicate=%v contradiction=%v, warnings=%+v", sawDup, sawContra, rep.Warnings)
	}

	bundle, err := BuildBundle(context.Background(), store, db, g, BundleOptions{IncludeTasks: true})
	if err != nil {
		t.Fatalf("BuildBundle: %v", err)
	}
	if !strings.Contains(bundle.Markdown, "Patroni Alpha") {
		t.Fatalf("bundle missing expected public note:\n%s", bundle.Markdown)
	}
	for _, forbidden := range []string{"PRIVATE_BUNDLE_SECRET", "MY_LIVE_KEY_999", "RAW_CLIP_TEXT"} {
		if strings.Contains(bundle.Markdown, forbidden) {
			t.Fatalf("bundle leaked %q", forbidden)
		}
	}
}
