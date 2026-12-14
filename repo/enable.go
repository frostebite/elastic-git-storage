package repo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sinbad/lfs-folderstore/pointer"
)

const (
	// MarkerConfigKey records that the platform pointer envelope is enabled.
	MarkerConfigKey = "elasticgitstorage.pointerformat"
	// MarkerConfigValue is the marker value written by enable.
	MarkerConfigValue = "envelope"
	// BinaryConfigKey records the binary path used by the filter and hook.
	BinaryConfigKey = "elasticgitstorage.binary"
	// BackupConfigKey records the chained pre-push hook path.
	BackupConfigKey = "elasticgitstorage.prepushbackup"
	// HookMarker identifies the hook installed by this tool.
	HookMarker = "elastic-git-storage pre-push hook v1"
	// ConvertCommitMessage is the commit message for index conversion.
	ConvertCommitMessage = "chore(lfs): convert tracked LFS pointers to platform envelope format"
)

// EnableOptions configures the one-command per-repo enable operation.
type EnableOptions struct {
	RepoPath    string
	BinaryPath  string
	BaseDir     string
	PushDir     string
	Compression string
	WriteAll    bool
	WriteAllSet bool
	DryRun      bool
	NoConvert   bool
}

// EnableResult reports what Enable changed (or, with DryRun, what it would
// change).
type EnableResult struct {
	RepoRoot         string   `json:"repoRoot"`
	BinaryPath       string   `json:"binaryPath"`
	FilterConfigured bool     `json:"filterConfigured"`
	HookInstalled    bool     `json:"hookInstalled"`
	HookBackup       string   `json:"hookBackup,omitempty"`
	Converted        int      `json:"converted"`
	AlreadyEnvelope  int      `json:"alreadyEnvelope"`
	Skipped          int      `json:"skipped"`
	Commit           string   `json:"commit,omitempty"`
	Files            []string `json:"files,omitempty"`
	DryRun           bool     `json:"dryRun,omitempty"`
	NoConvert        bool     `json:"noConvert,omitempty"`
	ConfigChanged    bool     `json:"configChanged"`
	HookChanged      bool     `json:"hookChanged"`
	Changed          bool     `json:"changed"`
}

// JSON marshals the enable result for --json.
func (r EnableResult) JSON() (string, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Enable configures a repository (main repo or submodule) for platform-native
// pointer envelopes: filter driver wiring, a chained envelope-aware pre-push
// hook, and an index-only conversion commit for existing tracked pointer blobs.
func Enable(opts EnableOptions) (EnableResult, error) {
	var res EnableResult
	repoRoot, err := ResolveRepoRoot(opts.RepoPath)
	if err != nil {
		return res, err
	}
	res.RepoRoot = repoRoot
	res.DryRun = opts.DryRun
	res.NoConvert = opts.NoConvert

	binaryPath := strings.TrimSpace(opts.BinaryPath)
	if binaryPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return res, fmt.Errorf("resolve executable path: %w", err)
		}
		binaryPath = exe
	}
	if abs, err := filepath.Abs(binaryPath); err == nil {
		binaryPath = abs
	}
	if stat, err := os.Stat(binaryPath); err != nil || stat.IsDir() {
		return res, fmt.Errorf("elastic-git-storage binary not found at %q", binaryPath)
	}
	res.BinaryPath = binaryPath

	keyList := []string{
		"filter.lfs.process",
		"filter.lfs.clean",
		"filter.lfs.smudge",
		"filter.lfs.required",
		MarkerConfigKey,
		BinaryConfigKey,
		BackupConfigKey,
	}
	if strings.TrimSpace(opts.BaseDir) != "" {
		keyList = append(keyList,
			"lfs.standalonetransferagent",
			"lfs.customtransfer.elastic-git-storage.path",
			"lfs.customtransfer.elastic-git-storage.args",
			"lfs.repositoryformatversion",
			"lfs.allowincompletepush",
			"lfs.url",
			"lfs.endpoint",
			"lfs.folderstore.writeall",
		)
	}
	configSnap, err := snapshotLocalConfig(repoRoot, keyList...)
	if err != nil {
		return res, err
	}

	hooksPath, err := hooksDir(repoRoot)
	if err != nil {
		return res, err
	}
	hookPath := filepath.Join(hooksPath, "pre-push")
	hookSnap, err := snapshotHook(hookPath)
	if err != nil {
		return res, err
	}

	// Decide how the existing pre-push hook will be preserved before writing
	// config, so dry-run can report the same plan without touching files.
	backupPath := ""
	renameExistingHook := false
	existingHookHasMarker := hookSnap.exists && bytes.Contains(hookSnap.content, []byte(HookMarker))
	if hookSnap.exists && !existingHookHasMarker {
		backupPath, err = nextHookBackupPath(hookPath)
		if err != nil {
			return res, err
		}
		renameExistingHook = true
	} else if existingHookHasMarker {
		candidate := configGetValue(repoRoot, BackupConfigKey, true)
		if candidate != "" {
			if _, err := os.Stat(candidate); err == nil {
				backupPath = candidate
			}
		}
	}

	// Build the desired local git configuration in the same order the
	// original enable implementation wrote it.
	type configEntry struct {
		key   string
		value string
	}
	q := shellQuote(binaryPath)
	desired := []configEntry{
		{"filter.lfs.process", q + " filter-process"},
		{"filter.lfs.clean", q + " filter-clean -- %f"},
		{"filter.lfs.smudge", q + " filter-smudge -- %f"},
		{"filter.lfs.required", "true"},
		{MarkerConfigKey, MarkerConfigValue},
		{BinaryConfigKey, binaryPath},
	}
	// Optional transfer agent configuration. Preserve existing transfer
	// settings when the caller did not provide a store directory.
	if strings.TrimSpace(opts.BaseDir) != "" {
		baseVal := strings.TrimSpace(opts.BaseDir)
		compression := strings.TrimSpace(opts.Compression)
		if compression != "" && compression != "none" {
			baseVal = "--compression=" + compression + " " + baseVal
		}
		args := "-d " + quoteGitLfsArg(baseVal)
		if strings.TrimSpace(opts.PushDir) != "" {
			args += " -p " + quoteGitLfsArg(strings.TrimSpace(opts.PushDir))
		}
		desired = append(desired,
			configEntry{"lfs.standalonetransferagent", "elastic-git-storage"},
			configEntry{"lfs.customtransfer.elastic-git-storage.path", binaryPath},
			configEntry{"lfs.customtransfer.elastic-git-storage.args", args},
			configEntry{"lfs.repositoryformatversion", "0"},
			configEntry{"lfs.allowincompletepush", "false"},
			configEntry{"lfs.url", "invalid://localhost:0"},
			configEntry{"lfs.endpoint", "invalid://localhost:0"},
		)
		if opts.WriteAll || opts.WriteAllSet {
			desired = append(desired, configEntry{"lfs.folderstore.writeall", strconv.FormatBool(opts.WriteAll)})
		}
	}

	configChanged := false
	for _, e := range desired {
		cur, ok, err := configGet(repoRoot, e.key, true)
		if err != nil {
			return res, err
		}
		if !ok || cur != e.value {
			configChanged = true
		}
	}
	if cur, ok, err := configGet(repoRoot, BackupConfigKey, true); err != nil {
		return res, err
	} else if backupPath != "" {
		if !ok || cur != backupPath {
			configChanged = true
		}
	} else if ok {
		configChanged = true
	}

	hookContent := renderPrePushHook(binaryPath, backupPath)
	hookChanged := renameExistingHook || !hookSnap.exists || string(hookSnap.content) != hookContent

	res.FilterConfigured = true
	res.HookInstalled = true
	res.HookBackup = backupPath
	res.ConfigChanged = configChanged
	res.HookChanged = hookChanged

	// Dry-run reports the plan and performs no writes or commits.
	if opts.DryRun {
		if !opts.NoConvert {
			plan, err := PlanIndexConversion(repoRoot)
			if err != nil {
				return res, err
			}
			res.Converted = plan.Converted
			res.AlreadyEnvelope = plan.AlreadyEnvelope
			res.Skipped = plan.Skipped
			res.Files = plan.Files
		}
		res.Changed = configChanged || hookChanged || res.Converted > 0
		return res, nil
	}

	backupCreated := ""
	rollbackConfig := func() {
		_ = restoreLocalConfig(repoRoot, configSnap)
	}
	rollbackHook := func() {
		_ = restoreHook(hookPath, hookSnap)
		if backupCreated != "" {
			_ = os.Remove(backupCreated)
		}
	}
	rollbackAll := func() {
		rollbackHook()
		rollbackConfig()
	}

	// Configure git filter driver and marker.
	for _, e := range desired {
		if err := configSetLocal(repoRoot, e.key, e.value); err != nil {
			rollbackAll()
			return res, err
		}
	}

	// Install/refresh the chained pre-push hook.
	if renameExistingHook {
		if err := os.Rename(hookPath, backupPath); err != nil {
			rollbackAll()
			return res, fmt.Errorf("move existing pre-push hook to %q: %w", backupPath, err)
		}
		backupCreated = backupPath
		if err := os.Chmod(backupPath, hookSnap.mode); err != nil {
			// Preserve original error context but continue: hooks on some
			// filesystems do not support chmod.
			_ = err
		}
	}
	if backupPath != "" {
		if err := configSetLocal(repoRoot, BackupConfigKey, backupPath); err != nil {
			rollbackAll()
			return res, err
		}
	} else {
		_ = configUnsetLocal(repoRoot, BackupConfigKey)
	}

	if hookChanged {
		if err := os.MkdirAll(hooksPath, 0755); err != nil {
			rollbackAll()
			return res, err
		}
		if err := os.WriteFile(hookPath, []byte(hookContent), 0755); err != nil {
			rollbackAll()
			return res, fmt.Errorf("write pre-push hook: %w", err)
		}
		if err := os.Chmod(hookPath, 0755); err != nil {
			_ = err
		}
	}

	// Convert existing tracked pointer blobs in the index unless the caller
	// explicitly requested configuration-only mode.
	if !opts.NoConvert {
		conv, err := ConvertIndexPointers(repoRoot)
		if err != nil {
			rollbackAll()
			return res, err
		}
		res.Converted = conv.Converted
		res.AlreadyEnvelope = conv.AlreadyEnvelope
		res.Skipped = conv.Skipped
		res.Commit = conv.Commit
		res.Files = conv.Files
	}
	res.Changed = configChanged || hookChanged || res.Converted > 0
	return res, nil
}

func quoteGitLfsArg(s string) string {
	// Match the existing git-lfs custom transfer args convention: double
	// quotes around values. On Windows use forward slashes so args parsing
	// never treats backslashes as escapes.
	if runtimeIsWindows() {
		s = strings.ReplaceAll(s, "\\", "/")
	}
	s = strings.ReplaceAll(s, "\"", "\\\"")
	return "\"" + s + "\""
}

// ConvertResult reports the index pointer conversion outcome.
type ConvertResult struct {
	Converted       int
	AlreadyEnvelope int
	Skipped         int
	Commit          string
	Files           []string
}

type pointerConversion struct {
	file    TrackedLfsFile
	newOid  string
	newData []byte
}

// scanPointerConversions classifies tracked LFS index blobs and prepares the
// list of standard pointer blobs that would be converted to envelopes.
func scanPointerConversions(repoRoot string) (ConvertResult, []pointerConversion, error) {
	var res ConvertResult
	files, err := ListTrackedLfsFiles(repoRoot)
	if err != nil {
		return res, nil, err
	}
	if len(files) == 0 {
		return res, nil, nil
	}

	// Batch-check and read candidate blobs.
	oidSet := map[string]bool{}
	var oids []string
	for _, f := range files {
		if !oidSet[f.IndexOid] {
			oidSet[f.IndexOid] = true
			oids = append(oids, f.IndexOid)
		}
	}
	info, err := BatchCheckObjects(repoRoot, oids)
	if err != nil {
		return res, nil, err
	}
	var smallOids []string
	for _, oid := range oids {
		bi, ok := info[oid]
		if !ok || bi.Type != "blob" || bi.Size > pointer.MaxSize {
			continue
		}
		smallOids = append(smallOids, oid)
	}
	blobs, err := BatchReadBlobs(repoRoot, smallOids)
	if err != nil {
		return res, nil, err
	}

	var conversions []pointerConversion
	for _, f := range files {
		data, ok := blobs[f.IndexOid]
		if !ok {
			res.Skipped++
			continue
		}
		p, err := pointer.Parse(data)
		if err != nil {
			res.Skipped++
			continue
		}
		switch p.Format {
		case pointer.FormatEnvelope:
			res.AlreadyEnvelope++
		case pointer.FormatStandard:
			newData, changed, err := pointer.ToEnvelope(data)
			if err != nil || !changed {
				return res, nil, fmt.Errorf("convert pointer for %q: %w", f.Path, err)
			}
			conversions = append(conversions, pointerConversion{file: f, newData: newData})
		default:
			res.Skipped++
		}
	}
	if len(conversions) == 0 {
		return res, nil, nil
	}

	// Safety: conversion commits the entire index, so refuse if anything else
	// is already staged or there are unresolved entries.
	staged, errBuf, err := gitOutput(repoRoot, nil, "diff", "--cached", "--name-only", "-z")
	if err != nil {
		return res, nil, fmt.Errorf("check staged changes: %w: %s", err, strings.TrimSpace(string(errBuf)))
	}
	if len(staged) > 0 {
		return res, nil, fmt.Errorf("refusing to convert LFS pointers: the index already has staged changes; commit or unstage them first")
	}
	unmerged, errBuf, err := gitOutput(repoRoot, nil, "ls-files", "-u", "-z")
	if err != nil {
		return res, nil, fmt.Errorf("check unmerged entries: %w: %s", err, strings.TrimSpace(string(errBuf)))
	}
	if len(unmerged) > 0 {
		return res, nil, fmt.Errorf("refusing to convert LFS pointers: index has unmerged entries")
	}

	for _, c := range conversions {
		res.Files = append(res.Files, c.file.Path)
	}
	res.Converted = len(conversions)
	return res, conversions, nil
}

// PlanIndexConversion reports what ConvertIndexPointers would do without
// modifying the index or creating a commit.
func PlanIndexConversion(repoRoot string) (ConvertResult, error) {
	res, _, err := scanPointerConversions(repoRoot)
	return res, err
}

// ConvertIndexPointers rewrites standard LFS pointer blobs tracked in the
// index to platform envelopes and commits the converted index entries as one
// commit. The working tree is not touched. It is idempotent: if no standard
// pointer blobs are present, no commit is created.
func ConvertIndexPointers(repoRoot string) (ConvertResult, error) {
	res, conversions, err := scanPointerConversions(repoRoot)
	if err != nil {
		return res, err
	}
	if len(conversions) == 0 {
		res.Converted = 0
		return res, nil
	}

	// Hash converted blobs into the object database.
	for i := range conversions {
		out, errBuf, err := gitOutput(repoRoot, bytes.NewReader(conversions[i].newData), "hash-object", "-w", "--stdin", "--no-filters")
		if err != nil {
			return res, fmt.Errorf("hash-object for %q: %w: %s", conversions[i].file.Path, err, strings.TrimSpace(string(errBuf)))
		}
		conversions[i].newOid = strings.TrimSpace(string(out))
		if !isGitObjectId(conversions[i].newOid) {
			return res, fmt.Errorf("unexpected hash-object output for %q: %q", conversions[i].file.Path, conversions[i].newOid)
		}
	}

	var updateBuf, restoreBuf bytes.Buffer
	for _, c := range conversions {
		fmt.Fprintf(&updateBuf, "%s %s\t%s\x00", c.file.Mode, c.newOid, c.file.Path)
		fmt.Fprintf(&restoreBuf, "%s %s\t%s\x00", c.file.Mode, c.file.IndexOid, c.file.Path)
	}
	if err := updateIndexInfo(repoRoot, updateBuf.Bytes()); err != nil {
		_ = updateIndexInfo(repoRoot, restoreBuf.Bytes())
		return res, fmt.Errorf("update index with envelope blobs: %w", err)
	}

	out, errBuf, err := gitOutput(repoRoot, nil, "commit", "-m", ConvertCommitMessage)
	if err != nil {
		_ = updateIndexInfo(repoRoot, restoreBuf.Bytes())
		return res, fmt.Errorf("commit pointer conversion (index restored): %w: %s %s", err, strings.TrimSpace(string(out)), strings.TrimSpace(string(errBuf)))
	}
	commit, err := gitOutputString(repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return res, err
	}
	res.Commit = commit
	return res, nil
}

func isGitObjectId(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func updateIndexInfo(repoRoot string, payload []byte) error {
	var errBuf bytes.Buffer
	cmd := newGitCmd(repoRoot, "update-index", "-z", "--index-info")
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stdout = ioDiscard{}
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(errBuf.String()))
	}
	return nil
}

type hookSnapshot struct {
	exists  bool
	content []byte
	mode    os.FileMode
}

func snapshotHook(path string) (hookSnapshot, error) {
	stat, err := os.Stat(path)
	if os.IsNotExist(err) {
		return hookSnapshot{exists: false, mode: 0755}, nil
	}
	if err != nil {
		return hookSnapshot{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return hookSnapshot{}, err
	}
	return hookSnapshot{exists: true, content: data, mode: stat.Mode()}, nil
}

func restoreHook(path string, snap hookSnapshot) error {
	if !snap.exists {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.WriteFile(path, snap.content, snap.mode); err != nil {
		return err
	}
	return os.Chmod(path, snap.mode)
}

func nextHookBackupPath(hookPath string) (string, error) {
	base := hookPath + ".pre-elastic-git-storage"
	for i := 0; i < 100; i++ {
		candidate := base
		if i > 0 {
			candidate = fmt.Sprintf("%s.%d", base, i)
		}
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("unable to choose a backup path for existing pre-push hook")
}

func renderPrePushHook(binaryPath, backupPath string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("# " + HookMarker + "\n")
	b.WriteString("set -u\n")
	b.WriteString("repo_root=$(git rev-parse --show-toplevel) || exit 1\n")
	b.WriteString("git_common_dir=$(git rev-parse --git-common-dir) || exit 1\n")
	b.WriteString("case \"$git_common_dir\" in\n")
	b.WriteString("  /*|[A-Za-z]:*) ;;\n")
	b.WriteString("  *) git_common_dir=\"$repo_root/$git_common_dir\" ;;\n")
	b.WriteString("esac\n")
	b.WriteString("tmp=\"$git_common_dir/elastic-git-storage-prepush-$$.tmp\"\n")
	b.WriteString("cleanup() { rm -f \"$tmp\"; }\n")
	b.WriteString("trap cleanup EXIT HUP INT TERM\n")
	b.WriteString("cat > \"$tmp\" || exit 1\n")
	b.WriteString(shellQuote(binaryPath) + " pre-push --repo \"$repo_root\" < \"$tmp\"\n")
	b.WriteString("rc=$?\n")
	b.WriteString("if [ \"$rc\" -ne 0 ]; then\n")
	b.WriteString("  echo \"elastic-git-storage: envelope LFS object upload failed (exit $rc)\" >&2\n")
	b.WriteString("  exit \"$rc\"\n")
	b.WriteString("fi\n")
	if backupPath != "" {
		quoted := shellQuote(backupPath)
		b.WriteString("if [ -x " + quoted + " ]; then\n")
		b.WriteString("  " + quoted + " \"$@\" < \"$tmp\"\n")
		b.WriteString("  exit $?\n")
		b.WriteString("elif [ -f " + quoted + " ]; then\n")
		b.WriteString("  sh " + quoted + " \"$@\" < \"$tmp\"\n")
		b.WriteString("  exit $?\n")
		b.WriteString("fi\n")
	}
	b.WriteString("exit 0\n")
	return b.String()
}

// ioDiscard avoids importing io solely for a discard writer.
type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }
