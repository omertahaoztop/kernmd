package clients

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	ErrConflict      = errors.New("unmanaged configuration conflict")
	ErrSymlinkTarget = errors.New("symlink target rejected")
)

const (
	codexBeginMarker = "# BEGIN kernmd managed"
	codexEndMarker   = "# END kernmd managed"
	managedByKey     = "_managedBy"
	managedEnvKey    = "KERNMD_MANAGED_BY"
	managedByValue   = "kernmd"
)

type InstallOptions struct {
	Client       ClientName `json:"client"`
	HomeDir      string     `json:"home_dir,omitempty"`
	BinaryPath   string     `json:"binary_path,omitempty"`
	VaultPath    string     `json:"vault_path,omitempty"`
	StateDir     string     `json:"state_dir,omitempty"`
	RegistryPath string     `json:"registry_path,omitempty"`
	Apply        bool       `json:"apply"`
	Force        bool       `json:"force"`
}

type FileAction struct {
	Path     string `json:"path"`
	Op       string `json:"op"`
	Status   string `json:"status"`
	Checksum string `json:"checksum,omitempty"`
	Changed  bool   `json:"changed"`
	Reason   string `json:"reason,omitempty"`
}

type PlanResult struct {
	Client  ClientName   `json:"client"`
	Status  string       `json:"status"`
	Applied bool         `json:"applied"`
	Actions []FileAction `json:"actions"`
	Backups []string     `json:"backups,omitempty"`
	Notes   []string     `json:"notes,omitempty"`
}

type registryEntry struct {
	VaultPath    string `json:"vault_path"`
	StateDir     string `json:"state_dir"`
	RegisteredAt string `json:"registered_at"`
}

type registryFile struct {
	Vaults []registryEntry `json:"vaults"`
}

type plannedOp struct {
	action           FileAction
	content          []byte
	backup           bool
	removeDirIfEmpty string
}

func DefaultRegistryPath(homeDir string) string {
	return filepath.Join(homeDir, ".local", "share", "kernmd", "registry.json")
}

func Install(opts InstallOptions) (PlanResult, error) {
	return runPlan(opts, "install")
}

func Uninstall(opts InstallOptions) (PlanResult, error) {
	return runPlan(opts, "uninstall")
}

func Status(opts InstallOptions) (PlanResult, error) {
	opts.Apply = false
	return runPlan(opts, "status")
}

func runPlan(opts InstallOptions, mode string) (PlanResult, error) {
	spec, err := GetAdapter(opts.Client)
	if err != nil {
		return PlanResult{}, err
	}

	homeDir, err := resolveHomeDir(opts.HomeDir)
	if err != nil {
		return PlanResult{}, err
	}
	binaryPath := strings.TrimSpace(opts.BinaryPath)
	if binaryPath == "" {
		binaryPath = "kernmd"
	}
	registryPath := strings.TrimSpace(opts.RegistryPath)
	if registryPath == "" {
		registryPath = DefaultRegistryPath(homeDir)
	} else {
		registryPath = filepath.Clean(registryPath)
	}

	var canonicalVault, canonicalState, mcpStateDir string
	if strings.TrimSpace(opts.VaultPath) != "" {
		canonicalVault, err = canonicalPath(opts.VaultPath)
		if err != nil {
			return PlanResult{}, fmt.Errorf("resolve vault path: %w", err)
		}
		explicitStateDir := strings.TrimSpace(opts.StateDir)
		stateDir := explicitStateDir
		if stateDir == "" && mode != "uninstall" {
			stateDir = defaultStateDirForHome(homeDir, canonicalVault)
		}
		if stateDir != "" {
			canonicalState, err = canonicalPath(stateDir)
			if err != nil {
				return PlanResult{}, fmt.Errorf("resolve state dir: %w", err)
			}
			if err := ensureOutsideVault(canonicalVault, canonicalState); err != nil {
				return PlanResult{}, err
			}
			if explicitStateDir != "" {
				mcpStateDir = canonicalState
			}
		}
	}

	var ops []plannedOp
	var symlinkHit error

	if mode == "uninstall" {
		ops, symlinkHit, err = buildUninstallPlan(spec, homeDir, registryPath, canonicalVault, opts.Force)
	} else {
		ops, symlinkHit, err = buildInstallPlan(spec, homeDir, binaryPath, registryPath, canonicalVault, canonicalState, mcpStateDir, mode == "status", opts.Force)
	}
	if err != nil {
		return PlanResult{}, err
	}

	res := PlanResult{
		Client:  spec.Name,
		Actions: make([]FileAction, len(ops)),
		Notes:   slices.Clone(spec.WorkflowNotes),
	}
	hasConflict := false
	conflictTarget := ""
	allNoop := true

	for i, op := range ops {
		act := op.action
		if act.Op != "noop" {
			allNoop = false
		}
		if act.Op == "conflict" {
			hasConflict = true
			if conflictTarget == "" {
				conflictTarget = act.Path
			}
		}
		switch mode {
		case "status":
			switch act.Op {
			case "conflict":
				act.Status = "conflict"
			case "noop":
				act.Status = "present"
			default:
				act.Status = "incomplete"
			}
		default:
			if act.Op == "conflict" {
				act.Status = "conflict"
			} else if !opts.Apply {
				act.Status = "preview"
			} else {
				act.Status = "present"
				if mode == "uninstall" && act.Op == "remove" {
					act.Status = "removed"
				}
			}
		}
		res.Actions[i] = act
	}

	if hasConflict {
		res.Status = "conflict"
		if mode == "status" {
			return res, nil
		}
		if symlinkHit != nil {
			return res, symlinkHit
		}
		return res, fmt.Errorf("%w: %s", ErrConflict, conflictTarget)
	}

	if mode == "status" {
		if allNoop {
			res.Status = "present"
		} else {
			res.Status = "incomplete"
		}
		return res, nil
	}

	if !opts.Apply {
		res.Status = "preview"
		return res, nil
	}

	backups, err := executePlan(ops)
	if err != nil {
		return res, err
	}
	res.Backups = backups
	res.Applied = true
	if mode == "uninstall" {
		res.Status = "uninstalled"
	} else {
		res.Status = "present"
	}
	return res, nil
}

func buildInstallPlan(spec AdapterSpec, homeDir, binaryPath, registryPath, vaultPath, stateDir, mcpStateDir string, statusMode, force bool) ([]plannedOp, error, error) {
	skills, err := EmbeddedSkills()
	if err != nil {
		return nil, nil, err
	}

	ops := make([]plannedOp, 0, 3+len(skills))
	var symlinkHit error

	cfgPath := filepath.Join(homeDir, spec.ConfigRelPath)
	cfgOp, cfgSym, err := planConfigInstall(spec, cfgPath, homeDir, binaryPath, vaultPath, mcpStateDir, registryPath, statusMode, force)
	if err != nil {
		return nil, nil, err
	}
	if cfgSym != nil && symlinkHit == nil {
		symlinkHit = cfgSym
	}
	ops = append(ops, cfgOp)

	if spec.HooksSupported && spec.HooksRelPath != "" && spec.HooksRelPath != spec.ConfigRelPath {
		hooksPath := filepath.Join(homeDir, spec.HooksRelPath)
		hooksOp, hooksSym, err := planHooksInstall(spec, hooksPath, homeDir, binaryPath, registryPath, statusMode && vaultPath == "", force)
		if err != nil {
			return nil, nil, err
		}
		if hooksSym != nil && symlinkHit == nil {
			symlinkHit = hooksSym
		}
		ops = append(ops, hooksOp)
	}

	for _, sk := range skills {
		skPath := filepath.Join(homeDir, spec.SkillsRelDir, filepath.FromSlash(sk.RelPath))
		skOp, skSym, err := planSkillInstall(skPath, homeDir, sk.Content, force)
		if err != nil {
			return nil, nil, err
		}
		if skSym != nil && symlinkHit == nil {
			symlinkHit = skSym
		}
		ops = append(ops, skOp)
	}

	if vaultPath != "" {
		regOp, regSym, err := planRegistryUpsert(registryPath, homeDir, vaultPath, stateDir, force)
		if err != nil {
			return nil, nil, err
		}
		if regSym != nil && symlinkHit == nil {
			symlinkHit = regSym
		}
		ops = append(ops, regOp)
	}

	return ops, symlinkHit, nil
}

func buildUninstallPlan(spec AdapterSpec, homeDir, registryPath, vaultPath string, force bool) ([]plannedOp, error, error) {
	skills, err := EmbeddedSkills()
	if err != nil {
		return nil, nil, err
	}

	ops := make([]plannedOp, 0, 3+len(skills))
	var symlinkHit error

	cfgPath := filepath.Join(homeDir, spec.ConfigRelPath)
	cfgOp, cfgSym, err := planConfigUninstall(spec, cfgPath, homeDir, force)
	if err != nil {
		return nil, nil, err
	}
	if cfgSym != nil && symlinkHit == nil {
		symlinkHit = cfgSym
	}
	ops = append(ops, cfgOp)

	if spec.HooksSupported && spec.HooksRelPath != "" && spec.HooksRelPath != spec.ConfigRelPath {
		hooksPath := filepath.Join(homeDir, spec.HooksRelPath)
		hooksOp, hooksSym, err := planHooksUninstall(spec, hooksPath, homeDir, force)
		if err != nil {
			return nil, nil, err
		}
		if hooksSym != nil && symlinkHit == nil {
			symlinkHit = hooksSym
		}
		ops = append(ops, hooksOp)
	}

	for _, sk := range skills {
		skPath := filepath.Join(homeDir, spec.SkillsRelDir, filepath.FromSlash(sk.RelPath))
		skOp, skSym, err := planSkillUninstall(skPath, homeDir, force)
		if err != nil {
			return nil, nil, err
		}
		if skSym != nil && symlinkHit == nil {
			symlinkHit = skSym
		}
		ops = append(ops, skOp)
	}

	if vaultPath != "" {
		regOp, regSym, err := planRegistryRemove(registryPath, homeDir, vaultPath, force)
		if err != nil {
			return nil, nil, err
		}
		if regSym != nil && symlinkHit == nil {
			symlinkHit = regSym
		}
		if regOp.action.Path != "" {
			ops = append(ops, regOp)
		}
	}

	return ops, symlinkHit, nil
}

func planConfigInstall(spec AdapterSpec, cfgPath, homeDir, binaryPath, vaultPath, stateDir, registryPath string, statusMode, force bool) (plannedOp, error, error) {
	if symErr := checkTargetSafety(homeDir, cfgPath, true); symErr != nil {
		return conflictOp(cfgPath, symErr.Error()), symErr, nil
	}

	existing, exists, err := readExistingFile(cfgPath)
	if err != nil {
		return plannedOp{}, nil, err
	}

	var desired []byte
	var conflictReason string
	if spec.ConfigFormat == "toml" {
		desired, conflictReason = renderCodexTOMLInstall(existing, exists, binaryPath, vaultPath, stateDir, force)
	} else {
		desired, conflictReason = renderJSONInstall(existing, exists, spec, homeDir, binaryPath, vaultPath, stateDir, registryPath, force)
	}
	if conflictReason != "" {
		return conflictOp(cfgPath, conflictReason), nil, nil
	}

	// Status checks without --vault verify managed presence rather than exact vault args.
	if statusMode && vaultPath == "" && exists {
		if isManagedConfigPresent(existing, spec) {
			return plannedOp{
				action: FileAction{
					Path:     cfgPath,
					Op:       "noop",
					Checksum: sha256Hex(existing),
					Changed:  false,
				},
			}, nil, nil
		}
	}

	return diffWriteOp(cfgPath, existing, exists, desired, true), nil, nil
}

func planHooksInstall(spec AdapterSpec, hooksPath, homeDir, binaryPath, registryPath string, statusWithoutVault, force bool) (plannedOp, error, error) {
	if symErr := checkTargetSafety(homeDir, hooksPath, true); symErr != nil {
		return conflictOp(hooksPath, symErr.Error()), symErr, nil
	}

	existing, exists, err := readExistingFile(hooksPath)
	if err != nil {
		return plannedOp{}, nil, err
	}

	desired, conflictReason := renderAgyHooksInstall(existing, exists, spec, binaryPath, registryPath, force)
	if conflictReason != "" {
		return conflictOp(hooksPath, conflictReason), nil, nil
	}

	if statusWithoutVault && exists && isManagedAgyHooksPresent(existing) {
		return plannedOp{
			action: FileAction{
				Path:     hooksPath,
				Op:       "noop",
				Checksum: sha256Hex(existing),
				Changed:  false,
			},
		}, nil, nil
	}

	return diffWriteOp(hooksPath, existing, exists, desired, true), nil, nil
}

func planHooksUninstall(spec AdapterSpec, hooksPath, homeDir string, force bool) (plannedOp, error, error) {
	if symErr := checkTargetSafety(homeDir, hooksPath, true); symErr != nil {
		return conflictOp(hooksPath, symErr.Error()), symErr, nil
	}

	existing, exists, err := readExistingFile(hooksPath)
	if err != nil {
		return plannedOp{}, nil, err
	}
	if !exists {
		return plannedOp{
			action: FileAction{Path: hooksPath, Op: "noop", Changed: false},
		}, nil, nil
	}

	remaining, removeWhole, conflictReason := renderAgyHooksUninstall(existing, force)
	if conflictReason != "" {
		return conflictOp(hooksPath, conflictReason), nil, nil
	}
	if removeWhole {
		return plannedOp{
			action: FileAction{
				Path:     hooksPath,
				Op:       "remove",
				Checksum: sha256Hex(existing),
				Changed:  true,
			},
		}, nil, nil
	}
	if bytes.Equal(existing, remaining) {
		return plannedOp{
			action: FileAction{
				Path:     hooksPath,
				Op:       "noop",
				Checksum: sha256Hex(existing),
				Changed:  false,
			},
		}, nil, nil
	}
	return plannedOp{
		action: FileAction{
			Path:     hooksPath,
			Op:       "update",
			Checksum: sha256Hex(remaining),
			Changed:  true,
		},
		content: remaining,
		backup:  true,
	}, nil, nil
}

func planConfigUninstall(spec AdapterSpec, cfgPath, homeDir string, force bool) (plannedOp, error, error) {
	if symErr := checkTargetSafety(homeDir, cfgPath, true); symErr != nil {
		return conflictOp(cfgPath, symErr.Error()), symErr, nil
	}

	existing, exists, err := readExistingFile(cfgPath)
	if err != nil {
		return plannedOp{}, nil, err
	}
	if !exists {
		return plannedOp{
			action: FileAction{Path: cfgPath, Op: "noop", Changed: false},
		}, nil, nil
	}

	var remaining []byte
	var removeWhole bool
	var conflictReason string
	if spec.ConfigFormat == "toml" {
		remaining, removeWhole, conflictReason = renderCodexTOMLUninstall(existing)
	} else {
		remaining, removeWhole, conflictReason = renderJSONUninstall(existing, force)
	}
	if conflictReason != "" {
		return conflictOp(cfgPath, conflictReason), nil, nil
	}

	if removeWhole {
		return plannedOp{
			action: FileAction{
				Path:     cfgPath,
				Op:       "remove",
				Checksum: sha256Hex(existing),
				Changed:  true,
			},
		}, nil, nil
	}

	if bytes.Equal(existing, remaining) {
		return plannedOp{
			action: FileAction{
				Path:     cfgPath,
				Op:       "noop",
				Checksum: sha256Hex(existing),
				Changed:  false,
			},
		}, nil, nil
	}

	return plannedOp{
		action: FileAction{
			Path:     cfgPath,
			Op:       "update",
			Checksum: sha256Hex(remaining),
			Changed:  true,
		},
		content: remaining,
		backup:  true,
	}, nil, nil
}

func planSkillInstall(skPath, homeDir string, desired []byte, force bool) (plannedOp, error, error) {
	if symErr := checkTargetSafety(homeDir, skPath, true); symErr != nil {
		return conflictOp(skPath, symErr.Error()), symErr, nil
	}

	existing, exists, err := readExistingFile(skPath)
	if err != nil {
		return plannedOp{}, nil, err
	}
	if exists && !bytes.Equal(existing, desired) {
		if !bytes.Contains(existing, []byte(skillManagedMarker)) && !force {
			return conflictOp(skPath, "existing unmanaged skill file"), nil, nil
		}
	}

	return diffWriteOp(skPath, existing, exists, desired, true), nil, nil
}

func planSkillUninstall(skPath, homeDir string, force bool) (plannedOp, error, error) {
	if symErr := checkTargetSafety(homeDir, skPath, false); symErr != nil {
		return conflictOp(skPath, symErr.Error()), symErr, nil
	}

	existing, exists, err := readExistingFile(skPath)
	if err != nil {
		return plannedOp{}, nil, err
	}
	if !exists {
		return plannedOp{
			action: FileAction{Path: skPath, Op: "noop", Changed: false},
		}, nil, nil
	}
	if !bytes.Contains(existing, []byte(skillManagedMarker)) && !force {
		return plannedOp{
			action: FileAction{
				Path:     skPath,
				Op:       "noop",
				Checksum: sha256Hex(existing),
				Changed:  false,
				Reason:   "preserving unmanaged skill file",
			},
		}, nil, nil
	}

	return plannedOp{
		action: FileAction{
			Path:     skPath,
			Op:       "remove",
			Checksum: sha256Hex(existing),
			Changed:  true,
		},
		removeDirIfEmpty: filepath.Dir(skPath),
	}, nil, nil
}

func planRegistryUpsert(registryPath, homeDir, vaultPath, stateDir string, force bool) (plannedOp, error, error) {
	if symErr := checkTargetSafety(homeDir, registryPath, false); symErr != nil {
		return conflictOp(registryPath, symErr.Error()), symErr, nil
	}

	existing, exists, err := readExistingFile(registryPath)
	if err != nil {
		return plannedOp{}, nil, err
	}

	reg := registryFile{}
	if exists && len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &reg); err != nil {
			if !force {
				return conflictOp(registryPath, fmt.Sprintf("invalid registry JSON: %v", err)), nil, nil
			}
			reg = registryFile{}
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	found := false
	for i := range reg.Vaults {
		entryCanon, cErr := canonicalPath(reg.Vaults[i].VaultPath)
		if (cErr == nil && entryCanon == vaultPath) || filepath.Clean(reg.Vaults[i].VaultPath) == vaultPath {
			found = true
			reg.Vaults[i].VaultPath = vaultPath
			if reg.Vaults[i].StateDir != stateDir {
				reg.Vaults[i].StateDir = stateDir
				reg.Vaults[i].RegisteredAt = now
			} else if reg.Vaults[i].RegisteredAt == "" {
				reg.Vaults[i].RegisteredAt = now
			}
			break
		}
	}
	if !found {
		reg.Vaults = append(reg.Vaults, registryEntry{
			VaultPath:    vaultPath,
			StateDir:     stateDir,
			RegisteredAt: now,
		})
	}
	slices.SortFunc(reg.Vaults, func(a, b registryEntry) int {
		return strings.Compare(a.VaultPath, b.VaultPath)
	})

	desired, err := marshalIndentedJSON(reg)
	if err != nil {
		return plannedOp{}, nil, err
	}
	return diffWriteOp(registryPath, existing, exists, desired, false), nil, nil
}

func planRegistryRemove(registryPath, homeDir, vaultPath string, force bool) (plannedOp, error, error) {
	if symErr := checkTargetSafety(homeDir, registryPath, false); symErr != nil {
		return conflictOp(registryPath, symErr.Error()), symErr, nil
	}

	existing, exists, err := readExistingFile(registryPath)
	if err != nil {
		return plannedOp{}, nil, err
	}
	if !exists {
		return plannedOp{}, nil, nil
	}

	var reg registryFile
	if len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &reg); err != nil {
			if !force {
				return conflictOp(registryPath, fmt.Sprintf("invalid registry JSON: %v", err)), nil, nil
			}
			return plannedOp{}, nil, nil
		}
	}

	canonTarget, cErr := canonicalPath(vaultPath)
	if cErr != nil {
		canonTarget = filepath.Clean(vaultPath)
	}
	filtered := make([]registryEntry, 0, len(reg.Vaults))
	removed := false
	for _, entry := range reg.Vaults {
		entryCanon, eErr := canonicalPath(entry.VaultPath)
		if (eErr == nil && entryCanon == canonTarget) || filepath.Clean(entry.VaultPath) == canonTarget {
			removed = true
			continue
		}
		filtered = append(filtered, entry)
	}
	if !removed {
		return plannedOp{
			action: FileAction{
				Path:     registryPath,
				Op:       "noop",
				Checksum: sha256Hex(existing),
				Changed:  false,
			},
		}, nil, nil
	}
	reg.Vaults = filtered
	desired, err := marshalIndentedJSON(reg)
	if err != nil {
		return plannedOp{}, nil, err
	}
	return plannedOp{
		action: FileAction{
			Path:     registryPath,
			Op:       "update",
			Checksum: sha256Hex(desired),
			Changed:  true,
		},
		content: desired,
	}, nil, nil
}

func renderJSONInstall(existing []byte, exists bool, spec AdapterSpec, homeDir, binaryPath, vaultPath, stateDir, registryPath string, force bool) ([]byte, string) {
	root := map[string]any{}
	if exists && len(bytes.TrimSpace(existing)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(existing))
		dec.UseNumber()
		if err := dec.Decode(&root); err != nil {
			if !force {
				return nil, fmt.Sprintf("invalid JSON config: %v", err)
			}
			root = map[string]any{}
		}
		if root == nil {
			root = map[string]any{}
		}
	}

	mcpServers := map[string]any{}
	if rawMCP, ok := root["mcpServers"]; ok {
		m, ok := rawMCP.(map[string]any)
		if !ok {
			if !force {
				return nil, "existing mcpServers field is not a JSON object"
			}
		} else {
			mcpServers = m
		}
	}

	if existingKernmd, ok := mcpServers["kernmd"]; ok {
		if !isManagedJSONObject(existingKernmd) && !force {
			return nil, "existing unmanaged mcpServers.kernmd entry"
		}
	}

	switch spec.Name {
	case ClientOMP:
		// omp enforces additionalProperties: false on mcp.json server objects, so ownership lives in env.
		mcpServers["kernmd"] = map[string]any{
			"command": binaryPath,
			"args":    buildMCPArgs(vaultPath, stateDir),
			"cwd":     homeDir,
			"env": map[string]any{
				managedEnvKey: managedByValue,
			},
		}
	case ClientAgy:
		mcpServers["kernmd"] = map[string]any{
			"command": binaryPath,
			"args":    buildMCPArgs(vaultPath, stateDir),
			"env": map[string]any{
				managedEnvKey: managedByValue,
			},
		}
	default:
		mcpServers["kernmd"] = map[string]any{
			managedByKey: managedByValue,
			"command":    binaryPath,
			"args":       buildMCPArgs(vaultPath, stateDir),
		}
	}
	root["mcpServers"] = mcpServers

	if spec.HooksSupported && spec.HooksRelPath == spec.ConfigRelPath {
		hooksMap := map[string]any{}
		if rawHooks, ok := root["hooks"]; ok {
			h, ok := rawHooks.(map[string]any)
			if !ok {
				if !force {
					return nil, "existing hooks field is not a JSON object"
				}
			} else {
				hooksMap = h
			}
		}

		desiredHooks := buildHookSpecs(spec, binaryPath, registryPath)
		for _, hs := range desiredHooks {
			var preserved []any
			if rawList, ok := hooksMap[hs.event]; ok {
				list, ok := rawList.([]any)
				if !ok {
					if !force {
						return nil, fmt.Sprintf("existing hooks.%s field is not a JSON array", hs.event)
					}
				} else {
					for _, item := range list {
						if isManagedHookEntry(item) {
							continue
						}
						if looksLikeUnmanagedKernmdHook(item) && !force {
							return nil, fmt.Sprintf("existing unmanaged kernmd hook under hooks.%s", hs.event)
						}
						if !looksLikeUnmanagedKernmdHook(item) {
							preserved = append(preserved, item)
						}
					}
				}
			}
			preserved = append(preserved, map[string]any{
				managedByKey: managedByValue,
				"matcher":    hs.matcher,
				"hooks": []any{
					map[string]any{
						"type":       "command",
						"command":    hs.command,
						managedByKey: managedByValue,
					},
				},
			})
			hooksMap[hs.event] = preserved
		}
		root["hooks"] = hooksMap
	}

	out, err := marshalIndentedJSON(root)
	if err != nil {
		return nil, err.Error()
	}
	return out, ""
}

func renderAgyHooksInstall(existing []byte, exists bool, spec AdapterSpec, binaryPath, registryPath string, force bool) ([]byte, string) {
	root := map[string]any{}
	if exists && len(bytes.TrimSpace(existing)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(existing))
		dec.UseNumber()
		if err := dec.Decode(&root); err != nil {
			if !force {
				return nil, fmt.Sprintf("invalid JSON hooks config: %v", err)
			}
			root = map[string]any{}
		}
		if root == nil {
			root = map[string]any{}
		}
	}

	if existingGroup, ok := root["kernmd"]; ok {
		if !isManagedAgyHookGroup(existingGroup) && !force {
			return nil, "existing unmanaged kernmd entry in agy hooks.json"
		}
	}

	desiredHooks := buildHookSpecs(spec, binaryPath, registryPath)
	group := make(map[string]any, len(desiredHooks))
	for _, hs := range desiredHooks {
		handler := map[string]any{
			"type":    "command",
			"command": hs.command,
		}
		// agy expects flat handler arrays for SessionStart/Stop and matcher groups for tool events.
		if hs.matcher == "" {
			group[hs.event] = []any{handler}
		} else {
			group[hs.event] = []any{
				map[string]any{
					"matcher": hs.matcher,
					"hooks":   []any{handler},
				},
			}
		}
	}
	root["kernmd"] = group

	out, err := marshalIndentedJSON(root)
	if err != nil {
		return nil, err.Error()
	}
	return out, ""
}

func renderAgyHooksUninstall(existing []byte, force bool) ([]byte, bool, string) {
	root := map[string]any{}
	if len(bytes.TrimSpace(existing)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(existing))
		dec.UseNumber()
		if err := dec.Decode(&root); err != nil {
			if !force {
				return nil, false, fmt.Sprintf("invalid JSON hooks config: %v", err)
			}
			return nil, false, ""
		}
	}
	if root == nil {
		return nil, true, ""
	}

	if existingGroup, ok := root["kernmd"]; ok {
		if !isManagedAgyHookGroup(existingGroup) && !force {
			return nil, false, "existing unmanaged kernmd entry in agy hooks.json"
		}
		delete(root, "kernmd")
	}

	if len(root) == 0 {
		return nil, true, ""
	}

	out, err := marshalIndentedJSON(root)
	if err != nil {
		return nil, false, err.Error()
	}
	return out, false, ""
}

func renderJSONUninstall(existing []byte, force bool) ([]byte, bool, string) {
	root := map[string]any{}
	if len(bytes.TrimSpace(existing)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(existing))
		dec.UseNumber()
		if err := dec.Decode(&root); err != nil {
			if !force {
				return nil, false, fmt.Sprintf("invalid JSON config: %v", err)
			}
			return nil, false, ""
		}
	}
	if root == nil {
		return nil, true, ""
	}

	if rawMCP, ok := root["mcpServers"]; ok {
		if m, ok := rawMCP.(map[string]any); ok {
			if entry, hasKernmd := m["kernmd"]; hasKernmd {
				if !isManagedJSONObject(entry) && !force {
					return nil, false, "existing unmanaged mcpServers.kernmd entry"
				}
				delete(m, "kernmd")
			}
			if len(m) == 0 {
				delete(root, "mcpServers")
			}
		}
	}

	if rawHooks, ok := root["hooks"]; ok {
		if h, ok := rawHooks.(map[string]any); ok {
			for ev, rawList := range h {
				list, ok := rawList.([]any)
				if !ok {
					continue
				}
				kept := make([]any, 0, len(list))
				for _, item := range list {
					if isManagedHookEntry(item) {
						continue
					}
					kept = append(kept, item)
				}
				if len(kept) == 0 {
					delete(h, ev)
				} else {
					h[ev] = kept
				}
			}
			if len(h) == 0 {
				delete(root, "hooks")
			}
		}
	}

	if len(root) == 0 {
		return nil, true, ""
	}

	out, err := marshalIndentedJSON(root)
	if err != nil {
		return nil, false, err.Error()
	}
	return out, false, ""
}

func renderCodexTOMLInstall(existing []byte, exists bool, binaryPath, vaultPath, stateDir string, force bool) ([]byte, string) {
	before, after, err := splitCodexManagedBlock(string(existing))
	if err != nil {
		if !force {
			return nil, err.Error()
		}
		before = string(existing)
		after = ""
	}

	outside := before + "\n" + after
	if hasUnmanagedCodexKernmd(outside) {
		if !force {
			return nil, "existing unmanaged kernmd section in codex config.toml"
		}
		before = stripCodexKernmdSections(before)
		after = stripCodexKernmdSections(after)
	}

	block := buildCodexManagedBlock(binaryPath, vaultPath, stateDir)
	merged := joinCodexParts(before, block, after, exists)
	return []byte(merged), ""
}

func renderCodexTOMLUninstall(existing []byte) ([]byte, bool, string) {
	text := string(existing)
	if !strings.Contains(text, codexBeginMarker) && !strings.Contains(text, codexEndMarker) {
		return existing, false, ""
	}
	before, after, err := splitCodexManagedBlock(text)
	if err != nil {
		return nil, false, err.Error()
	}
	combined := joinCodexOutside(before, after)
	if strings.TrimSpace(combined) == "" {
		return nil, true, ""
	}
	return []byte(combined), false, ""
}

func splitCodexManagedBlock(text string) (string, string, error) {
	beginIdx := strings.Index(text, codexBeginMarker)
	endIdx := strings.Index(text, codexEndMarker)
	if beginIdx == -1 && endIdx == -1 {
		return text, "", nil
	}
	if beginIdx == -1 || endIdx == -1 || endIdx < beginIdx {
		return "", "", errors.New("malformed kernmd managed markers in codex config.toml")
	}
	if strings.Count(text, codexBeginMarker) > 1 || strings.Count(text, codexEndMarker) > 1 {
		return "", "", errors.New("duplicate kernmd managed markers in codex config.toml")
	}
	before := text[:beginIdx]
	afterStart := endIdx + len(codexEndMarker)
	if afterStart < len(text) && text[afterStart] == '\r' {
		afterStart++
	}
	if afterStart < len(text) && text[afterStart] == '\n' {
		afterStart++
	}
	after := text[afterStart:]
	return before, after, nil
}

func hasUnmanagedCodexKernmd(outside string) bool {
	for _, rawLine := range strings.Split(outside, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch line {
		case "[mcp_servers.kernmd]", `[mcp_servers."kernmd"]`, "[hooks.kernmd]", `[hooks."kernmd"]`:
			return true
		}
		if strings.HasPrefix(line, "mcp_servers.kernmd") || strings.HasPrefix(line, "hooks.kernmd") {
			return true
		}
	}
	return false
}

func stripCodexKernmdSections(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if trimmed == "[mcp_servers.kernmd]" || trimmed == `[mcp_servers."kernmd"]` ||
				trimmed == "[hooks.kernmd]" || trimmed == `[hooks."kernmd"]` {
				skipping = true
				continue
			}
			skipping = false
		}
		if skipping {
			continue
		}
		if strings.HasPrefix(trimmed, "mcp_servers.kernmd") || strings.HasPrefix(trimmed, "hooks.kernmd") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func buildCodexManagedBlock(binaryPath, vaultPath, stateDir string) string {
	args := buildMCPArgs(vaultPath, stateDir)
	quotedArgs := make([]string, len(args))
	for i, a := range args {
		quotedArgs[i] = strconv.Quote(a)
	}

	var b strings.Builder
	b.WriteString(codexBeginMarker + "\n")
	b.WriteString("[mcp_servers.kernmd]\n")
	b.WriteString("command = " + strconv.Quote(binaryPath) + "\n")
	b.WriteString("args = [" + strings.Join(quotedArgs, ", ") + "]\n")
	b.WriteString(codexEndMarker + "\n")
	return b.String()
}

func joinCodexParts(before, block, after string, existed bool) string {
	beforeTrimmed := strings.TrimRight(before, "\r\n")
	afterTrimmed := strings.TrimLeft(after, "\r\n")
	var b strings.Builder
	if beforeTrimmed != "" {
		b.WriteString(beforeTrimmed)
		b.WriteString("\n\n")
	}
	b.WriteString(block)
	if afterTrimmed != "" {
		b.WriteString("\n")
		b.WriteString(afterTrimmed)
		if !strings.HasSuffix(afterTrimmed, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func joinCodexOutside(before, after string) string {
	beforeTrimmed := strings.TrimRight(before, "\r\n")
	afterTrimmed := strings.TrimLeft(after, "\r\n")
	switch {
	case beforeTrimmed == "" && afterTrimmed == "":
		return ""
	case beforeTrimmed == "":
		if strings.HasSuffix(afterTrimmed, "\n") {
			return afterTrimmed
		}
		return afterTrimmed + "\n"
	case afterTrimmed == "":
		return beforeTrimmed + "\n"
	default:
		out := beforeTrimmed + "\n\n" + afterTrimmed
		if !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		return out
	}
}

type hookSpec struct {
	event   string
	matcher string
	command string
}

func buildHookSpecs(spec AdapterSpec, binaryPath, registryPath string) []hookSpec {
	preMatcher := joinToolNames(spec.ToolMap, "grep", "glob", "shell")
	postMatcher := joinToolNames(spec.ToolMap, "edit", "write")
	return []hookSpec{
		{
			event:   "SessionStart",
			matcher: "",
			command: hookCommand(binaryPath, "session-start", spec.Name, registryPath),
		},
		{
			event:   "PreToolUse",
			matcher: preMatcher,
			command: hookCommand(binaryPath, "pre-tool-use", spec.Name, registryPath),
		},
		{
			event:   "PostToolUse",
			matcher: postMatcher,
			command: hookCommand(binaryPath, "post-tool-use", spec.Name, registryPath),
		},
		{
			event:   "Stop",
			matcher: "",
			command: hookCommand(binaryPath, "stop", spec.Name, registryPath),
		},
	}
}

func joinToolNames(toolMap map[string]string, keys ...string) string {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if v := strings.TrimSpace(toolMap[k]); v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, "|")
}

func hookCommand(binaryPath, subcmd string, client ClientName, registryPath string) string {
	parts := []string{
		shellQuote(binaryPath),
		"hook",
		subcmd,
		"--client",
		string(client),
		"--registry",
		shellQuote(registryPath),
		"--json",
	}
	return strings.Join(parts, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '/' || c == '.' || c == '_' || c == '-' || c == ':' || c == '@') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildMCPArgs(vaultPath, stateDir string) []string {
	args := []string{"mcp"}
	if vaultPath != "" {
		args = append(args, "--vault", vaultPath)
	}
	if stateDir != "" {
		args = append(args, "--state-dir", stateDir)
	}
	return args
}

func isManagedJSONObject(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if m[managedByKey] == managedByValue {
		return true
	}
	if envMap, ok := m["env"].(map[string]any); ok {
		return envMap[managedEnvKey] == managedByValue
	}
	return false
}

func isManagedAgyHookCommand(cmd string) bool {
	return strings.Contains(cmd, "hook ") &&
		strings.Contains(cmd, "--client agy") &&
		strings.Contains(cmd, "--registry ") &&
		strings.Contains(cmd, "--json")
}

func isManagedAgyHookGroup(v any) bool {
	group, ok := v.(map[string]any)
	if !ok || len(group) == 0 {
		return false
	}
	if group[managedByKey] == managedByValue {
		return true
	}
	foundHandler := false
	for _, rawList := range group {
		list, ok := rawList.([]any)
		if !ok || len(list) == 0 {
			return false
		}
		for _, item := range list {
			im, ok := item.(map[string]any)
			if !ok {
				return false
			}
			if nested, hasNested := im["hooks"].([]any); hasNested {
				if len(nested) == 0 {
					return false
				}
				for _, h := range nested {
					hm, ok := h.(map[string]any)
					if !ok {
						return false
					}
					cmd, _ := hm["command"].(string)
					if !isManagedAgyHookCommand(cmd) {
						return false
					}
					foundHandler = true
				}
				continue
			}
			cmd, _ := im["command"].(string)
			if !isManagedAgyHookCommand(cmd) {
				return false
			}
			foundHandler = true
		}
	}
	return foundHandler
}

func isManagedAgyHooksPresent(existing []byte) bool {
	var root map[string]any
	if err := json.Unmarshal(existing, &root); err != nil {
		return false
	}
	group, ok := root["kernmd"].(map[string]any)
	if !ok || !isManagedAgyHookGroup(group) {
		return false
	}
	for _, ev := range []string{"SessionStart", "PreToolUse", "PostToolUse", "Stop"} {
		if _, ok := group[ev]; !ok {
			return false
		}
	}
	return true
}

func isManagedConfigPresent(existing []byte, spec AdapterSpec) bool {
	if spec.ConfigFormat == "toml" {
		text := string(existing)
		if !strings.Contains(text, codexBeginMarker) || !strings.Contains(text, codexEndMarker) {
			return false
		}
		before, after, err := splitCodexManagedBlock(text)
		if err != nil {
			return false
		}
		if hasUnmanagedCodexKernmd(before + "\n" + after) {
			return false
		}
		return strings.Contains(text, "[mcp_servers.kernmd]")
	}

	var root map[string]any
	if err := json.Unmarshal(existing, &root); err != nil {
		return false
	}
	mcpServers, ok := root["mcpServers"].(map[string]any)
	if !ok || !isManagedJSONObject(mcpServers["kernmd"]) {
		return false
	}
	if spec.HooksSupported && spec.HooksRelPath == spec.ConfigRelPath {
		hooksMap, ok := root["hooks"].(map[string]any)
		if !ok {
			return false
		}
		for _, ev := range []string{"SessionStart", "PreToolUse", "PostToolUse", "Stop"} {
			list, ok := hooksMap[ev].([]any)
			if !ok {
				return false
			}
			found := false
			for _, item := range list {
				if isManagedHookEntry(item) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

func isManagedHookEntry(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if m[managedByKey] == managedByValue {
		return true
	}
	rawHooks, ok := m["hooks"].([]any)
	if !ok || len(rawHooks) == 0 {
		return false
	}
	for _, h := range rawHooks {
		hm, ok := h.(map[string]any)
		if !ok || hm[managedByKey] != managedByValue {
			return false
		}
	}
	return true
}

func looksLikeUnmanagedKernmdHook(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	rawHooks, ok := m["hooks"].([]any)
	if !ok {
		return false
	}
	for _, h := range rawHooks {
		hm, ok := h.(map[string]any)
		if !ok {
			continue
		}
		cmd, _ := hm["command"].(string)
		if strings.Contains(cmd, "kernmd") && strings.Contains(cmd, "hook ") {
			return true
		}
	}
	return false
}

func diffWriteOp(path string, existing []byte, exists bool, desired []byte, backup bool) plannedOp {
	sum := sha256Hex(desired)
	if exists && bytes.Equal(existing, desired) {
		return plannedOp{
			action: FileAction{
				Path:     path,
				Op:       "noop",
				Checksum: sum,
				Changed:  false,
			},
		}
	}
	opName := "create"
	needsBak := false
	if exists {
		opName = "update"
		needsBak = backup
	}
	return plannedOp{
		action: FileAction{
			Path:     path,
			Op:       opName,
			Checksum: sum,
			Changed:  true,
		},
		content: desired,
		backup:  needsBak,
	}
}

func conflictOp(path, reason string) plannedOp {
	return plannedOp{
		action: FileAction{
			Path:   path,
			Op:     "conflict",
			Status: "conflict",
			Reason: reason,
		},
	}
}

func executePlan(ops []plannedOp) ([]string, error) {
	var backups []string
	for _, op := range ops {
		if !op.action.Changed {
			continue
		}
		if op.action.Op == "remove" {
			if err := os.Remove(op.action.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return backups, fmt.Errorf("remove %q: %w", op.action.Path, err)
			}
			if op.removeDirIfEmpty != "" {
				_ = os.Remove(op.removeDirIfEmpty)
			}
			continue
		}

		if op.backup {
			existing, err := os.ReadFile(op.action.Path)
			if err != nil {
				return backups, fmt.Errorf("read %q for backup: %w", op.action.Path, err)
			}
			bakPath := op.action.Path + ".bak"
			if err := writeFileAtomic(bakPath, existing, 0o644); err != nil {
				return backups, fmt.Errorf("write backup %q: %w", bakPath, err)
			}
			backups = append(backups, bakPath)
		}

		if err := writeFileAtomic(op.action.Path, op.content, 0o644); err != nil {
			return backups, fmt.Errorf("write %q: %w", op.action.Path, err)
		}
	}
	return backups, nil
}

func checkTargetSafety(homeDir, targetPath string, checkBackup bool) error {
	if err := checkNoSymlink(homeDir, targetPath); err != nil {
		return err
	}
	if checkBackup {
		bakPath := targetPath + ".bak"
		if err := checkLstatNotSymlink(bakPath); err != nil {
			return err
		}
	}
	return nil
}

func checkNoSymlink(homeDir, targetPath string) error {
	if err := checkLstatNotSymlink(homeDir); err != nil {
		return err
	}
	rel, err := filepath.Rel(homeDir, targetPath)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		cur := homeDir
		if rel == "." {
			return nil
		}
		for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
			if seg == "" || seg == "." {
				continue
			}
			cur = filepath.Join(cur, seg)
			if err := checkLstatNotSymlink(cur); err != nil {
				return err
			}
		}
		return nil
	}

	if err := checkLstatNotSymlink(filepath.Dir(targetPath)); err != nil {
		return err
	}
	return checkLstatNotSymlink(targetPath)
}

func checkLstatNotSymlink(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymlinkTarget, path)
	}
	return nil
}

func readExistingFile(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read %q: %w", path, err)
	}
	return data, true, nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".kernmd-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func marshalIndentedJSON(v any) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func resolveHomeDir(homeDir string) (string, error) {
	if strings.TrimSpace(homeDir) != "" {
		return filepath.Abs(homeDir)
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Abs(h)
}

func defaultStateDirForHome(homeDir, canonicalVault string) string {
	sum := sha256.Sum256([]byte(canonicalVault))
	hash12 := hex.EncodeToString(sum[:])[:12]
	return filepath.Join(homeDir, ".local", "share", "kernmd", hash12)
}

func ensureOutsideVault(canonicalVault, canonicalState string) error {
	rel, err := filepath.Rel(canonicalVault, canonicalState)
	if err != nil {
		return fmt.Errorf("compare vault and state paths: %w", err)
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return fmt.Errorf("state dir %q must be outside vault path %q", canonicalState, canonicalVault)
	}
	return nil
}

func canonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// Resolve symlinks on the deepest existing ancestor when leaf directories do not exist yet.
	cur := abs
	var suffix []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				r = filepath.Join(r, suffix[i])
			}
			return r, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
}
