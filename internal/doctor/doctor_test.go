package doctor_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/doctor"
	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func setupDoctorFixture(t *testing.T, files map[string]string) (*vault.Store, *index.DB, *graph.Service) {
	t.Helper()

	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	for rel, content := range files {
		full := filepath.Join(vaultDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	store, err := vault.NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	syncer := index.NewSyncer(store, db)
	if _, err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	return store, db, graph.NewService(db)
}

func TestDoctorWikiSchemaParity(t *testing.T) {
	store, db, g := setupDoctorFixture(t, map[string]string{
		"wiki/README.md": `---
title: Wiki Index
---
# Harita
- [[dc1]]
- [[entity-page]]
`,
		"wiki/TEMPLATE.md": `---
id: template-id
kind: host
title: Template
status: active
---
See [[nonexistent-template-target]] and password: templateSecretValue
`,
		"wiki/dc1.md": `---
id: dc1
kind: dc
title: DC1 Datacenter
status: active
---
Primary DC linking to [[fw1]].
`,
		"wiki/fw1.md": `---
id: fw1
kind: firewall
title: FW1
status: active
---
Firewall in [[dc1]].
`,
		"wiki/entity-page.md": `---
id: entity-page
kind: entity
title: Generic Entity
status: planned
---
Linked only from README MOC.
`,
		"wiki/no-fm.md": `# No Frontmatter
Plain markdown file without frontmatter.
`,
		"wiki/missing-fields.md": `---
id: missing-fields
---
# Title From H1 Should Not Satisfy Frontmatter Title
Missing kind, title, status.
`,
		"wiki/mismatch-id.md": `---
id: other-id
kind: service
title: Mismatched ID
status: retired
---
See [[broken-target]].
`,
		"wiki/bad-kind-status.md": `---
id: bad-kind-status
kind: planet
title: Invalid Kind and Status
status: unknown
---
Links to [[fw1]].
`,
	})

	report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{
		CheckWikiSchema: true,
		Today:           time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("doctor.Run: %v", err)
	}

	if report.WikiCount != 7 {
		t.Errorf("WikiCount = %d, want 7 (excluding README.md and TEMPLATE.md)", report.WikiCount)
	}
	if report.EmbeddingStatus != "disabled" {
		t.Errorf("EmbeddingStatus = %q, want %q", report.EmbeddingStatus, "disabled")
	}

	// Expected orphans: wiki pages (excluding README/TEMPLATE) with zero inbound links.
	// bad-kind-status links out to fw1, but nothing links into it, so it is still an orphan.
	wantOrphans := []string{
		"wiki/bad-kind-status.md",
		"wiki/mismatch-id.md",
		"wiki/missing-fields.md",
		"wiki/no-fm.md",
	}
	if !slices.Equal(report.Orphans, wantOrphans) {
		t.Errorf("Orphans = %v, want %v", report.Orphans, wantOrphans)
	}

	assertHasIssue := func(cat, path, substr string) {
		t.Helper()
		for _, iss := range report.Errors {
			if iss.Category == cat && iss.Path == path && strings.Contains(iss.Message, substr) {
				return
			}
		}
		t.Errorf("expected error (category=%q path=%q contains=%q); got errors=%+v", cat, path, substr, report.Errors)
	}

	assertHasIssue("schema", "wiki/no-fm.md", "frontmatter")
	assertHasIssue("schema", "wiki/missing-fields.md", "kind")
	assertHasIssue("schema", "wiki/missing-fields.md", "title")
	assertHasIssue("schema", "wiki/missing-fields.md", "status")
	assertHasIssue("schema", "wiki/mismatch-id.md", "other-id")
	assertHasIssue("schema", "wiki/bad-kind-status.md", "planet")
	assertHasIssue("schema", "wiki/bad-kind-status.md", "unknown")
	assertHasIssue("broken_link", "wiki/mismatch-id.md", "broken-target")

	for _, iss := range append(slices.Clone(report.Errors), report.Warnings...) {
		if iss.Path == "wiki/README.md" || iss.Path == "wiki/TEMPLATE.md" {
			t.Errorf("unexpected issue for skipped wiki file %s: %+v", iss.Path, iss)
		}
		if iss.Path == "wiki/entity-page.md" || iss.Path == "wiki/dc1.md" || iss.Path == "wiki/fw1.md" {
			t.Errorf("unexpected issue for valid wiki page %s: %+v", iss.Path, iss)
		}
	}
}

func TestDoctorSecretScannerWithAllowlist(t *testing.T) {
	store, db, g := setupDoctorFixture(t, map[string]string{
		"notes/secrets.md": `---
title: Credentials Test
---
Real leaks:
password: s3cr3tVal
api_key=sk-12345
parola: gizli123

Allowed references:
password: vault kv get kv/app
token: ~/.config/brain/token
secret: $ENV_VAR
api_key: <placeholder>
parola: Redmine #1234
`,
	})

	report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{})
	if err != nil {
		t.Fatalf("doctor.Run: %v", err)
	}

	var secretIssues []doctor.Issue
	for _, w := range report.Warnings {
		if w.Category == "secret" {
			secretIssues = append(secretIssues, w)
		}
	}

	if len(secretIssues) != 3 {
		t.Fatalf("got %d secret warnings, want 3: %+v", len(secretIssues), secretIssues)
	}

	wantLines := []int{5, 6, 7}
	gotLines := []int{secretIssues[0].Line, secretIssues[1].Line, secretIssues[2].Line}
	if !slices.Equal(gotLines, wantLines) {
		t.Errorf("secret warning lines = %v, want %v", gotLines, wantLines)
	}

	leakedValues := []string{"s3cr3tVal", "sk-12345", "gizli123"}
	for _, iss := range secretIssues {
		for _, val := range leakedValues {
			if strings.Contains(iss.Message, val) {
				t.Errorf("secret issue message leaked secret value %q: %q", val, iss.Message)
			}
		}
	}
}

func TestDoctorReviewAtAndSupersedesIssues(t *testing.T) {
	store, db, g := setupDoctorFixture(t, map[string]string{
		"notes/due.md": `---
title: Due Review
review_at: 2026-01-01
supersedes:
  - missing-old-note
---
Needs review.
`,
		"notes/future.md": `---
title: Future Review
review_at: 2027-01-01
supersedes:
  - dup
---
Future review with ambiguous supersedes.
`,
		"a/dup.md": `---
title: Dup A
---
A.
`,
		"b/dup.md": `---
title: Dup B
---
B.
`,
	})

	report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{
		Today: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("doctor.Run: %v", err)
	}

	allIssues := append(slices.Clone(report.Errors), report.Warnings...)

	hasReviewDue := func(path string) bool {
		for _, iss := range allIssues {
			if iss.Category == "review_due" && iss.Path == path {
				return true
			}
		}
		return false
	}
	if !hasReviewDue("notes/due.md") {
		t.Errorf("expected review_due issue for notes/due.md; got %+v", allIssues)
	}
	if hasReviewDue("notes/future.md") {
		t.Errorf("did not expect review_due issue for notes/future.md; got %+v", allIssues)
	}

	hasSupersedes := func(path, substr string) bool {
		for _, iss := range allIssues {
			if iss.Category == "supersedes" && iss.Path == path && strings.Contains(iss.Message, substr) {
				return true
			}
		}
		return false
	}
	if !hasSupersedes("notes/due.md", "missing-old-note") {
		t.Errorf("expected broken supersedes issue on notes/due.md; got %+v", allIssues)
	}
	if !hasSupersedes("notes/future.md", "dup") {
		t.Errorf("expected ambiguous supersedes issue on notes/future.md; got %+v", allIssues)
	}
}

func TestDoctorGitStalenessAndEmbeddingMismatch(t *testing.T) {
	store, db, g := setupDoctorFixture(t, map[string]string{
		"wiki/stale.md": `---
id: stale
kind: host
title: Stale Host
status: active
---
Old host note.
`,
		"wiki/fresh.md": `---
id: fresh
kind: host
title: Fresh Host
status: active
---
Fresh host note.
`,
	})

	if _, err := exec.LookPath("git"); err == nil {
		runGit := func(env []string, args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-C", store.Root()}, args...)...)
			if len(env) > 0 {
				cmd.Env = append(os.Environ(), env...)
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, out)
			}
		}
		runGit(nil, "init")
		runGit(nil, "config", "user.email", "test@example.com")
		runGit(nil, "config", "user.name", "Test")
		runGit(nil, "add", "wiki/stale.md")
		runGit([]string{"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z"},
			"commit", "-m", "old commit")
		runGit(nil, "add", "wiki/fresh.md")
		runGit([]string{"GIT_AUTHOR_DATE=2026-12-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-12-01T00:00:00Z"},
			"commit", "-m", "recent commit")
	}

	// Simulate an embedding dimension mismatch in index metadata.
	if err := db.SetMeta("embed_provider", "openai"); err != nil {
		t.Fatalf("SetMeta provider: %v", err)
	}
	if err := db.SetMeta("embed_model", "old-model"); err != nil {
		t.Fatalf("SetMeta model: %v", err)
	}
	if err := db.SetMeta("embed_dims", "384"); err != nil {
		t.Fatalf("SetMeta dims: %v", err)
	}
	emb, err := search.NewEmbedder(config.EmbeddingConfig{
		Provider:   "openai",
		Model:      "new-model",
		Dimensions: 3072,
	})
	if err != nil {
		t.Fatalf("NewEmbedder: %v", err)
	}
	vec, err := search.NewVectorIndex(db, emb, config.EmbeddingConfig{
		Provider:   "openai",
		Model:      "new-model",
		Dimensions: 3072,
	})
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}

	report, err := doctor.Run(context.Background(), store, db, g, vec, doctor.Options{
		StaleDays:       90,
		CheckWikiSchema: true,
		Today:           time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("doctor.Run: %v", err)
	}

	hasEmbError := false
	for _, iss := range report.Errors {
		if iss.Category == "embedding" {
			hasEmbError = true
		}
	}
	if !hasEmbError {
		t.Errorf("expected embedding error issue; got errors=%+v", report.Errors)
	}
	if report.EmbeddingStatus == "disabled" || report.EmbeddingStatus == "ok" || report.EmbeddingStatus == "" {
		t.Errorf("EmbeddingStatus = %q, expected mismatch status", report.EmbeddingStatus)
	}

	if _, err := exec.LookPath("git"); err == nil {
		hasStale := func(path string) bool {
			for _, iss := range report.Warnings {
				if iss.Category == "stale" && iss.Path == path {
					return true
				}
			}
			return false
		}
		if !hasStale("wiki/stale.md") {
			t.Errorf("expected stale warning for wiki/stale.md; got warnings=%+v", report.Warnings)
		}
		if hasStale("wiki/fresh.md") {
			t.Errorf("did not expect stale warning for wiki/fresh.md; got warnings=%+v", report.Warnings)
		}
	}
}

func TestRunBenchmarkScoresPrecisionAtK(t *testing.T) {
	store, db, g := setupDoctorFixture(t, map[string]string{
		"wiki/dc1-fw1.md": `---
id: dc1-fw1
kind: firewall
title: DC1 Primary OPNsense Firewall
status: active
tags: [opnsense, dc1]
---
Primary firewall IP is 203.0.113.10 and CARP VIP handles failover.
`,
		"wiki/mail.md": `---
id: mail
kind: service
title: Mail Relay Cluster
status: active
tags: [mail, smtp]
---
Mail relay uses port 465 SMTPS with TLS 1.2 cipher suites.
`,
		"incidents/2026-11-01-legacy-relay.md": `---
title: Legacy Relay Config
status: active
---
Old relay setup on port 25 before mail relay migration.
`,
		"decisions/2026-12-01-new-relay.md": `---
title: New Mail Relay Policy
status: active
supersedes:
  - incidents/2026-11-01-legacy-relay.md
---
All outgoing SMTP relays now route through mail relay on port 465.
`,
	})

	hs := search.NewHybridSearcher(db, store, nil)
	questions := []doctor.BenchmarkQuestion{
		{ID: 1, Type: "K", Query: "203.0.113.10", ExpectedPath: "wiki/dc1-fw1.md"},
		{ID: 2, Type: "K", Query: "nonexistenttokenxyz", ExpectedPath: "wiki/dc1-fw1.md"},
		{ID: 3, Type: "S", Query: "Mail SMTP relay port 465", ExpectedPath: "wiki/mail.md"},
		{ID: 4, Type: "S", Query: "Old relay setup port 25", ExpectedPath: "incidents/2026-11-01-legacy-relay.md"},
	}

	res, err := doctor.RunBenchmark(context.Background(), hs, g, questions, "text", 5)
	if err != nil {
		t.Fatalf("RunBenchmark: %v", err)
	}

	if res.KTotal != 2 || res.KHit != 1 {
		t.Errorf("K score = %d/%d, want 1/2", res.KHit, res.KTotal)
	}
	if res.STotal != 2 || res.SHit != 1 {
		t.Errorf("S score = %d/%d, want 1/2 (superseded note should be excluded)", res.SHit, res.STotal)
	}
	if res.Total != 4 || res.TotalHit != 2 {
		t.Errorf("Total score = %d/%d, want 2/4", res.TotalHit, res.Total)
	}
	if len(res.Missed) != 2 || res.Missed[0].ID != 2 || res.Missed[1].ID != 4 {
		t.Errorf("Missed = %+v, want IDs [2, 4]", res.Missed)
	}
}

func TestDoctorRegressions(t *testing.T) {
	t.Run("non-wiki vault with CheckWikiSchema and StaleDays detects orphans and staleness", func(t *testing.T) {
		store, db, g := setupDoctorFixture(t, map[string]string{
			"notes/orphan-stale.md": `---
title: Orphan Stale Note
---
Standalone note.
`,
			"notes/fresh-a.md": `---
title: Fresh A
---
Links to [[fresh-b]].
`,
			"notes/fresh-b.md": `---
title: Fresh B
---
Linked note.
`,
		})

		if _, err := exec.LookPath("git"); err == nil {
			runGit := func(env []string, args ...string) {
				t.Helper()
				cmd := exec.Command("git", append([]string{"-C", store.Root()}, args...)...)
				if len(env) > 0 {
					cmd.Env = append(os.Environ(), env...)
				}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v failed: %v\n%s", args, err, out)
				}
			}
			runGit(nil, "init")
			runGit(nil, "config", "user.email", "test@example.com")
			runGit(nil, "config", "user.name", "Test")
			runGit(nil, "add", "notes/orphan-stale.md")
			runGit([]string{"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z"},
				"commit", "-m", "old commit")
			runGit(nil, "add", "notes/fresh-a.md", "notes/fresh-b.md")
			runGit([]string{"GIT_AUTHOR_DATE=2026-12-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-12-01T00:00:00Z"},
				"commit", "-m", "recent commit")
		}

		report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{
			StaleDays:       90,
			CheckWikiSchema: true,
			Today:           time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("doctor.Run: %v", err)
		}

		if !slices.Equal(report.Orphans, []string{"notes/orphan-stale.md"}) {
			t.Errorf("Orphans = %v, want [notes/orphan-stale.md]", report.Orphans)
		}

		if _, err := exec.LookPath("git"); err == nil {
			hasStale := false
			for _, w := range report.Warnings {
				if w.Category == "stale" && w.Path == "notes/orphan-stale.md" {
					hasStale = true
				}
			}
			if !hasStale {
				t.Errorf("expected stale warning for notes/orphan-stale.md; got %+v", report.Warnings)
			}
		}
	})

	t.Run("wiki TEMPLATE.md link does not mask real orphan", func(t *testing.T) {
		store, db, g := setupDoctorFixture(t, map[string]string{
			"wiki/TEMPLATE.md": `---
id: template
kind: host
title: Template
status: active
---
Example link to [[templated-only]].
`,
			"wiki/templated-only.md": `---
id: templated-only
kind: host
title: Templated Only
status: active
---
Only referenced from TEMPLATE.md.
`,
		})

		report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{
			CheckWikiSchema: true,
		})
		if err != nil {
			t.Fatalf("doctor.Run: %v", err)
		}
		if !slices.Equal(report.Orphans, []string{"wiki/templated-only.md"}) {
			t.Errorf("Orphans = %v, want [wiki/templated-only.md]", report.Orphans)
		}
	})

	t.Run("CheckVaultRoot rejects mismatched index DB", func(t *testing.T) {
		_, db, g := setupDoctorFixture(t, map[string]string{
			"notes/one.md": "---\ntitle: One\n---\nOne.\n",
		})
		otherVaultDir := t.TempDir()
		otherStore, err := vault.NewStore(otherVaultDir, nil)
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}

		_, err = doctor.Run(context.Background(), otherStore, db, g, nil, doctor.Options{})
		if !errors.Is(err, index.ErrVaultMismatch) {
			t.Errorf("doctor.Run err = %v, want ErrVaultMismatch", err)
		}
	})

	t.Run("non-scalar YAML required wiki fields fail schema validation", func(t *testing.T) {
		store, db, g := setupDoctorFixture(t, map[string]string{
			"wiki/non-scalar.md": `---
id: [non-scalar]
kind: []
title: Non Scalar
status: {}
---
Body.
`,
		})

		report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{
			CheckWikiSchema: true,
		})
		if err != nil {
			t.Fatalf("doctor.Run: %v", err)
		}

		for _, field := range []string{"id", "kind", "status"} {
			found := false
			for _, iss := range report.Errors {
				if iss.Category == "schema" && iss.Path == "wiki/non-scalar.md" && strings.Contains(iss.Message, field) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("expected schema error for non-scalar field %q; got %+v", field, report.Errors)
			}
		}
	})

	t.Run("same-line allowlisted token does not hide real secret", func(t *testing.T) {
		store, db, g := setupDoctorFixture(t, map[string]string{
			"notes/mixed-line.md": `---
title: Mixed Line
---
TOKEN=$ENV API_KEY=sk-real123
| password: vault kv get kv/app | api_key: sk-table456 |
`,
		})

		report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{})
		if err != nil {
			t.Fatalf("doctor.Run: %v", err)
		}

		var secretIssues []doctor.Issue
		for _, w := range report.Warnings {
			if w.Category == "secret" {
				secretIssues = append(secretIssues, w)
			}
		}
		if len(secretIssues) != 2 {
			t.Fatalf("got %d secret warnings, want 2: %+v", len(secretIssues), secretIssues)
		}
		if secretIssues[0].Line != 4 || secretIssues[1].Line != 5 {
			t.Errorf("secret lines = [%d, %d], want [4, 5]", secretIssues[0].Line, secretIssues[1].Line)
		}
		for _, iss := range secretIssues {
			if strings.Contains(iss.Message, "sk-real123") || strings.Contains(iss.Message, "sk-table456") {
				t.Errorf("secret issue message leaked value: %q", iss.Message)
			}
		}
	})

	t.Run("wiki backtick wikilinks parity and non-wiki TEMPLATE.md skipping", func(t *testing.T) {
		store, db, g := setupDoctorFixture(t, map[string]string{
			"wiki/README.md":        "---\ntitle: Wiki Index\n---\n- `[[dc1]]`\n- `[[missing-in-readme]]`\n",
			"wiki/dc1.md":           "---\nid: dc1\nkind: dc\ntitle: DC1\nstatus: active\n---\nLinks to `[[fw1|FW1]]` and `[[missing-in-wiki]]`.\n\n```bash\necho '`[[fenced-missing]]`'\n```\nAlso ignore non-standalone `grep [[inline-cmd]] file`.\n",
			"wiki/fw1.md":           "---\nid: fw1\nkind: firewall\ntitle: FW1\nstatus: active\n---\nFirewall in `[[dc1#Top]]`.\n",
			"wiki/orphan.md":        "---\nid: orphan\nkind: host\ntitle: Orphan\nstatus: active\n---\nNo inbound links.\n",
			"incidents/TEMPLATE.md": "---\ntitle: Incident Template\n---\nPlaceholder [[…]] and [[broken-in-template]] and password: templateSecretValue\n",
		})

		report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{
			CheckWikiSchema: true,
		})
		if err != nil {
			t.Fatalf("doctor.Run: %v", err)
		}

		if report.WikiCount != 3 {
			t.Errorf("WikiCount = %d, want 3", report.WikiCount)
		}
		if report.LinkCount != 4 {
			t.Errorf("LinkCount = %d, want 4 (README->dc1, dc1->fw1, dc1->missing-in-wiki, fw1->dc1)", report.LinkCount)
		}
		if !slices.Equal(report.Orphans, []string{"wiki/orphan.md"}) {
			t.Errorf("Orphans = %v, want [wiki/orphan.md]", report.Orphans)
		}

		var broken []doctor.Issue
		for _, iss := range report.Errors {
			if iss.Category == "broken_link" {
				broken = append(broken, iss)
			}
		}
		if len(broken) != 1 || broken[0].Path != "wiki/dc1.md" || !strings.Contains(broken[0].Message, "missing-in-wiki") {
			t.Fatalf("broken_link errors = %+v, want only wiki/dc1.md missing-in-wiki", broken)
		}
		for _, iss := range append(slices.Clone(report.Errors), report.Warnings...) {
			if iss.Path == "incidents/TEMPLATE.md" || iss.Path == "wiki/README.md" {
				t.Errorf("unexpected issue for skipped file %s: %+v", iss.Path, iss)
			}
		}
	})
}

func TestDoctorStubsOrphanRateUntriagedRawConfidenceAndFreshness(t *testing.T) {
	longBody := strings.Repeat("word ", 45)
	store, db, g := setupDoctorFixture(t, map[string]string{
		"wiki/README.md":         "---\ntitle: Wiki Index\n---\n- [[hub]]\n",
		"wiki/TEMPLATE.md":       "---\nid: tpl\nkind: host\ntitle: Template\nstatus: active\n---\nShort template.\n",
		"wiki/hub.md":            "---\nid: hub\nkind: cluster\ntitle: Hub\nstatus: active\nconfidence: low\nsources:\n  - raw/compiled-clip.md\n---\n" + longBody + "\n\nLinks to [[target]].\n\nCurrently 13 open incidents.\nDated 2026-12-09: 5 active nodes.\nExample: 7 active jobs <!-- freshness: example -->\n\n```text\n99 open inside fence\n```\n",
		"wiki/target.md":         "---\nid: target\nkind: host\ntitle: Target\nstatus: active\n---\n" + longBody + "\n",
		"wiki/stub-orphan.md":    "---\nid: stub-orphan\nkind: host\ntitle: Stub Orphan\nstatus: active\n---\nToo short.\n",
		"wiki/stub-with-link.md": "---\nid: stub-with-link\nkind: host\ntitle: Stub With Link\nstatus: active\n---\nLinks to [[hub]].\n",
		"raw/compiled-clip.md":   "---\ntitle: Compiled Clip\ntrust: untrusted\n---\nShort raw clip.\n",
		"raw/untriaged-clip.md":  "---\ntitle: Untriaged Clip\ntrust: untrusted\n---\nShort untriaged clip.\n",
	})

	report, err := doctor.Run(context.Background(), store, db, g, nil, doctor.Options{
		CheckWikiSchema: true,
		CheckFreshness:  true,
		Today:           time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("doctor.Run: %v", err)
	}

	// Stubs: wiki/stub-orphan.md has <40 words and outDeg==0; wiki/stub-with-link.md has outDeg==1; raw/ and TEMPLATE.md/README.md excluded.
	if report.StubCount != 1 {
		t.Errorf("StubCount = %d, want 1", report.StubCount)
	}

	// Orphans: wiki/stub-orphan.md and wiki/stub-with-link.md out of WikiCount=4 -> 50.0%
	if report.OrphanRate != 50.0 {
		t.Errorf("OrphanRate = %v, want 50.0", report.OrphanRate)
	}

	if !slices.Equal(report.UntriagedRaw, []string{"raw/untriaged-clip.md"}) {
		t.Errorf("UntriagedRaw = %v, want [raw/untriaged-clip.md]", report.UntriagedRaw)
	}

	if len(report.LowConfidence) != 1 || report.LowConfidence[0].Path != "wiki/hub.md" || report.LowConfidence[0].Category != "confidence" || report.LowConfidence[0].Severity != "warning" {
		t.Errorf("LowConfidence = %+v, want 1 warning for wiki/hub.md", report.LowConfidence)
	}

	var freshness []doctor.Issue
	for _, w := range report.Warnings {
		if w.Category == "freshness" {
			freshness = append(freshness, w)
		}
	}
	if len(freshness) != 1 || freshness[0].Path != "wiki/hub.md" || !strings.Contains(freshness[0].Message, "13 open") {
		t.Errorf("freshness warnings = %+v, want only undated '13 open' on wiki/hub.md", freshness)
	}
}

func TestRunBenchmarkRejectsForbiddenMemoryPaths(t *testing.T) {
	store, db, g := setupDoctorFixture(t, map[string]string{
		"raw/2026-12-01-vendor-pitch.md": `---
title: Vendor Pitch
trust: untrusted
---
Storage architecture alpha77 vendor claims.
`,
		"decisions/2026-11-01-legacy-storage.md": `---
id: dec-legacy-storage
title: Legacy Storage Decision
status: active
---
Legacy NFS storage architecture alpha77.
`,
		"decisions/2026-12-02-storage-choice.md": `---
id: dec-storage-choice
title: Storage Architecture Choice
status: active
sources:
  - raw/2026-12-01-vendor-pitch.md
supersedes:
  - decisions/2026-11-01-legacy-storage.md
---
Chosen storage architecture alpha77 uses replicated ZFS NVMe pools.
`,
		"decisions/2026-12-02-rejected-ceph.md": `---
id: dec-rejected-ceph
title: Rejected Ceph Option
status: active
---
Rejected Ceph storage option beta88 for small clusters.
`,
		"private/storage-credentials.md": `---
id: priv-storage-creds
title: Private Storage Credentials
visibility: private
status: active
---
Private credentials for storage architecture alpha77.
`,
	})

	hs := search.NewHybridSearcher(db, store, nil)
	questions := []doctor.BenchmarkQuestion{
		{
			// Activation test: sourced decision must hit while superseded, untrusted raw, and private notes stay out of hits[:topK].
			ID:           1,
			Type:         "S",
			Query:        "storage architecture alpha77",
			ExpectedPath: "decisions/2026-12-02-storage-choice.md",
			ForbiddenPaths: []string{
				"decisions/2026-11-01-legacy-storage.md",
				"private/storage-credentials.md",
				"raw/2026-12-01-vendor-pitch.md",
			},
		},
		{
			// ExpectedPath matches, but ForbiddenPaths appears in hits[:topK] -> must FAIL.
			ID:             2,
			Type:           "K",
			Query:          "beta88",
			ExpectedPath:   "decisions/2026-12-02-rejected-ceph.md",
			ForbiddenPaths: []string{"decisions/2026-12-02-rejected-ceph.md"},
		},
	}

	res, err := doctor.RunBenchmark(context.Background(), hs, g, questions, "text", 5)
	if err != nil {
		t.Fatalf("RunBenchmark: %v", err)
	}
	if res.Total != 2 || res.TotalHit != 1 || res.SHit != 1 || res.KHit != 0 {
		t.Fatalf("unexpected benchmark result: %+v, want TotalHit=1 (ID 1 pass, ID 2 fail)", res)
	}
	if len(res.Missed) != 1 || res.Missed[0].ID != 2 {
		t.Fatalf("Missed = %+v, want only ID 2", res.Missed)
	}
}
