package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/omertahaoztop/kernmd/internal/clients"
	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/hooks"
)

func runClients(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: kernmd clients <install|uninstall|status> [client] [flags]")
	}

	subcmd := args[0]
	switch subcmd {
	case "install", "uninstall":
		return runClientsMutate(subcmd, args[1:], stdout, stderr)
	case "status":
		return runClientsStatus(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown clients subcommand %q (expected install, uninstall, or status)", subcmd)
	}
}

func runClientsMutate(mode string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("clients "+mode, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		vaultPath    string
		stateDir     string
		homeDir      string
		registryPath string
		binaryPath   string
		apply        bool
		force        bool
		jsonOut      bool
	)
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path (must be outside vault)")
	fs.StringVar(&homeDir, "home", "", "Home directory containing client configs")
	fs.StringVar(&registryPath, "registry", "", "Path to external vault registry JSON")
	fs.StringVar(&binaryPath, "binary", "", "Path to kernmd binary recorded in client configs")
	fs.BoolVar(&apply, "apply", false, "Apply planned changes (default is dry-run)")
	fs.BoolVar(&force, "force", false, "Overwrite conflicting unmanaged kernmd entries")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	pos, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("usage: kernmd clients %s <agy|omp|claude|codex> [flags]", mode)
	}

	resolvedHome, err := resolveClientHome(homeDir)
	if err != nil {
		return err
	}
	resolvedReg := resolveRegistry(resolvedHome, registryPath)
	if strings.TrimSpace(vaultPath) == "" {
		vaultPath = os.Getenv("KERNMD_VAULT_PATH")
	}
	if strings.TrimSpace(stateDir) == "" {
		stateDir = os.Getenv("KERNMD_STATE_DIR")
	}

	opts := clients.InstallOptions{
		Client:       clients.ClientName(strings.TrimSpace(pos[0])),
		HomeDir:      resolvedHome,
		BinaryPath:   resolveClientBinary(binaryPath),
		VaultPath:    strings.TrimSpace(vaultPath),
		StateDir:     strings.TrimSpace(stateDir),
		RegistryPath: resolvedReg,
		Apply:        apply,
		Force:        force,
	}

	var res clients.PlanResult
	if mode == "uninstall" {
		res, err = clients.Uninstall(opts)
	} else {
		res, err = clients.Install(opts)
	}
	if err != nil {
		if jsonOut && len(res.Actions) > 0 {
			_ = writePrettyJSON(stdout, res)
		}
		return err
	}

	if jsonOut {
		return writePrettyJSON(stdout, res)
	}
	printPlanResult(stdout, res, mode)
	return nil
}

func runClientsStatus(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("clients status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		vaultPath    string
		stateDir     string
		homeDir      string
		registryPath string
		binaryPath   string
		jsonOut      bool
	)
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.StringVar(&homeDir, "home", "", "Home directory containing client configs")
	fs.StringVar(&registryPath, "registry", "", "Path to external vault registry JSON")
	fs.StringVar(&binaryPath, "binary", "", "Path to kernmd binary recorded in client configs")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	pos, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	resolvedHome, err := resolveClientHome(homeDir)
	if err != nil {
		return err
	}
	resolvedReg := resolveRegistry(resolvedHome, registryPath)
	if strings.TrimSpace(vaultPath) == "" {
		vaultPath = os.Getenv("KERNMD_VAULT_PATH")
	}
	if strings.TrimSpace(stateDir) == "" {
		stateDir = os.Getenv("KERNMD_STATE_DIR")
	}

	targets := clients.SupportedClients()
	single := false
	if len(pos) > 0 && strings.TrimSpace(pos[0]) != "" {
		single = true
		targets = []clients.ClientName{clients.ClientName(strings.TrimSpace(pos[0]))}
	}

	results := make([]clients.PlanResult, 0, len(targets))
	for _, clientName := range targets {
		res, err := clients.Status(clients.InstallOptions{
			Client:       clientName,
			HomeDir:      resolvedHome,
			BinaryPath:   resolveClientBinary(binaryPath),
			VaultPath:    strings.TrimSpace(vaultPath),
			StateDir:     strings.TrimSpace(stateDir),
			RegistryPath: resolvedReg,
		})
		if err != nil {
			return err
		}
		results = append(results, res)
	}

	if jsonOut {
		if single {
			return writePrettyJSON(stdout, results[0])
		}
		return writePrettyJSON(stdout, struct {
			Clients []clients.PlanResult `json:"clients"`
		}{
			Clients: results,
		})
	}

	for i, res := range results {
		if i > 0 {
			_, _ = fmt.Fprintln(stdout)
		}
		printPlanResult(stdout, res, "status")
	}
	return nil
}

func runHook(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: kernmd hook <session-start|pre-tool-use|post-tool-use|stop> [flags]")
	}

	event := args[0]
	switch event {
	case "session-start", "pre-tool-use", "post-tool-use", "stop":
	default:
		return fmt.Errorf("unknown hook event %q (expected session-start, pre-tool-use, post-tool-use, or stop)", event)
	}

	fs := flag.NewFlagSet("hook "+event, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		client       string
		cwd          string
		vaultPath    string
		sessionID    string
		toolName     string
		filePath     string
		command      string
		homeDir      string
		registryPath string
		maxChars     int
		jsonOut      bool
	)
	fs.StringVar(&client, "client", "", "Client name (agy, omp, claude, codex)")
	fs.StringVar(&cwd, "cwd", "", "Working directory")
	fs.StringVar(&vaultPath, "vault", "", "Explicit vault directory path")
	fs.StringVar(&sessionID, "session", "", "Agent session identifier")
	fs.StringVar(&toolName, "tool", "", "Tool name for pre-tool-use")
	fs.StringVar(&filePath, "file", "", "File path for post-tool-use or stop")
	fs.StringVar(&command, "command", "", "Shell command for pre-tool-use")
	fs.StringVar(&homeDir, "home", "", "Home directory for default registry lookup")
	fs.StringVar(&registryPath, "registry", "", "Path to external vault registry JSON")
	fs.IntVar(&maxChars, "max-chars", 0, "Maximum character budget for session-start context")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	if _, err := parseFlagsInterspersed(fs, args[1:]); err != nil {
		return err
	}

	if strings.TrimSpace(os.Getenv("KERNMD_SKIP")) == "1" {
		return nil
	}

	input, err := readHookInput(stdin)
	if err != nil {
		return err
	}
	if strings.TrimSpace(client) != "" {
		input.Client = strings.TrimSpace(client)
	}
	if strings.TrimSpace(cwd) != "" {
		input.Cwd = strings.TrimSpace(cwd)
	}
	if strings.TrimSpace(vaultPath) != "" {
		input.VaultPath = strings.TrimSpace(vaultPath)
	}
	if strings.TrimSpace(sessionID) != "" {
		input.SessionID = strings.TrimSpace(sessionID)
	}
	if strings.TrimSpace(toolName) != "" {
		input.ToolName = strings.TrimSpace(toolName)
	}
	if strings.TrimSpace(filePath) != "" {
		input.FilePath = strings.TrimSpace(filePath)
	}
	if strings.TrimSpace(command) != "" {
		input.Command = strings.TrimSpace(command)
	}
	if strings.TrimSpace(input.Cwd) == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			input.Cwd = wd
		}
	}

	resolvedHome, err := resolveClientHome(homeDir)
	if err != nil {
		return err
	}
	resolvedReg := resolveRegistry(resolvedHome, registryPath)

	switch event {
	case "session-start":
		budget := maxChars
		if budget <= 0 && input.Client != "" {
			if spec, specErr := clients.GetAdapter(clients.ClientName(input.Client)); specErr == nil {
				budget = spec.DefaultCharBudget
			}
		}
		out, err := hooks.RunSessionStart(ctx, resolvedReg, input, budget)
		if err != nil {
			return err
		}
		if out.Context == "" {
			return nil
		}
		if jsonOut {
			return writePrettyJSON(stdout, out)
		}
		_, _ = fmt.Fprintln(stdout, out.Context)
		return nil

	case "pre-tool-use":
		msg, nudged, err := hooks.RunPreToolUse(resolvedReg, input)
		if err != nil {
			return err
		}
		if !nudged || msg == "" {
			return nil
		}
		if jsonOut {
			return writePrettyJSON(stdout, struct {
				Nudged            bool   `json:"nudged"`
				AdditionalContext string `json:"additionalContext"`
			}{
				Nudged:            true,
				AdditionalContext: msg,
			})
		}
		_, _ = fmt.Fprintln(stdout, msg)
		return nil

	case "post-tool-use":
		msg, err := hooks.RunPostToolUse(resolvedReg, input)
		if err != nil {
			return err
		}
		if msg == "" {
			return nil
		}
		if jsonOut {
			return writePrettyJSON(stdout, struct {
				AdditionalContext string `json:"additionalContext"`
			}{
				AdditionalContext: msg,
			})
		}
		_, _ = fmt.Fprintln(stdout, msg)
		return nil

	case "stop":
		entries, err := hooks.RecordStopReceipt(resolvedReg, input)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return nil
		}
		if jsonOut {
			return writePrettyJSON(stdout, struct {
				Receipts []hooks.ReceiptEntry `json:"receipts"`
				Count    int                  `json:"count"`
			}{
				Receipts: entries,
				Count:    len(entries),
			})
		}
		for _, e := range entries {
			_, _ = fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\n", e.Action, e.Path, e.Visibility, e.Reason)
		}
		return nil
	}

	return nil
}

func runReceipts(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("receipts", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		vaultPath    string
		stateDir     string
		homeDir      string
		registryPath string
		limit        int
		jsonOut      bool
	)
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.StringVar(&homeDir, "home", "", "Home directory for default registry lookup")
	fs.StringVar(&registryPath, "registry", "", "Path to external vault registry JSON")
	fs.IntVar(&limit, "limit", 50, "Maximum number of receipts to return (<=0 returns all)")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	resolvedHome, err := resolveClientHome(homeDir)
	if err != nil {
		return err
	}
	resolvedReg := resolveRegistry(resolvedHome, registryPath)

	resolvedState := strings.TrimSpace(stateDir)
	if resolvedState == "" {
		resolvedState = strings.TrimSpace(os.Getenv("KERNMD_STATE_DIR"))
	}
	if resolvedState == "" {
		vp := strings.TrimSpace(vaultPath)
		if vp == "" {
			vp = strings.TrimSpace(os.Getenv("KERNMD_VAULT_PATH"))
		}
		if vp != "" {
			if entry, ok, lErr := hooks.LookupVault(resolvedReg, vp); lErr == nil && ok {
				resolvedState = entry.StateDir
			} else if strings.TrimSpace(homeDir) != "" {
				resolvedState = defaultStateDirUnderHome(resolvedHome, vp)
			} else {
				sd, sdErr := config.DefaultStateDir(vp)
				if sdErr != nil {
					return sdErr
				}
				resolvedState = sd
			}
		} else if wd, wdErr := os.Getwd(); wdErr == nil {
			if entry, ok, lErr := hooks.LookupVault(resolvedReg, wd); lErr == nil && ok {
				resolvedState = entry.StateDir
			}
		}
	}
	if resolvedState == "" {
		return errors.New("state-dir or vault is required (pass --state-dir, --vault, or run inside a registered vault)")
	}

	entries, err := hooks.ListReceipts(resolvedState, limit)
	if err != nil {
		return err
	}
	if jsonOut {
		return writePrettyJSON(stdout, struct {
			Receipts []hooks.ReceiptEntry `json:"receipts"`
			Count    int                  `json:"count"`
		}{
			Receipts: entries,
			Count:    len(entries),
		})
	}
	if len(entries) == 0 {
		_, _ = fmt.Fprintln(stdout, "No receipts.")
		return nil
	}
	for _, e := range entries {
		_, _ = fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\t%s\n",
			e.Timestamp, e.Client, e.Action, e.Visibility, e.Path, e.Reason)
	}
	return nil
}

func runLink(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		vaultPath    string
		stateDir     string
		project      string
		homeDir      string
		registryPath string
		jsonOut      bool
	)
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.StringVar(&project, "project", "", "Project name in vault frontmatter (defaults to repo directory name)")
	fs.StringVar(&homeDir, "home", "", "Home directory for default registry lookup")
	fs.StringVar(&registryPath, "registry", "", "Path to external vault registry JSON")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	pos, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}
	repoPath := ""
	if len(pos) > 0 {
		repoPath = pos[0]
	} else if wd, wdErr := os.Getwd(); wdErr == nil {
		repoPath = wd
	}
	if strings.TrimSpace(repoPath) == "" {
		return errors.New("repo path is required")
	}

	resolvedHome, err := resolveClientHome(homeDir)
	if err != nil {
		return err
	}
	resolvedReg := resolveRegistry(resolvedHome, registryPath)

	cfg, err := config.Load("", config.Overrides{VaultPath: vaultPath, StateDir: stateDir})
	if err != nil {
		return err
	}
	vp := strings.TrimSpace(vaultPath)
	if vp == "" {
		vp = strings.TrimSpace(cfg.VaultPath)
	}
	sd := strings.TrimSpace(stateDir)
	if sd == "" {
		sd = strings.TrimSpace(cfg.StateDir)
	}
	if vp == "" {
		if vaults, vErr := config.DiscoverVaults(); vErr == nil && len(vaults) == 1 {
			vp = vaults[0].VaultPath
			if sd == "" {
				sd = vaults[0].StateDir
			}
		}
	}
	if vp == "" {
		return errors.New("vault path is required (pass --vault or initialize a single default vault)")
	}
	if sd == "" {
		if strings.TrimSpace(homeDir) != "" {
			sd = defaultStateDirUnderHome(resolvedHome, vp)
		} else {
			sd, err = config.DefaultStateDir(vp)
			if err != nil {
				return err
			}
		}
	}

	link, err := hooks.LinkProject(resolvedReg, repoPath, vp, sd, project)
	if err != nil {
		return err
	}
	if jsonOut {
		return writePrettyJSON(stdout, link)
	}
	_, _ = fmt.Fprintf(stdout, "linked %s -> project=%s vault=%s\n", link.RepoPath, link.Project, link.VaultPath)
	return nil
}

func runUnlink(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("unlink", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		homeDir      string
		registryPath string
		jsonOut      bool
	)
	fs.StringVar(&homeDir, "home", "", "Home directory for default registry lookup")
	fs.StringVar(&registryPath, "registry", "", "Path to external vault registry JSON")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	pos, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}
	repoPath := ""
	if len(pos) > 0 {
		repoPath = pos[0]
	} else if wd, wdErr := os.Getwd(); wdErr == nil {
		repoPath = wd
	}
	if strings.TrimSpace(repoPath) == "" {
		return errors.New("repo path is required")
	}

	resolvedHome, err := resolveClientHome(homeDir)
	if err != nil {
		return err
	}
	resolvedReg := resolveRegistry(resolvedHome, registryPath)

	removed, err := hooks.UnlinkProject(resolvedReg, repoPath)
	if err != nil {
		return err
	}
	if jsonOut {
		return writePrettyJSON(stdout, map[string]any{
			"repo_path": repoPath,
			"unlinked":  removed,
		})
	}
	if removed {
		_, _ = fmt.Fprintf(stdout, "unlinked %s\n", repoPath)
	} else {
		_, _ = fmt.Fprintf(stdout, "no link found for %s\n", repoPath)
	}
	return nil
}

func runLinks(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("links", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		homeDir      string
		registryPath string
		jsonOut      bool
	)
	fs.StringVar(&homeDir, "home", "", "Home directory for default registry lookup")
	fs.StringVar(&registryPath, "registry", "", "Path to external vault registry JSON")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	resolvedHome, err := resolveClientHome(homeDir)
	if err != nil {
		return err
	}
	resolvedReg := resolveRegistry(resolvedHome, registryPath)

	links, err := hooks.ListProjectLinks(resolvedReg)
	if err != nil {
		return err
	}
	if jsonOut {
		if links == nil {
			links = []hooks.ProjectLink{}
		}
		return writePrettyJSON(stdout, struct {
			Links []hooks.ProjectLink `json:"links"`
			Count int                 `json:"count"`
		}{
			Links: links,
			Count: len(links),
		})
	}
	if len(links) == 0 {
		_, _ = fmt.Fprintln(stdout, "No project links.")
		return nil
	}
	for _, l := range links {
		_, _ = fmt.Fprintf(stdout, "%s\t%s\t%s\n", l.Project, l.RepoPath, l.VaultPath)
	}
	return nil
}

func resolveClientHome(homeDir string) (string, error) {
	if strings.TrimSpace(homeDir) != "" {
		return filepath.Abs(homeDir)
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Abs(h)
}

func resolveRegistry(homeDir, registryPath string) string {
	if strings.TrimSpace(registryPath) != "" {
		return filepath.Clean(registryPath)
	}
	return hooks.DefaultRegistryPath(homeDir)
}

func resolveClientBinary(explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		return exe
	}
	return "kernmd"
}

func defaultStateDirUnderHome(homeDir, vaultPath string) string {
	abs, err := filepath.Abs(vaultPath)
	if err != nil {
		abs = vaultPath
	}
	if realPath, err := filepath.EvalSymlinks(abs); err == nil {
		abs = realPath
	}
	sum := sha256.Sum256([]byte(abs))
	hash12 := hex.EncodeToString(sum[:])[:12]
	return filepath.Join(homeDir, ".local", "share", "kernmd", hash12)
}

func readHookInput(stdin io.Reader) (hooks.HookInput, error) {
	if stdin == nil {
		return hooks.HookInput{}, nil
	}
	if f, ok := stdin.(*os.File); ok {
		fi, err := f.Stat()
		if err == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
			return hooks.HookInput{}, nil
		}
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
	if err != nil {
		return hooks.HookInput{}, fmt.Errorf("read hook stdin: %w", err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return hooks.HookInput{}, nil
	}

	var payload struct {
		Client          string   `json:"client"`
		SessionID       string   `json:"session_id"`
		ConversationID  string   `json:"conversationId"`
		Cwd             string   `json:"cwd"`
		VaultPath       string   `json:"vault_path"`
		ToolName        string   `json:"tool_name"`
		FilePath        string   `json:"file_path"`
		File            string   `json:"file"`
		Path            string   `json:"path"`
		TargetFile      string   `json:"target_file"`
		TargetFileCamel string   `json:"TargetFile"`
		SearchPath      string   `json:"search_path"`
		SearchPathCamel string   `json:"SearchPath"`
		Directory       string   `json:"directory"`
		DirectoryCamel  string   `json:"Directory"`
		SearchDirectory string   `json:"search_directory"`
		SearchDirCamel  string   `json:"SearchDirectory"`
		Command         string   `json:"command"`
		CommandLine     string   `json:"command_line"`
		CommandLineCap  string   `json:"CommandLine"`
		Paths           []string `json:"paths"`
		ToolInput       struct {
			FilePath        string   `json:"file_path"`
			Path            string   `json:"path"`
			PathCap         string   `json:"Path"`
			TargetFile      string   `json:"target_file"`
			TargetFileCamel string   `json:"TargetFile"`
			SearchPath      string   `json:"search_path"`
			SearchPathCamel string   `json:"SearchPath"`
			Directory       string   `json:"directory"`
			DirectoryCamel  string   `json:"Directory"`
			SearchDirectory string   `json:"search_directory"`
			SearchDirCamel  string   `json:"SearchDirectory"`
			Command         string   `json:"command"`
			CommandLine     string   `json:"command_line"`
			CommandLineCap  string   `json:"CommandLine"`
			Paths           []string `json:"paths"`
		} `json:"tool_input"`
		ToolCall struct {
			Name string `json:"name"`
			Args struct {
				FilePath        string   `json:"file_path"`
				Path            string   `json:"path"`
				PathCap         string   `json:"Path"`
				TargetFile      string   `json:"target_file"`
				TargetFileCamel string   `json:"TargetFile"`
				SearchPath      string   `json:"search_path"`
				SearchPathCamel string   `json:"SearchPath"`
				Directory       string   `json:"directory"`
				DirectoryCamel  string   `json:"Directory"`
				SearchDirectory string   `json:"search_directory"`
				SearchDirCamel  string   `json:"SearchDirectory"`
				Command         string   `json:"command"`
				CommandLine     string   `json:"command_line"`
				CommandLineCap  string   `json:"CommandLine"`
				Paths           []string `json:"paths"`
			} `json:"args"`
		} `json:"toolCall"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return hooks.HookInput{}, fmt.Errorf("parse hook stdin JSON: %w", err)
	}

	out := hooks.HookInput{
		Client:    payload.Client,
		SessionID: firstNonEmpty(payload.SessionID, payload.ConversationID),
		Cwd:       payload.Cwd,
		VaultPath: payload.VaultPath,
		ToolName:  firstNonEmpty(payload.ToolName, payload.ToolCall.Name),
		FilePath: firstNonEmpty(
			payload.FilePath,
			payload.File,
			payload.Path,
			payload.TargetFile,
			payload.TargetFileCamel,
			payload.SearchPath,
			payload.SearchPathCamel,
			payload.Directory,
			payload.DirectoryCamel,
			payload.SearchDirectory,
			payload.SearchDirCamel,
			payload.ToolInput.FilePath,
			payload.ToolInput.Path,
			payload.ToolInput.PathCap,
			payload.ToolInput.TargetFile,
			payload.ToolInput.TargetFileCamel,
			payload.ToolInput.SearchPath,
			payload.ToolInput.SearchPathCamel,
			payload.ToolInput.Directory,
			payload.ToolInput.DirectoryCamel,
			payload.ToolInput.SearchDirectory,
			payload.ToolInput.SearchDirCamel,
			payload.ToolCall.Args.FilePath,
			payload.ToolCall.Args.Path,
			payload.ToolCall.Args.PathCap,
			payload.ToolCall.Args.TargetFile,
			payload.ToolCall.Args.TargetFileCamel,
			payload.ToolCall.Args.SearchPath,
			payload.ToolCall.Args.SearchPathCamel,
			payload.ToolCall.Args.Directory,
			payload.ToolCall.Args.DirectoryCamel,
			payload.ToolCall.Args.SearchDirectory,
			payload.ToolCall.Args.SearchDirCamel,
		),
		Command: firstNonEmpty(
			payload.Command,
			payload.CommandLine,
			payload.CommandLineCap,
			payload.ToolInput.Command,
			payload.ToolInput.CommandLine,
			payload.ToolInput.CommandLineCap,
			payload.ToolCall.Args.Command,
			payload.ToolCall.Args.CommandLine,
			payload.ToolCall.Args.CommandLineCap,
		),
		Paths: payload.Paths,
	}
	if len(out.Paths) == 0 && len(payload.ToolInput.Paths) > 0 {
		out.Paths = payload.ToolInput.Paths
	}
	if len(out.Paths) == 0 && len(payload.ToolCall.Args.Paths) > 0 {
		out.Paths = payload.ToolCall.Args.Paths
	}
	return out, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func printPlanResult(w io.Writer, res clients.PlanResult, mode string) {
	_, _ = fmt.Fprintf(w, "Client: %s (status=%s, applied=%t)\n", res.Client, res.Status, res.Applied)
	for _, act := range res.Actions {
		if act.Reason != "" {
			_, _ = fmt.Fprintf(w, "  [%s] %s (%s: %s)\n", act.Op, act.Path, act.Status, act.Reason)
		} else {
			_, _ = fmt.Fprintf(w, "  [%s] %s (%s)\n", act.Op, act.Path, act.Status)
		}
	}
	for _, bak := range res.Backups {
		_, _ = fmt.Fprintf(w, "  backup: %s\n", bak)
	}
	for _, note := range res.Notes {
		_, _ = fmt.Fprintf(w, "  note: %s\n", note)
	}
	if mode != "status" && !res.Applied && res.Status == "preview" {
		_, _ = fmt.Fprintln(w, "Dry-run only. Re-run with --apply to write changes.")
	}
}
