package graph_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func TestTargetResolutionPrecedenceAndAmbiguity(t *testing.T) {
	t.Run("exact path beats basename fallback and id beats stem", func(t *testing.T) {
		svc := setupGraphService(t, map[string]string{
			"plan.md": `---
title: Root Plan
---
Root plan.
`,
			"notes/a/plan.md": `---
title: Plan A
---
Plan A.
`,
			"notes/b/plan.md": `---
title: Plan B
---
Plan B.
`,
			"wiki/dc1-fw1.md": `---
id: dc1-fw1
title: DC1 FW1
---
Primary firewall.
`,
			"other/dc1-fw1.md": `---
title: Duplicate Stem Without ID
---
Other note.
`,
			"wiki/brain.md": `---
id: brain-node
title: Brain
---
See [[dc1-fw1]] and [[wiki/brain#Ağ]].
`,
			"notes/unique-item.md": `---
title: Unique Item
---
Unique note.
`,
		})

		cases := []struct {
			raw        string
			wantPath   string
			wantReason string
		}{
			{"plan.md", "plan.md", ""},
			{"notes/a/plan.md", "notes/a/plan.md", ""},
			{"plan", "", "ambiguous"},
			{"dc1-fw1", "wiki/dc1-fw1.md", ""},
			{"wiki/brain", "wiki/brain.md", ""},
			{"unique-item", "notes/unique-item.md", ""},
			{"unique-item.md", "notes/unique-item.md", ""},
			{"missing/plan.md", "", "not_found"},
			{"does-not-exist", "", "not_found"},
		}

		for _, tc := range cases {
			gotPath, gotReason := svc.ResolveTarget(tc.raw)
			if gotPath != tc.wantPath || gotReason != tc.wantReason {
				t.Errorf("ResolveTarget(%q) = (%q, %q), want (%q, %q)", tc.raw, gotPath, gotReason, tc.wantPath, tc.wantReason)
			}
		}
	})

	t.Run("duplicate basename without root file is ambiguous and reported in broken links", func(t *testing.T) {
		svc := setupGraphService(t, map[string]string{
			"notes/a/plan.md": `---
title: Plan A
---
Plan A.
`,
			"notes/b/plan.md": `---
title: Plan B
---
Plan B.
`,
			"notes/dup1.md": `---
id: shared-id
title: Dup 1
---
Dup 1.
`,
			"notes/dup2.md": `---
id: shared-id
title: Dup 2
---
Dup 2.
`,
			"notes/caller.md": `---
title: Caller
---
Ambiguous link [[plan.md]] and missing [[nope]].
`,
		})

		if gotPath, gotReason := svc.ResolveTarget("plan.md"); gotPath != "" || gotReason != "ambiguous" {
			t.Fatalf("ResolveTarget(\"plan.md\") = (%q, %q), want (\"\", \"ambiguous\")", gotPath, gotReason)
		}
		if gotPath, gotReason := svc.ResolveTarget("shared-id"); gotPath != "" || gotReason != "ambiguous" {
			t.Fatalf("ResolveTarget(\"shared-id\") = (%q, %q), want (\"\", \"ambiguous\")", gotPath, gotReason)
		}

		broken, err := svc.BrokenLinks()
		if err != nil {
			t.Fatalf("BrokenLinks: %v", err)
		}
		if len(broken) != 2 {
			t.Fatalf("BrokenLinks len = %d, want 2 (%+v)", len(broken), broken)
		}
		if broken[0].TargetRaw != "nope" || broken[0].Reason != "not_found" || broken[0].SourcePath != "notes/caller.md" {
			t.Errorf("broken[0] = %+v, want not_found nope from notes/caller.md", broken[0])
		}
		if broken[1].TargetRaw != "plan.md" || broken[1].Reason != "ambiguous" || broken[1].SourcePath != "notes/caller.md" {
			t.Errorf("broken[1] = %+v, want ambiguous plan.md from notes/caller.md", broken[1])
		}
	})
}

func TestSupersedesExcludesTargetFromSearch(t *testing.T) {
	ctx := context.Background()
	store, db, syncer := setupTestVault(t, map[string]string{
		"decisions/old.md": `---
id: dec-old
title: Old Failover Decision
status: active
---
Original ha-failover architecture.
`,
		"decisions/new.md": `---
id: dec-new
title: New Failover Decision
status: active
supersedes:
  - decisions/old.md
  - decisions/missing-target.md
---
Updated ha-failover architecture.
`,
		"decisions/keep-retired.md": `---
title: Kept Despite Retired Superseder
status: active
---
Still valid ha-failover note.
`,
		"decisions/retired-superseder.md": `---
title: Retired Superseder
status: retired
supersedes:
  - decisions/keep-retired.md
---
Retired decision.
`,
		"decisions/keep-untrusted.md": `---
title: Kept Despite Untrusted Superseder
status: active
---
Still valid despite untrusted link.
`,
		"decisions/untrusted-superseder.md": `---
title: Untrusted Superseder
trust: untrusted
supersedes:
  - decisions/keep-untrusted.md
---
Untrusted note.
`,
		"private/superseder.md": `---
title: Private Active Superseder
visibility: private
status: active
supersedes:
  - decisions/private-superseded.md
  - decisions/private-missing.md
---
Private active decision.
`,
		"decisions/private-superseded.md": `---
title: Superseded By Private
status: active
---
Superseded by private active note.
`,
	})

	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	svc := graph.NewService(db)
	excludedAll, issuesAll, err := svc.SupersededPaths()
	if err != nil {
		t.Fatalf("SupersededPaths: %v", err)
	}

	if !excludedAll["decisions/old.md"] {
		t.Errorf("expected decisions/old.md in SupersededPaths, got %+v", excludedAll)
	}
	if !excludedAll["decisions/private-superseded.md"] {
		t.Errorf("expected decisions/private-superseded.md in SupersededPaths, got %+v", excludedAll)
	}
	if excludedAll["decisions/keep-retired.md"] {
		t.Errorf("retired note should not supersede decisions/keep-retired.md")
	}
	if excludedAll["decisions/keep-untrusted.md"] {
		t.Errorf("untrusted note should not supersede decisions/keep-untrusted.md")
	}
	if len(issuesAll) != 2 {
		t.Errorf("SupersededPaths issues len = %d, want 2 (%+v)", len(issuesAll), issuesAll)
	}

	excludedInternal, issuesInternal, err := svc.SupersededPathsForAudience("internal")
	if err != nil {
		t.Fatalf("SupersededPathsForAudience(internal): %v", err)
	}
	if !excludedInternal["decisions/old.md"] {
		t.Errorf("expected decisions/old.md in internal SupersededPathsForAudience, got %+v", excludedInternal)
	}
	if excludedInternal["decisions/private-superseded.md"] {
		t.Errorf("private note must not supersede decisions/private-superseded.md for internal audience")
	}
	if len(issuesInternal) != 1 || issuesInternal[0].TargetRaw != "decisions/missing-target.md" || issuesInternal[0].Reason != "not_found" {
		t.Errorf("SupersededPathsForAudience(internal) issues = %+v, want only decisions/missing-target.md", issuesInternal)
	}

	excludedPrivate, issuesPrivate, err := svc.SupersededPathsForAudience("private")
	if err != nil {
		t.Fatalf("SupersededPathsForAudience(private): %v", err)
	}
	if !excludedPrivate["decisions/old.md"] || !excludedPrivate["decisions/private-superseded.md"] {
		t.Errorf("expected both superseded paths for private audience, got %+v", excludedPrivate)
	}
	if len(issuesPrivate) != 2 {
		t.Errorf("SupersededPathsForAudience(private) issues len = %d, want 2 (%+v)", len(issuesPrivate), issuesPrivate)
	}

	hs := search.NewHybridSearcher(db, store, nil)
	hits, err := hs.Search(ctx, search.Query{Text: "ha-failover", Mode: "text"}, excludedInternal)
	if err != nil {
		t.Fatalf("Search default: %v", err)
	}
	paths := hitPaths(hits)
	if slices.Contains(paths, "decisions/old.md") {
		t.Errorf("expected decisions/old.md to be excluded from search, got %v", paths)
	}
	if !slices.Contains(paths, "decisions/new.md") {
		t.Errorf("expected decisions/new.md in search results, got %v", paths)
	}

	allHits, err := hs.Search(ctx, search.Query{Text: "ha-failover", Mode: "text", IncludeSuperseded: true}, excludedInternal)
	if err != nil {
		t.Fatalf("Search IncludeSuperseded: %v", err)
	}
	allPaths := hitPaths(allHits)
	if !slices.Contains(allPaths, "decisions/old.md") || !slices.Contains(allPaths, "decisions/new.md") {
		t.Errorf("expected both old.md and new.md when IncludeSuperseded=true, got %v", allPaths)
	}
}

func TestContextNHopAndPrivacyFilter(t *testing.T) {
	svc := setupGraphService(t, map[string]string{
		"wiki/center.md": `---
id: center-node
title: Center Node
kind: host
status: active
---
Outgoing to [[hop1-out]], [[secret-hop1]], [[key]], and [[shared-plan]].
`,
		"wiki/hop1-out.md": `---
id: hop1-out
title: Hop 1 Out
kind: service
status: active
---
Next hop [[hop2]].
`,
		"wiki/hop1-in.md": `---
id: hop1-in
title: Hop 1 In
kind: runbook
status: active
---
Backlink to [[center-node]].
`,
		"wiki/hop2.md": `---
id: hop2
title: Hop 2
kind: entity
status: active
---
Next hop [[hop3]].
`,
		"wiki/hop3.md": `---
id: hop3
title: Hop 3
kind: entity
status: active
---
Next hop [[hop4]].
`,
		"wiki/hop4.md": `---
id: hop4
title: Hop 4
kind: entity
status: active
---
Four hops out.
`,
		"wiki/plan.md": `---
id: shared-plan
title: Visible Plan
kind: entity
status: active
---
Visible plan colliding on id/stem with secrets/plan.md.
`,
		"secrets/plan.md": `---
id: shared-plan
title: Secret Plan
---
Sensitive dir plan without explicit visibility field.
`,
		"secrets/key.md": `---
id: secret-key
title: Secret Key
---
Sensitive dir note without explicit visibility: private frontmatter.
`,
		"private/secret-hop1.md": `---
id: secret-hop1
title: Secret Hop 1
visibility: private
---
Points to [[behind-secret]].
`,
		"wiki/behind-secret.md": `---
id: behind-secret
title: Behind Secret
---
Should not be discovered via private node.
`,
		"secrets/dup-a.md": `---
id: priv-dup
title: Private Dup A
---
Private dup A.
`,
		"secrets/dup-b.md": `---
id: priv-dup
title: Private Dup B
---
Private dup B.
`,
		"wiki/vis-a.md": `---
id: vis-dup
title: Visible Dup A
---
Visible dup A.
`,
		"wiki/vis-b.md": `---
id: vis-dup
title: Visible Dup B
---
Visible dup B.
`,
	})

	// Lower depth clamping: depth=0 -> 1 hop.
	ctx0, err := svc.Context("center-node", 0, "internal")
	if err != nil {
		t.Fatalf("Context 0-hop (clamped to 1): %v", err)
	}
	if ctx0.Center.Path != "wiki/center.md" {
		t.Fatalf("Center.Path = %q, want wiki/center.md", ctx0.Center.Path)
	}
	paths1 := sortedCopy(nodePaths(ctx0.Nodes))
	want1 := []string{"wiki/hop1-in.md", "wiki/hop1-out.md", "wiki/plan.md"}
	if !slices.Equal(paths1, want1) {
		t.Errorf("1-hop internal nodes = %v, want %v", paths1, want1)
	}
	for _, e := range ctx0.Edges {
		if e.Source == "private/secret-hop1.md" || e.Target == "private/secret-hop1.md" ||
			e.Source == "secrets/key.md" || e.Target == "secrets/key.md" ||
			e.Source == "secrets/plan.md" || e.Target == "secrets/plan.md" {
			t.Errorf("private edge leaked in internal 1-hop context: %+v", e)
		}
	}

	ctx2, err := svc.Context("wiki/center.md", 2, "internal")
	if err != nil {
		t.Fatalf("Context 2-hop: %v", err)
	}
	paths2 := sortedCopy(nodePaths(ctx2.Nodes))
	want2 := []string{"wiki/hop1-in.md", "wiki/hop1-out.md", "wiki/hop2.md", "wiki/plan.md"}
	if !slices.Equal(paths2, want2) {
		t.Errorf("2-hop internal nodes = %v, want %v", paths2, want2)
	}
	if slices.Contains(paths2, "private/secret-hop1.md") ||
		slices.Contains(paths2, "secrets/key.md") ||
		slices.Contains(paths2, "secrets/plan.md") ||
		slices.Contains(paths2, "wiki/behind-secret.md") {
		t.Errorf("private or downstream node leaked in 2-hop internal context: %v", paths2)
	}

	// Upper depth clamping: depth=99 -> max 3 hops (excludes hop4).
	ctxPriv, err := svc.Context("center-node", 99, "private")
	if err != nil {
		t.Fatalf("Context private depth-clamped: %v", err)
	}
	pathsPriv := sortedCopy(nodePaths(ctxPriv.Nodes))
	wantPriv := []string{
		"private/secret-hop1.md",
		"secrets/key.md",
		"wiki/behind-secret.md",
		"wiki/hop1-in.md",
		"wiki/hop1-out.md",
		"wiki/hop2.md",
		"wiki/hop3.md",
	}
	if !slices.Equal(pathsPriv, wantPriv) {
		t.Errorf("private 3-hop nodes = %v, want %v", pathsPriv, wantPriv)
	}
	if slices.Contains(pathsPriv, "wiki/hop4.md") {
		t.Errorf("hop4 should be excluded when depth=99 is clamped to 3: %v", pathsPriv)
	}

	// Colliding private ID must return ErrNotFound (not ErrAmbiguous) for internal audience.
	if _, err := svc.Context("priv-dup", 1, "internal"); !errors.Is(err, graph.ErrNotFound) {
		t.Errorf("Context(priv-dup, internal) err = %v, want ErrNotFound", err)
	}
	if _, err := svc.Context("priv-dup", 1, "private"); !errors.Is(err, graph.ErrAmbiguous) {
		t.Errorf("Context(priv-dup, private) err = %v, want ErrAmbiguous", err)
	}
	if _, err := svc.Context("vis-dup", 1, "internal"); !errors.Is(err, graph.ErrAmbiguous) {
		t.Errorf("Context(vis-dup, internal) err = %v, want ErrAmbiguous", err)
	}
	if _, err := svc.Context("no-such-note", 1, "internal"); !errors.Is(err, graph.ErrNotFound) {
		t.Errorf("Context(no-such-note, internal) err = %v, want ErrNotFound", err)
	}
	if _, err := svc.Context("private/secret-hop1.md", 1, "internal"); !errors.Is(err, graph.ErrNotFound) {
		t.Errorf("Context on private center for internal audience err = %v, want ErrNotFound", err)
	}
	if _, err := svc.Context("secrets/key.md", 1, "internal"); !errors.Is(err, graph.ErrNotFound) {
		t.Errorf("Context on sensitive-dir center for internal audience err = %v, want ErrNotFound", err)
	}
}

func TestFullGraphFiltersOrphansAndPrivacy(t *testing.T) {
	svc := setupGraphService(t, map[string]string{
		"wiki/a.md": `---
id: a
title: Node A
kind: host
tags: [ağ, prod]
visibility: public
---
Links to [[b]], [[secret]], [[key]], and [[plan]].
`,
		"wiki/b.md": `---
id: b
title: Node B
kind: host
tags: [ag]
visibility: internal
---
Target B.
`,
		"wiki/plan.md": `---
id: visible-plan
title: Visible Plan
kind: host
tags: [ağ]
---
Visible plan colliding with secrets/plan.md.
`,
		"secrets/plan.md": `---
id: secret-plan
title: Secret Plan
kind: host
tags: [ağ]
---
Sensitive dir collision.
`,
		"secrets/key.md": `---
id: secret-key
title: Secret Key
kind: host
tags: [ağ]
---
Sensitive dir note without explicit visibility.
`,
		"wiki/orphan.md": `---
id: orphan
title: Orphan
kind: host
tags: [ağ]
---
No links.
`,
		"notes/other.md": `---
id: other
title: Other
kind: note
tags: [dev]
---
Another folder.
`,
		"private/secret.md": `---
id: secret
title: Secret
kind: host
visibility: private
tags: [ağ]
---
Secret node.
`,
	})

	fullInternal, err := svc.FullGraph(graph.FolderKindTagFilter{IncludeOrphans: true}, "internal")
	if err != nil {
		t.Fatalf("FullGraph internal: %v", err)
	}
	gotInternal := sortedCopy(nodePaths(fullInternal.Nodes))
	wantInternal := []string{"notes/other.md", "wiki/a.md", "wiki/b.md", "wiki/orphan.md", "wiki/plan.md"}
	if !slices.Equal(gotInternal, wantInternal) {
		t.Errorf("FullGraph internal nodes = %v, want %v", gotInternal, wantInternal)
	}
	if !slices.Equal(fullInternal.Orphans, []string{"notes/other.md", "wiki/orphan.md"}) {
		t.Errorf("FullGraph internal orphans = %v, want [notes/other.md wiki/orphan.md]", fullInternal.Orphans)
	}
	if len(fullInternal.Edges) != 2 {
		t.Errorf("FullGraph internal edges = %+v, want 2 edges (a->b and a->plan)", fullInternal.Edges)
	}

	noOrphans, err := svc.FullGraph(graph.FolderKindTagFilter{
		Folder:         "wiki",
		Kind:           "host",
		Tag:            "Ağ",
		IncludeOrphans: false,
	}, "internal")
	if err != nil {
		t.Fatalf("FullGraph filtered without orphans: %v", err)
	}
	if got := sortedCopy(nodePaths(noOrphans.Nodes)); !slices.Equal(got, []string{"wiki/a.md", "wiki/b.md", "wiki/plan.md"}) {
		t.Errorf("filtered nodes = %v, want [wiki/a.md wiki/b.md wiki/plan.md]", got)
	}
	if !slices.Equal(noOrphans.Orphans, []string{"wiki/orphan.md"}) {
		t.Errorf("filtered orphans = %v, want [wiki/orphan.md]", noOrphans.Orphans)
	}

	publicOnly, err := svc.FullGraph(graph.FolderKindTagFilter{IncludeOrphans: true}, "public")
	if err != nil {
		t.Fatalf("FullGraph public: %v", err)
	}
	if got := nodePaths(publicOnly.Nodes); !slices.Equal(got, []string{"wiki/a.md"}) {
		t.Errorf("public nodes = %v, want [wiki/a.md]", got)
	}
	if len(publicOnly.Edges) != 0 {
		t.Errorf("public edges = %+v, want none", publicOnly.Edges)
	}
}

func TestGraphResolvesUniqueAndAmbiguousAliases(t *testing.T) {
	svc := setupGraphService(t, map[string]string{
		"wiki/dc1-fw1.md": `---
id: fw1-id
title: DC1 Primary Firewall
aliases:
  - İstanbul Güvenlik Duvarı
  - dc1-edge
---
See [[dc1-edge]] and [[DC2 Gateway]].
`,
		"wiki/dc2-gw.md": `---
id: dc2-gw
title: DC2 Gateway
aliases:
  - DC2 Gateway
  - Shared Edge
---
DC2 gateway.
`,
		"wiki/other-edge.md": `---
id: other-edge
title: Other Edge
aliases:
  - shared edge
---
Other edge.
`,
		"wiki/stem-priority.md": `---
id: stem-id
title: Stem Priority
aliases:
  - fw1-id
  - dc1-fw1
---
ID and stem beat alias.
`,
		"private/secret-alias.md": `---
id: secret-alias
title: Secret Alias
visibility: private
aliases:
  - DC2 Gateway
---
Secret note sharing an alias.
`,
	})

	cases := []struct {
		raw        string
		wantPath   string
		wantReason string
	}{
		{"istanbul guvenlik duvari", "wiki/dc1-fw1.md", ""},
		{"İstanbul Güvenlik Duvarı", "wiki/dc1-fw1.md", ""},
		{"dc1-edge", "wiki/dc1-fw1.md", ""},
		{"fw1-id", "wiki/dc1-fw1.md", ""},
		{"dc1-fw1", "wiki/dc1-fw1.md", ""},
		{"shared edge", "", "ambiguous"},
		{"Shared Edge", "", "ambiguous"},
		{"unknown-alias", "", "not_found"},
	}

	for _, tc := range cases {
		gotPath, gotReason := svc.ResolveTarget(tc.raw)
		if gotPath != tc.wantPath || gotReason != tc.wantReason {
			t.Errorf("ResolveTarget(%q) = (%q, %q), want (%q, %q)", tc.raw, gotPath, gotReason, tc.wantPath, tc.wantReason)
		}
	}

	// Internal context resolves "DC2 Gateway" uniquely to wiki/dc2-gw.md; private audience sees ambiguity.
	ctxInternal, err := svc.Context("DC2 Gateway", 1, "internal")
	if err != nil {
		t.Fatalf("Context(DC2 Gateway, internal): %v", err)
	}
	if ctxInternal.Center.Path != "wiki/dc2-gw.md" {
		t.Errorf("Center.Path = %q, want wiki/dc2-gw.md", ctxInternal.Center.Path)
	}
	if _, err := svc.Context("DC2 Gateway", 1, "private"); !errors.Is(err, graph.ErrAmbiguous) {
		t.Errorf("Context(DC2 Gateway, private) err = %v, want ErrAmbiguous", err)
	}
}

func TestExportGraphMLAndCSV(t *testing.T) {
	svc := setupGraphService(t, map[string]string{
		"wiki/a.md": `---
id: node-a
title: Core <A> & "Gateway"
kind: host
status: active
tags: [net, prod]
---
Links to [[node-b]] and [[secret-node]].
`,
		"wiki/b.md": `---
id: node-b
title: Node B
kind: service
status: active
tags: [prod]
---
Target service.
`,
		"wiki/orphan.md": `---
id: orphan-node
title: Orphan Node
kind: entity
status: planned
---
No links.
`,
		"private/secret.md": `---
id: secret-node
title: Secret Node
kind: host
visibility: private
---
Secret.
`,
	})

	var gmlBuf bytes.Buffer
	if err := graph.ExportGraphML(svc, graph.FolderKindTagFilter{IncludeOrphans: true}, "internal", &gmlBuf); err != nil {
		t.Fatalf("ExportGraphML: %v", err)
	}
	gml := gmlBuf.String()
	if strings.Contains(gml, "private/secret.md") {
		t.Errorf("GraphML internal export leaked private/secret.md: %s", gml)
	}
	if !strings.Contains(gml, "wiki/orphan.md") {
		t.Errorf("GraphML missing orphan node when IncludeOrphans=true: %s", gml)
	}

	var parsed struct {
		XMLName xml.Name `xml:"graphml"`
		Graph   struct {
			Nodes []struct {
				ID   string `xml:"id,attr"`
				Data []struct {
					Key   string `xml:"key,attr"`
					Value string `xml:",chardata"`
				} `xml:"data"`
			} `xml:"node"`
			Edges []struct {
				Source string `xml:"source,attr"`
				Target string `xml:"target,attr"`
			} `xml:"edge"`
		} `xml:"graph"`
	}
	if err := xml.Unmarshal(gmlBuf.Bytes(), &parsed); err != nil {
		t.Fatalf("xml.Unmarshal GraphML failed: %v\n%s", err, gml)
	}
	if len(parsed.Graph.Nodes) != 3 {
		t.Errorf("GraphML node count = %d, want 3", len(parsed.Graph.Nodes))
	}
	if len(parsed.Graph.Edges) != 1 || parsed.Graph.Edges[0].Source != "wiki/a.md" || parsed.Graph.Edges[0].Target != "wiki/b.md" {
		t.Errorf("GraphML edges = %+v, want single edge wiki/a.md -> wiki/b.md", parsed.Graph.Edges)
	}
	var foundEscapedTitle bool
	for _, n := range parsed.Graph.Nodes {
		if n.ID == "wiki/a.md" {
			for _, d := range n.Data {
				if d.Value == `Core <A> & "Gateway"` {
					foundEscapedTitle = true
				}
			}
		}
	}
	if !foundEscapedTitle {
		t.Errorf("GraphML did not round-trip XML-escaped title on wiki/a.md: %s", gml)
	}

	var csvBuf bytes.Buffer
	if err := graph.ExportCSV(svc, graph.FolderKindTagFilter{IncludeOrphans: false}, "internal", &csvBuf); err != nil {
		t.Fatalf("ExportCSV: %v", err)
	}
	rows, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
	if err != nil {
		t.Fatalf("csv ReadAll: %v\n%s", err, csvBuf.String())
	}
	if len(rows) != 4 {
		t.Fatalf("CSV rows = %d (header + 2 nodes + 1 edge), want 4:\n%s", len(rows), csvBuf.String())
	}
	if rows[0][0] != "record_type" || rows[0][1] != "source" || rows[0][2] != "target" {
		t.Errorf("unexpected CSV header: %v", rows[0])
	}
	if strings.Contains(csvBuf.String(), "private/secret.md") || strings.Contains(csvBuf.String(), "wiki/orphan.md") {
		t.Errorf("CSV leaked private or orphan node:\n%s", csvBuf.String())
	}

	var privCSV bytes.Buffer
	if err := graph.ExportCSV(svc, graph.FolderKindTagFilter{IncludeOrphans: true}, "private", &privCSV); err != nil {
		t.Fatalf("ExportCSV private: %v", err)
	}
	if !strings.Contains(privCSV.String(), "private/secret.md") {
		t.Errorf("CSV private export missing private/secret.md:\n%s", privCSV.String())
	}
}

func setupGraphService(t *testing.T, files map[string]string) *graph.Service {
	t.Helper()
	_, db, syncer := setupTestVault(t, files)
	if _, err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return graph.NewService(db)
}

func setupTestVault(t *testing.T, files map[string]string) (*vault.Store, *index.DB, *index.Syncer) {
	t.Helper()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	store, err := vault.NewStore(vaultDir, []string{"kasa", "sifre", "secrets"})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for rel, content := range files {
		if _, err := store.Write(rel, content, ""); err != nil {
			t.Fatalf("Write %s: %v", rel, err)
		}
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	return store, db, index.NewSyncer(store, db)
}

func hitPaths(hits []search.Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Path
	}
	return out
}

func nodePaths(nodes []graph.Node) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.Path
	}
	return out
}

func sortedCopy(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}
