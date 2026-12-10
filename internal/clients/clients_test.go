package clients

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClientsInstallerDryRunSymlinkConflictAndIdempotency(t *testing.T) {
	homeDir := t.TempDir()
	vaultDir := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "kernmd-state")
	registryPath := DefaultRegistryPath(homeDir)

	if err := os.WriteFile(filepath.Join(vaultDir, "note.md"), []byte("# Hello\n"), 0o644); err != nil {
		t.Fatalf("write vault note: %v", err)
	}

	// 1. Dry-run default (Apply: false) must return preview and create zero files.
	previewRes, err := Install(InstallOptions{
		Client:       ClientClaude,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: registryPath,
		Apply:        false,
	})
	if err != nil {
		t.Fatalf("dry-run Install failed: %v", err)
	}
	if previewRes.Status != "preview" || previewRes.Applied {
		t.Fatalf("unexpected dry-run result: %+v", previewRes)
	}
	if len(previewRes.Actions) == 0 {
		t.Fatalf("expected planned actions in dry-run")
	}

	spec, err := GetAdapter(ClientClaude)
	if err != nil {
		t.Fatalf("GetAdapter(claude): %v", err)
	}
	cfgPath := filepath.Join(homeDir, spec.ConfigRelPath)
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must not create config file %s (err=%v)", cfgPath, err)
	}
	if _, err := os.Stat(registryPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must not create registry file %s (err=%v)", registryPath, err)
	}
	assertOnlyVaultFile(t, vaultDir, "note.md")

	// Status before install should report incomplete.
	preStatus, err := Status(InstallOptions{
		Client:       ClientClaude,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: registryPath,
	})
	if err != nil {
		t.Fatalf("Status pre-install failed: %v", err)
	}
	if preStatus.Status != "incomplete" {
		t.Fatalf("expected pre-install status incomplete, got %q", preStatus.Status)
	}

	// 2. Pre-existing user config with unrelated keys -> Apply creates .bak and preserves user keys.
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	preExisting := `{
  "theme": "solarized",
  "mcpServers": {
    "other": {
      "command": "/usr/bin/other-mcp",
      "args": ["--stdio"]
    }
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "echo user-hook"
          }
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(cfgPath, []byte(preExisting), 0o644); err != nil {
		t.Fatalf("write pre-existing config: %v", err)
	}

	applyRes, err := Install(InstallOptions{
		Client:       ClientClaude,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: registryPath,
		Apply:        true,
	})
	if err != nil {
		t.Fatalf("apply Install failed: %v", err)
	}
	if !applyRes.Applied || applyRes.Status != "present" {
		t.Fatalf("unexpected apply result: %+v", applyRes)
	}
	if len(applyRes.Backups) != 1 || applyRes.Backups[0] != cfgPath+".bak" {
		t.Fatalf("expected backup %s.bak, got %v", cfgPath, applyRes.Backups)
	}
	bakData, err := os.ReadFile(cfgPath + ".bak")
	if err != nil || string(bakData) != preExisting {
		t.Fatalf("backup mismatch: err=%v", err)
	}

	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read installed config: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(cfgBytes, &parsed); err != nil {
		t.Fatalf("unmarshal installed config: %v", err)
	}
	if parsed["theme"] != "solarized" {
		t.Fatalf("unrelated key theme lost: %v", parsed["theme"])
	}
	mcpServers := parsed["mcpServers"].(map[string]any)
	if _, ok := mcpServers["other"]; !ok {
		t.Fatalf("unrelated mcpServers.other lost")
	}
	if _, ok := mcpServers["kernmd"]; !ok {
		t.Fatalf("mcpServers.kernmd missing")
	}
	assertOnlyVaultFile(t, vaultDir, "note.md")

	// Status after install must report present.
	postStatus, err := Status(InstallOptions{
		Client:       ClientClaude,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: registryPath,
	})
	if err != nil {
		t.Fatalf("Status post-install failed: %v", err)
	}
	if postStatus.Status != "present" {
		t.Fatalf("expected status present, got %q", postStatus.Status)
	}

	// 3. Repeat Install preserves file mtime (noop).
	skillPath := filepath.Join(homeDir, spec.SkillsRelDir, "km-ingest", "SKILL.md")
	past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	for _, p := range []string{cfgPath, skillPath, registryPath} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}

	repeatRes, err := Install(InstallOptions{
		Client:       ClientClaude,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: registryPath,
		Apply:        true,
	})
	if err != nil {
		t.Fatalf("repeat Install failed: %v", err)
	}
	for _, act := range repeatRes.Actions {
		if act.Op != "noop" || act.Changed {
			t.Fatalf("expected noop on repeat install, got %+v", act)
		}
	}
	for _, p := range []string{cfgPath, skillPath, registryPath} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if !info.ModTime().Equal(past) {
			t.Fatalf("expected mtime preserved for %s: got %v want %v", p, info.ModTime(), past)
		}
	}

	// 4. Uninstall cleanly removes managed entries while preserving user keys.
	uninstallRes, err := Uninstall(InstallOptions{
		Client:       ClientClaude,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: registryPath,
		Apply:        true,
	})
	if err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if !uninstallRes.Applied {
		t.Fatalf("expected Applied=true on uninstall")
	}
	afterUninstallBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config after uninstall: %v", err)
	}
	var afterUninstall map[string]any
	if err := json.Unmarshal(afterUninstallBytes, &afterUninstall); err != nil {
		t.Fatalf("unmarshal after uninstall: %v", err)
	}
	if afterUninstall["theme"] != "solarized" {
		t.Fatalf("user key lost after uninstall")
	}
	afterMCP := afterUninstall["mcpServers"].(map[string]any)
	if _, ok := afterMCP["other"]; !ok {
		t.Fatalf("user mcpServers.other lost after uninstall")
	}
	if _, ok := afterMCP["kernmd"]; ok {
		t.Fatalf("mcpServers.kernmd should be removed after uninstall")
	}
	afterHooks := afterUninstall["hooks"].(map[string]any)
	preList := afterHooks["PreToolUse"].([]any)
	if len(preList) != 1 {
		t.Fatalf("expected only user PreToolUse hook remaining, got %d", len(preList))
	}
	if _, err := os.Stat(skillPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected skill file removed after uninstall, err=%v", err)
	}

	// 5. Symlink target at config path aborts pre-flight without touching any file.
	symlinkHome := t.TempDir()
	symlinkSpec, _ := GetAdapter(ClientOMP)
	symlinkCfg := filepath.Join(symlinkHome, symlinkSpec.ConfigRelPath)
	if err := os.MkdirAll(filepath.Dir(symlinkCfg), 0o755); err != nil {
		t.Fatalf("mkdir symlink dir: %v", err)
	}
	decoyTarget := filepath.Join(t.TempDir(), "decoy.json")
	if err := os.WriteFile(decoyTarget, []byte(`{"safe":true}`), 0o644); err != nil {
		t.Fatalf("write decoy: %v", err)
	}
	if err := os.Symlink(decoyTarget, symlinkCfg); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	symRes, symErr := Install(InstallOptions{
		Client:       ClientOMP,
		HomeDir:      symlinkHome,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: DefaultRegistryPath(symlinkHome),
		Apply:        true,
		Force:        true,
	})
	if symErr == nil {
		t.Fatalf("expected symlink Install to fail even with Force")
	}
	if symRes.Applied || symRes.Status != "conflict" {
		t.Fatalf("unexpected symlink result: %+v", symRes)
	}
	ompSkill := filepath.Join(symlinkHome, symlinkSpec.SkillsRelDir, "km-ingest", "SKILL.md")
	if _, err := os.Stat(ompSkill); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink abort must prevent partial skill writes (err=%v)", err)
	}
	decoyData, _ := os.ReadFile(decoyTarget)
	if string(decoyData) != `{"safe":true}` {
		t.Fatalf("symlink target was mutated")
	}

	// 6. Unmanaged conflict aborts entire multi-file plan pre-flight without partial writes.
	conflictHome := t.TempDir()
	conflictSpec, _ := GetAdapter(ClientAgy)
	conflictCfg := filepath.Join(conflictHome, conflictSpec.ConfigRelPath)
	if err := os.MkdirAll(filepath.Dir(conflictCfg), 0o755); err != nil {
		t.Fatalf("mkdir conflict dir: %v", err)
	}
	unmanagedJSON := `{"mcpServers":{"kernmd":{"command":"/custom/other-bin"}}}`
	if err := os.WriteFile(conflictCfg, []byte(unmanagedJSON), 0o644); err != nil {
		t.Fatalf("write unmanaged config: %v", err)
	}
	conflictRegistry := DefaultRegistryPath(conflictHome)
	conflictRes, conflictErr := Install(InstallOptions{
		Client:       ClientAgy,
		HomeDir:      conflictHome,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: conflictRegistry,
		Apply:        true,
	})
	if conflictErr == nil {
		t.Fatalf("expected conflict error")
	}
	if conflictRes.Applied || conflictRes.Status != "conflict" {
		t.Fatalf("unexpected conflict result: %+v", conflictRes)
	}
	agySkill := filepath.Join(conflictHome, conflictSpec.SkillsRelDir, "km-ingest", "SKILL.md")
	if _, err := os.Stat(agySkill); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("conflict abort must prevent writing %s", agySkill)
	}
	if _, err := os.Stat(conflictRegistry); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("conflict abort must prevent writing %s", conflictRegistry)
	}
	afterConflictData, _ := os.ReadFile(conflictCfg)
	if string(afterConflictData) != unmanagedJSON {
		t.Fatalf("conflict abort must not modify %s", conflictCfg)
	}

	// Status must report conflict on unmanaged entry without mutating anything.
	conflictStatus, err := Status(InstallOptions{
		Client:       ClientAgy,
		HomeDir:      conflictHome,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		StateDir:     stateDir,
		RegistryPath: conflictRegistry,
	})
	if err != nil {
		t.Fatalf("Status on conflict failed: %v", err)
	}
	if conflictStatus.Status != "conflict" {
		t.Fatalf("expected status conflict, got %q", conflictStatus.Status)
	}

	// 7. Symlinked intermediate parent dir (.claude/skills) is rejected pre-flight.
	symParentHome := t.TempDir()
	claudeSkillsParent := filepath.Join(symParentHome, ".claude")
	if err := os.MkdirAll(claudeSkillsParent, 0o755); err != nil {
		t.Fatalf("mkdir .claude: %v", err)
	}
	outsideSkillsDir := t.TempDir()
	if err := os.Symlink(outsideSkillsDir, filepath.Join(claudeSkillsParent, "skills")); err != nil {
		t.Fatalf("symlink skills dir: %v", err)
	}
	symParentRes, symParentErr := Install(InstallOptions{
		Client:    ClientClaude,
		HomeDir:   symParentHome,
		VaultPath: vaultDir,
		StateDir:  stateDir,
		Apply:     true,
		Force:     true,
	})
	if !errors.Is(symParentErr, ErrSymlinkTarget) || symParentRes.Applied {
		t.Fatalf("expected ErrSymlinkTarget for symlinked parent dir, got res=%+v err=%v", symParentRes, symParentErr)
	}
	if _, err := os.Stat(filepath.Join(symParentHome, ".claude", "settings.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlinked parent dir abort must not create settings.json")
	}

	// 8. StateDir inside VaultPath must be rejected pre-flight.
	if _, err := Install(InstallOptions{
		Client:    ClientClaude,
		HomeDir:   t.TempDir(),
		VaultPath: vaultDir,
		StateDir:  filepath.Join(vaultDir, ".kernmd"),
		Apply:     true,
	}); err == nil {
		t.Fatalf("expected error when StateDir is inside VaultPath")
	}
	assertOnlyVaultFile(t, vaultDir, "note.md")

	// 9. Codex TOML conflict, Force backup/merge, Uninstall dry-run & apply preserving user TOML.
	codexHome := t.TempDir()
	codexSpec, _ := GetAdapter(ClientCodex)
	codexCfgPath := filepath.Join(codexHome, codexSpec.ConfigRelPath)
	if err := os.MkdirAll(filepath.Dir(codexCfgPath), 0o755); err != nil {
		t.Fatalf("mkdir codex dir: %v", err)
	}
	unmanagedCodex := "model = \"gpt-5\"\n\n[mcp_servers.kernmd]\ncommand = \"custom-kernmd\"\n"
	if err := os.WriteFile(codexCfgPath, []byte(unmanagedCodex), 0o644); err != nil {
		t.Fatalf("write unmanaged codex config: %v", err)
	}
	if _, err := Install(InstallOptions{
		Client:    ClientCodex,
		HomeDir:   codexHome,
		VaultPath: vaultDir,
		StateDir:  stateDir,
		Apply:     true,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on unmanaged codex TOML, got %v", err)
	}
	if _, err := Install(InstallOptions{
		Client:    ClientCodex,
		HomeDir:   codexHome,
		VaultPath: vaultDir,
		StateDir:  stateDir,
		Apply:     true,
		Force:     true,
	}); err != nil {
		t.Fatalf("force Install codex failed: %v", err)
	}
	dryUninstall, err := Uninstall(InstallOptions{
		Client:    ClientCodex,
		HomeDir:   codexHome,
		VaultPath: vaultDir,
		Apply:     false,
	})
	if err != nil || dryUninstall.Applied || dryUninstall.Status != "preview" {
		t.Fatalf("unexpected dry-run uninstall result: %+v err=%v", dryUninstall, err)
	}
	if _, err := Uninstall(InstallOptions{
		Client:    ClientCodex,
		HomeDir:   codexHome,
		VaultPath: vaultDir,
		Apply:     true,
	}); err != nil {
		t.Fatalf("codex uninstall failed: %v", err)
	}
	codexAfter, err := os.ReadFile(codexCfgPath)
	if err != nil {
		t.Fatalf("read codex config after uninstall: %v", err)
	}
	if strings.Contains(string(codexAfter), codexBeginMarker) || !strings.Contains(string(codexAfter), `model = "gpt-5"`) {
		t.Fatalf("unexpected codex config after uninstall:\n%s", string(codexAfter))
	}

	// 10. Uninstall removes symlinked/non-canonical stored registry entries via canonicalPath matching.
	regSymHome := t.TempDir()
	symlinkReg := DefaultRegistryPath(regSymHome)
	symlinkVault := filepath.Join(t.TempDir(), "vault-symlink")
	if err := os.Symlink(vaultDir, symlinkVault); err != nil {
		t.Fatalf("symlink vault: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(symlinkReg), 0o755); err != nil {
		t.Fatalf("mkdir registry dir: %v", err)
	}
	rawReg := `{"vaults":[{"vault_path":"` + symlinkVault + `/","state_dir":"` + stateDir + `","registered_at":"2026-12-09T00:00:00Z"}]}` + "\n"
	if err := os.WriteFile(symlinkReg, []byte(rawReg), 0o644); err != nil {
		t.Fatalf("write non-canonical registry: %v", err)
	}
	unSymRes, err := Uninstall(InstallOptions{
		Client:       ClientClaude,
		HomeDir:      regSymHome,
		VaultPath:    vaultDir,
		RegistryPath: symlinkReg,
		Apply:        true,
	})
	if err != nil || !unSymRes.Applied {
		t.Fatalf("symlink registry uninstall failed: res=%+v err=%v", unSymRes, err)
	}
	regAfterBytes, err := os.ReadFile(symlinkReg)
	if err != nil {
		t.Fatalf("read registry after uninstall: %v", err)
	}
	var regAfter registryFile
	if err := json.Unmarshal(regAfterBytes, &regAfter); err != nil {
		t.Fatalf("unmarshal registry after uninstall: %v", err)
	}
	if len(regAfter.Vaults) != 0 {
		t.Fatalf("expected non-canonical registry entry removed, got %+v", regAfter.Vaults)
	}
}

func TestClientConfigGoldenSnapshots(t *testing.T) {
	supported := SupportedClients()
	if len(supported) != 4 {
		t.Fatalf("expected 4 supported clients, got %v", supported)
	}

	expectedBudgets := map[ClientName]int{
		ClientAgy:    8000,
		ClientOMP:    8000,
		ClientClaude: 8000,
		ClientCodex:  5000,
	}

	skills, err := EmbeddedSkills()
	if err != nil {
		t.Fatalf("EmbeddedSkills failed: %v", err)
	}
	if len(skills) != 3 {
		t.Fatalf("expected 3 embedded skills, got %d", len(skills))
	}
	forbiddenTokens := []string{
		"/home/",
		"/Users/",
		"example.internal",
		"corp.local",
		"prod-fw",
		"dc1-core",
		"dc2-gw",
	}
	for _, sk := range skills {
		lower := strings.ToLower(string(sk.Content))
		for _, tok := range forbiddenTokens {
			if strings.Contains(lower, tok) {
				t.Fatalf("embedded skill %s contains non-generic token %q", sk.Name, tok)
			}
		}
		if !strings.Contains(string(sk.Content), "managed_by: kernmd") {
			t.Fatalf("embedded skill %s missing managed_by marker", sk.Name)
		}
	}

	vaultDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(vaultDir, "seed.md"), []byte("# Seed\n"), 0o644); err != nil {
		t.Fatalf("write seed note: %v", err)
	}

	for _, client := range supported {
		t.Run(string(client), func(t *testing.T) {
			spec, err := GetAdapter(client)
			if err != nil {
				t.Fatalf("GetAdapter(%s): %v", client, err)
			}
			if spec.DefaultCharBudget != expectedBudgets[client] {
				t.Fatalf("client %s budget = %d, want %d", client, spec.DefaultCharBudget, expectedBudgets[client])
			}
			if len(spec.ToolMap) == 0 {
				t.Fatalf("client %s ToolMap is empty", client)
			}

			homeDir := t.TempDir()
			stateDir := filepath.Join(t.TempDir(), "state-"+string(client))
			registryPath := DefaultRegistryPath(homeDir)

			if client == ClientCodex {
				codexCfg := filepath.Join(homeDir, spec.ConfigRelPath)
				if err := os.MkdirAll(filepath.Dir(codexCfg), 0o755); err != nil {
					t.Fatalf("mkdir codex dir: %v", err)
				}
				if err := os.WriteFile(codexCfg, []byte("model = \"gpt-5\"\n"), 0o644); err != nil {
					t.Fatalf("write initial codex config: %v", err)
				}
			}

			res, err := Install(InstallOptions{
				Client:       client,
				HomeDir:      homeDir,
				BinaryPath:   "kernmd",
				VaultPath:    vaultDir,
				StateDir:     stateDir,
				RegistryPath: registryPath,
				Apply:        true,
			})
			if err != nil {
				t.Fatalf("Install(%s): %v", client, err)
			}
			if !res.Applied || res.Status != "present" {
				t.Fatalf("unexpected Install(%s) result: %+v", client, res)
			}

			cfgBytes, err := os.ReadFile(filepath.Join(homeDir, spec.ConfigRelPath))
			if err != nil {
				t.Fatalf("read config for %s: %v", client, err)
			}
			cfgText := string(cfgBytes)

			if client == ClientCodex {
				for _, want := range []string{
					`model = "gpt-5"`,
					"# BEGIN kernmd managed",
					"[mcp_servers.kernmd]",
					"command = \"kernmd\"",
					"# END kernmd managed",
				} {
					if !strings.Contains(cfgText, want) {
						t.Fatalf("codex config missing %q:\n%s", want, cfgText)
					}
				}
				if strings.Contains(cfgText, "[hooks.kernmd]") {
					t.Fatalf("codex config must not write dead [hooks.kernmd] section:\n%s", cfgText)
				}
			} else {
				var doc map[string]any
				if err := json.Unmarshal(cfgBytes, &doc); err != nil {
					t.Fatalf("invalid JSON config for %s: %v", client, err)
				}
				mcpServers := doc["mcpServers"].(map[string]any)
				kernmdEntry := mcpServers["kernmd"].(map[string]any)
				if !isManagedJSONObject(kernmdEntry) {
					t.Fatalf("client %s mcpServers.kernmd not marked as kernmd-managed: %#v", client, kernmdEntry)
				}

				switch client {
				case ClientOMP:
					if spec.ConfigRelPath != ".omp/agent/mcp.json" || spec.SkillsRelDir != ".omp/agent/skills" || spec.HooksSupported {
						t.Fatalf("unexpected omp adapter spec: %+v", spec)
					}
					if _, hasHooks := doc["hooks"]; hasHooks {
						t.Fatalf("omp mcp.json must not contain hooks key: %s", cfgText)
					}
					if _, hasManagedKey := kernmdEntry["_managedBy"]; hasManagedKey {
						t.Fatalf("omp mcp.json must not contain non-schema _managedBy key: %s", cfgText)
					}
					if kernmdEntry["cwd"] != homeDir {
						t.Fatalf("omp mcpServers.kernmd cwd = %v, want %q", kernmdEntry["cwd"], homeDir)
					}
					for _, deadPath := range []string{
						filepath.Join(homeDir, ".omp", "settings.json"),
						filepath.Join(homeDir, ".omp", "skills"),
					} {
						if _, err := os.Stat(deadPath); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("omp install must not create legacy path %s (err=%v)", deadPath, err)
						}
					}
				case ClientAgy:
					if spec.ConfigRelPath != ".gemini/config/mcp_config.json" || spec.HooksRelPath != ".gemini/config/hooks.json" || spec.SkillsRelDir != ".gemini/config/skills" {
						t.Fatalf("unexpected agy adapter spec: %+v", spec)
					}
					if _, hasHooks := doc["hooks"]; hasHooks {
						t.Fatalf("agy mcp_config.json must not contain hooks key: %s", cfgText)
					}
					hooksBytes, err := os.ReadFile(filepath.Join(homeDir, spec.HooksRelPath))
					if err != nil {
						t.Fatalf("read agy hooks.json: %v", err)
					}
					var hooksDoc map[string]any
					if err := json.Unmarshal(hooksBytes, &hooksDoc); err != nil {
						t.Fatalf("invalid agy hooks.json: %v", err)
					}
					group := hooksDoc["kernmd"].(map[string]any)
					for _, ev := range []string{"SessionStart", "PreToolUse", "PostToolUse", "Stop"} {
						if _, ok := group[ev]; !ok {
							t.Fatalf("agy hooks.json missing event %s", ev)
						}
					}
				case ClientClaude:
					if kernmdEntry["_managedBy"] != "kernmd" {
						t.Fatalf("client %s missing _managedBy on mcpServers.kernmd", client)
					}
					hooks := doc["hooks"].(map[string]any)
					for _, ev := range []string{"SessionStart", "PreToolUse", "PostToolUse", "Stop"} {
						if _, ok := hooks[ev]; !ok {
							t.Fatalf("client %s missing hook event %s", client, ev)
						}
					}
				}
			}

			for _, sk := range skills {
				skPath := filepath.Join(homeDir, spec.SkillsRelDir, sk.RelPath)
				got, err := os.ReadFile(skPath)
				if err != nil {
					t.Fatalf("missing installed skill %s for %s: %v", skPath, client, err)
				}
				if string(got) != string(sk.Content) {
					t.Fatalf("skill content mismatch for %s/%s", client, sk.Name)
				}
			}

			assertOnlyVaultFile(t, vaultDir, "seed.md")
		})
	}
}

func assertOnlyVaultFile(t *testing.T, vaultDir, expectedName string) {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(vaultDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == vaultDir {
			return nil
		}
		rel, _ := filepath.Rel(vaultDir, path)
		entries = append(entries, rel)
		return nil
	})
	if err != nil {
		t.Fatalf("walk vault: %v", err)
	}
	if len(entries) != 1 || entries[0] != expectedName {
		t.Fatalf("vault polluted! expected only [%s], got %v", expectedName, entries)
	}
}

func TestOMPInstallStatusUninstallLifecycle(t *testing.T) {
	homeDir := t.TempDir()
	vaultDir := t.TempDir()
	otherVault := t.TempDir()
	registryPath := DefaultRegistryPath(homeDir)

	if err := os.WriteFile(filepath.Join(vaultDir, "note.md"), []byte("# OMP\n"), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	mcpPath := filepath.Join(homeDir, ".omp", "agent", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(mcpPath), 0o755); err != nil {
		t.Fatalf("mkdir .omp/agent: %v", err)
	}
	initialMCP := `{
  "$schema": "https://raw.githubusercontent.com/can1357/oh-my-pi/main/packages/coding-agent/src/config/mcp-schema.json",
  "disabledServers": ["legacy"],
  "mcpServers": {
    "grafana": {
      "command": "mcp-grafana",
      "args": ["--disable-write"]
    }
  }
}
`
	if err := os.WriteFile(mcpPath, []byte(initialMCP), 0o644); err != nil {
		t.Fatalf("write initial mcp.json: %v", err)
	}

	res, err := Install(InstallOptions{
		Client:       ClientOMP,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		RegistryPath: registryPath,
		Apply:        true,
	})
	if err != nil {
		t.Fatalf("Install omp failed: %v", err)
	}
	if !res.Applied || res.Status != "present" {
		t.Fatalf("unexpected omp install result: %+v", res)
	}
	if len(res.Notes) == 0 {
		t.Fatalf("expected workflow notes for omp")
	}
	if len(res.Backups) != 1 || res.Backups[0] != mcpPath+".bak" {
		t.Fatalf("expected backup %s.bak, got %v", mcpPath, res.Backups)
	}

	data, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatalf("read mcp.json: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal mcp.json: %v", err)
	}
	if _, ok := parsed["$schema"]; !ok {
		t.Fatalf("$schema lost in omp mcp.json")
	}
	if _, ok := parsed["disabledServers"]; !ok {
		t.Fatalf("disabledServers lost in omp mcp.json")
	}
	if _, hasHooks := parsed["hooks"]; hasHooks {
		t.Fatalf("hooks must not be written to omp mcp.json")
	}
	servers := parsed["mcpServers"].(map[string]any)
	if _, ok := servers["grafana"]; !ok {
		t.Fatalf("existing grafana server lost")
	}
	km := servers["kernmd"].(map[string]any)
	allowedKeys := map[string]bool{"command": true, "args": true, "cwd": true, "env": true}
	for k := range km {
		if !allowedKeys[k] {
			t.Fatalf("unexpected key %q in omp mcpServers.kernmd: %#v", k, km)
		}
	}
	rawArgs := km["args"].([]any)
	if len(rawArgs) != 3 || rawArgs[0] != "mcp" || rawArgs[1] != "--vault" || rawArgs[2] != vaultDir {
		t.Fatalf("expected clean args [mcp --vault %s], got %#v", vaultDir, rawArgs)
	}
	if km["cwd"] != homeDir {
		t.Fatalf("expected cwd=%q, got %#v", homeDir, km["cwd"])
	}

	statusWithVault, err := Status(InstallOptions{
		Client:       ClientOMP,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		RegistryPath: registryPath,
	})
	if err != nil || statusWithVault.Status != "present" {
		t.Fatalf("status with vault = %+v err=%v", statusWithVault, err)
	}
	statusNoVault, err := Status(InstallOptions{
		Client:       ClientOMP,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		RegistryPath: registryPath,
	})
	if err != nil || statusNoVault.Status != "present" {
		t.Fatalf("status without vault = %+v err=%v", statusNoVault, err)
	}
	statusOtherVault, err := Status(InstallOptions{
		Client:       ClientOMP,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    otherVault,
		RegistryPath: registryPath,
	})
	if err != nil || statusOtherVault.Status != "incomplete" {
		t.Fatalf("status with different vault = %+v err=%v, want incomplete", statusOtherVault, err)
	}

	unRes, err := Uninstall(InstallOptions{
		Client:       ClientOMP,
		HomeDir:      homeDir,
		VaultPath:    vaultDir,
		RegistryPath: registryPath,
		Apply:        true,
	})
	if err != nil || !unRes.Applied || unRes.Status != "uninstalled" {
		t.Fatalf("uninstall omp failed: res=%+v err=%v", unRes, err)
	}
	afterBytes, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatalf("read mcp.json after uninstall: %v", err)
	}
	var after map[string]any
	if err := json.Unmarshal(afterBytes, &after); err != nil {
		t.Fatalf("unmarshal mcp.json after uninstall: %v", err)
	}
	afterServers := after["mcpServers"].(map[string]any)
	if _, ok := afterServers["kernmd"]; ok {
		t.Fatalf("mcpServers.kernmd still present after uninstall")
	}
	if _, ok := afterServers["grafana"]; !ok {
		t.Fatalf("user server grafana lost after uninstall")
	}
	skillPath := filepath.Join(homeDir, ".omp", "agent", "skills", "km-ingest", "SKILL.md")
	if _, err := os.Stat(skillPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected omp skill removed, err=%v", err)
	}
	assertOnlyVaultFile(t, vaultDir, "note.md")

	conflictHome := t.TempDir()
	conflictMCP := filepath.Join(conflictHome, ".omp", "agent", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(conflictMCP), 0o755); err != nil {
		t.Fatalf("mkdir conflict .omp/agent: %v", err)
	}
	if err := os.WriteFile(conflictMCP, []byte(`{"mcpServers":{"kernmd":{"command":"custom"}}}`), 0o644); err != nil {
		t.Fatalf("write unmanaged omp mcp.json: %v", err)
	}
	if _, err := Install(InstallOptions{
		Client:    ClientOMP,
		HomeDir:   conflictHome,
		VaultPath: vaultDir,
		Apply:     true,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for unmanaged omp mcp.json, got %v", err)
	}
	if _, err := Install(InstallOptions{
		Client:    ClientOMP,
		HomeDir:   conflictHome,
		VaultPath: vaultDir,
		Apply:     true,
		Force:     true,
	}); err != nil {
		t.Fatalf("force Install omp failed: %v", err)
	}
	if _, err := Uninstall(InstallOptions{
		Client:    ClientOMP,
		HomeDir:   conflictHome,
		VaultPath: vaultDir,
		Apply:     true,
	}); err != nil {
		t.Fatalf("uninstall omp after force failed: %v", err)
	}
	if _, err := os.Stat(conflictMCP); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected empty omp mcp.json removed on uninstall, err=%v", err)
	}
}

func TestAgySeparateHooksInstallConflictAndUninstall(t *testing.T) {
	homeDir := t.TempDir()
	vaultDir := t.TempDir()
	registryPath := DefaultRegistryPath(homeDir)

	hooksPath := filepath.Join(homeDir, ".gemini", "config", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		t.Fatalf("mkdir .gemini/config: %v", err)
	}
	userHooks := `{
  "anti-slop": {
    "PreToolUse": [
      {
        "matcher": "run_command",
        "hooks": [
          {
            "type": "command",
            "command": "echo user-guard"
          }
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(hooksPath, []byte(userHooks), 0o644); err != nil {
		t.Fatalf("write initial agy hooks.json: %v", err)
	}

	res, err := Install(InstallOptions{
		Client:       ClientAgy,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		VaultPath:    vaultDir,
		RegistryPath: registryPath,
		Apply:        true,
	})
	if err != nil || !res.Applied || res.Status != "present" {
		t.Fatalf("install agy failed: res=%+v err=%v", res, err)
	}

	statusNoVault, err := Status(InstallOptions{
		Client:       ClientAgy,
		HomeDir:      homeDir,
		BinaryPath:   "/usr/local/bin/kernmd",
		RegistryPath: registryPath,
	})
	if err != nil || statusNoVault.Status != "present" {
		t.Fatalf("agy status without vault = %+v err=%v", statusNoVault, err)
	}

	hooksBytes, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("read agy hooks.json: %v", err)
	}
	var hooksDoc map[string]any
	if err := json.Unmarshal(hooksBytes, &hooksDoc); err != nil {
		t.Fatalf("unmarshal agy hooks.json: %v", err)
	}
	if _, ok := hooksDoc["anti-slop"]; !ok {
		t.Fatalf("existing anti-slop group lost")
	}
	kmGroup := hooksDoc["kernmd"].(map[string]any)
	ssList := kmGroup["SessionStart"].([]any)
	ssItem := ssList[0].(map[string]any)
	if ssItem["type"] != "command" {
		t.Fatalf("expected flat SessionStart handler, got %#v", ssItem)
	}
	preList := kmGroup["PreToolUse"].([]any)
	preItem := preList[0].(map[string]any)
	if _, hasMatcher := preItem["matcher"]; !hasMatcher {
		t.Fatalf("expected grouped PreToolUse with matcher, got %#v", preItem)
	}

	unRes, err := Uninstall(InstallOptions{
		Client:       ClientAgy,
		HomeDir:      homeDir,
		VaultPath:    vaultDir,
		RegistryPath: registryPath,
		Apply:        true,
	})
	if err != nil || !unRes.Applied || unRes.Status != "uninstalled" {
		t.Fatalf("uninstall agy failed: res=%+v err=%v", unRes, err)
	}
	afterHooksBytes, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("read hooks.json after uninstall: %v", err)
	}
	var afterHooks map[string]any
	if err := json.Unmarshal(afterHooksBytes, &afterHooks); err != nil {
		t.Fatalf("unmarshal hooks.json after uninstall: %v", err)
	}
	if _, ok := afterHooks["kernmd"]; ok {
		t.Fatalf("kernmd group still present in agy hooks.json")
	}
	if _, ok := afterHooks["anti-slop"]; !ok {
		t.Fatalf("anti-slop group lost after agy uninstall")
	}
	mcpPath := filepath.Join(homeDir, ".gemini", "config", "mcp_config.json")
	if _, err := os.Stat(mcpPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected empty agy mcp_config.json removed on uninstall, err=%v", err)
	}

	if err := os.WriteFile(hooksPath, []byte(`{"kernmd":{"Stop":[{"type":"command","command":"echo custom"}]}}`), 0o644); err != nil {
		t.Fatalf("write unmanaged hooks.json: %v", err)
	}
	if _, err := Install(InstallOptions{
		Client:       ClientAgy,
		HomeDir:      homeDir,
		VaultPath:    vaultDir,
		RegistryPath: registryPath,
		Apply:        true,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for unmanaged agy kernmd hook group, got %v", err)
	}
}
