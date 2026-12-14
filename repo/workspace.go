package repo

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WorkspaceEnableResult is the JSON/text report produced by WorkspaceEnable.
type WorkspaceEnableResult struct {
	RepoRoot  string                 `json:"repoRoot"`
	DryRun    bool                   `json:"dryRun"`
	NoConvert bool                   `json:"noConvert,omitempty"`
	Summary   WorkspaceEnableSummary `json:"summary"`
	Repos     []WorkspaceRepoResult  `json:"repos"`
}

// WorkspaceEnableSummary counts per-repo outcomes.
type WorkspaceEnableSummary struct {
	Total     int `json:"total"`
	Enabled   int `json:"enabled"`
	Planned   int `json:"planned"`
	Unchanged int `json:"unchanged"`
	Skipped   int `json:"skipped"`
	Failed    int `json:"failed"`
}

// WorkspaceRepoResult reports the outcome for one repository in the workspace.
type WorkspaceRepoResult struct {
	Path     string        `json:"path"`
	RepoRoot string        `json:"repoRoot,omitempty"`
	State    string        `json:"state"` // enabled, planned, unchanged, skipped, failed
	Reason   string        `json:"reason,omitempty"`
	Result   *EnableResult `json:"result,omitempty"`
	Error    string        `json:"error,omitempty"`
}

// JSON marshals the workspace report for --json.
func (w WorkspaceEnableResult) JSON() (string, error) {
	b, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type workspaceRepoEntry struct {
	path       string
	absPath    string
	skipReason string
}

func discoverWorkspaceRepos(workspaceRoot string) ([]workspaceRepoEntry, error) {
	entries := []workspaceRepoEntry{{
		path:    ".",
		absPath: workspaceRoot,
	}}

	out, errBuf, err := gitOutput(workspaceRoot, nil, "submodule", "status", "--recursive")
	if err != nil {
		return nil, fmt.Errorf("git submodule status --recursive: %w: %s", err, strings.TrimSpace(string(errBuf)))
	}
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		statusChar, relPath, ok := parseSubmoduleStatusLine(line)
		if !ok {
			continue
		}
		absPath := filepath.Join(workspaceRoot, filepath.FromSlash(relPath))
		skipReason := ""
		switch {
		case statusChar == '-':
			skipReason = "uninitialized submodule"
		default:
			if stat, err := os.Stat(absPath); err != nil || !stat.IsDir() {
				skipReason = "missing submodule directory"
			} else if _, err := os.Stat(filepath.Join(absPath, ".git")); err != nil {
				skipReason = "empty gitlink (not initialized)"
			}
		}
		entries = append(entries, workspaceRepoEntry{
			path:       relPath,
			absPath:    absPath,
			skipReason: skipReason,
		})
	}
	return entries, nil
}

// parseSubmoduleStatusLine parses one line of `git submodule status --recursive`.
// Lines have the form "<status><sha> <path>[ (<describe>)]" where status is
// one of space, '+', '-', or 'U'.
func parseSubmoduleStatusLine(line string) (byte, string, bool) {
	if len(line) < 42 {
		return 0, "", false
	}
	status := line[0]
	switch status {
	case ' ', '+', '-', 'U':
	default:
		return 0, "", false
	}
	rest := strings.TrimSpace(line[1:])
	space := strings.IndexByte(rest, ' ')
	if space <= 0 {
		return 0, "", false
	}
	sha := rest[:space]
	if !isGitObjectId(sha) {
		return 0, "", false
	}
	pathPart := strings.TrimSpace(rest[space+1:])
	if idx := strings.LastIndex(pathPart, " ("); idx > 0 && strings.HasSuffix(pathPart, ")") {
		pathPart = strings.TrimSpace(pathPart[:idx])
	}
	if pathPart == "" {
		return 0, "", false
	}
	return status, filepath.ToSlash(pathPart), true
}

// WorkspaceEnable enables platform pointer envelopes for the main repository
// and every initialized submodule in the workspace rooted at opts.RepoPath.
// Uninitialized or empty gitlinks are reported as skipped. Per-repository
// failures do not abort the remaining repositories; the result reports each
// outcome independently.
func WorkspaceEnable(opts EnableOptions) (WorkspaceEnableResult, error) {
	res := WorkspaceEnableResult{
		DryRun:    opts.DryRun,
		NoConvert: opts.NoConvert,
		Repos:     []WorkspaceRepoResult{},
	}
	workspaceRoot, err := ResolveRepoRoot(opts.RepoPath)
	if err != nil {
		return res, err
	}
	res.RepoRoot = workspaceRoot

	entries, err := discoverWorkspaceRepos(workspaceRoot)
	if err != nil {
		return res, err
	}
	for _, entry := range entries {
		item := WorkspaceRepoResult{Path: entry.path}
		if entry.skipReason != "" {
			item.State = "skipped"
			item.Reason = entry.skipReason
			res.Summary.Skipped++
			res.Summary.Total++
			res.Repos = append(res.Repos, item)
			continue
		}
		repoOpts := opts
		repoOpts.RepoPath = entry.absPath
		repoRes, err := Enable(repoOpts)
		res.Summary.Total++
		if err != nil {
			item.State = "failed"
			item.Error = err.Error()
			res.Summary.Failed++
			res.Repos = append(res.Repos, item)
			continue
		}
		item.RepoRoot = repoRes.RepoRoot
		item.Result = &repoRes
		switch {
		case opts.DryRun && repoRes.Changed:
			item.State = "planned"
			res.Summary.Planned++
		case opts.DryRun:
			item.State = "unchanged"
			res.Summary.Unchanged++
		case repoRes.Changed:
			item.State = "enabled"
			res.Summary.Enabled++
		default:
			item.State = "unchanged"
			res.Summary.Unchanged++
		}
		res.Repos = append(res.Repos, item)
	}
	return res, nil
}
