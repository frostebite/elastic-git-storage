package repo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sinbad/lfs-folderstore/pointer"
)

// ValidationResult is one status message surfaced by Validate.
type ValidationResult struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// Status is the machine-readable report produced by Validate, also consumed
// by the Unity Editor window (fields match its JsonUtility DTO).
type Status struct {
	Repo                       string             `json:"repo"`
	Enabled                    bool               `json:"enabled"`
	FilterConfigured           bool               `json:"filterConfigured"`
	HookInstalled              bool               `json:"hookInstalled"`
	StoreConfigured            bool               `json:"storeConfigured"`
	TrackedLfsFiles            int                `json:"trackedLfsFiles"`
	EnvelopeIndexBlobs         int                `json:"envelopeIndexBlobs"`
	StandardIndexBlobs         int                `json:"standardIndexBlobs"`
	HydratedWorktreeFiles      int                `json:"hydratedWorktreeFiles"`
	UnhydratedWorktreePointers int                `json:"unhydratedWorktreePointers"`
	MissingWorktreeFiles       int                `json:"missingWorktreeFiles"`
	Results                    []ValidationResult `json:"results"`
}

func (s *Status) add(status, format string, args ...interface{}) {
	s.Results = append(s.Results, ValidationResult{Status: status, Message: fmt.Sprintf(format, args...)})
}

// JSON marshals the status report for the Editor window and CLI --json.
func (s Status) JSON() (string, error) {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Validate inspects the repository's envelope configuration, hook, indexed
// pointer formats, and worktree hydration state.
func Validate(repoPath string) (Status, error) {
	var st Status
	st.Results = []ValidationResult{}
	repoRoot, err := ResolveRepoRoot(repoPath)
	if err != nil {
		st.add("FAIL", "%v", err)
		return st, nil
	}
	st.Repo = repoRoot

	filterProcess := configGetValue(repoRoot, "filter.lfs.process", false)
	filterClean := configGetValue(repoRoot, "filter.lfs.clean", false)
	filterSmudge := configGetValue(repoRoot, "filter.lfs.smudge", false)
	filterRequired := strings.ToLower(configGetValue(repoRoot, "filter.lfs.required", false))
	filterOK := strings.Contains(filterProcess, "filter-process") &&
		strings.Contains(filterClean, "filter-clean") &&
		strings.Contains(filterSmudge, "filter-smudge") &&
		(filterRequired == "true" || filterRequired == "yes" || filterRequired == "on" || filterRequired == "1")
	st.FilterConfigured = filterOK
	if filterOK {
		st.add("PASS", "filter.lfs process/clean/smudge driver configured")
	} else {
		st.add("FAIL", "filter.lfs process/clean/smudge driver not fully configured (process=%q clean=%q smudge=%q required=%q)",
			filterProcess, filterClean, filterSmudge, filterRequired)
	}

	marker := configGetValue(repoRoot, MarkerConfigKey, false)
	if marker == MarkerConfigValue {
		st.add("PASS", "platform pointer envelope marker set")
	} else {
		st.add("FAIL", "platform pointer envelope is not enabled (run: elastic-git-storage enable --repo <path>)")
	}

	hooksPath, hookErr := hooksDir(repoRoot)
	hookInstalled := false
	if hookErr == nil {
		if data, err := os.ReadFile(filepath.Join(hooksPath, "pre-push")); err == nil &&
			bytes.Contains(data, []byte(HookMarker)) {
			hookInstalled = true
		}
	}
	st.HookInstalled = hookInstalled
	if hookInstalled {
		st.add("PASS", "envelope-aware pre-push hook installed")
	} else {
		st.add("FAIL", "envelope-aware pre-push hook not installed")
	}

	if cfg, err := ResolveStore(repoRoot, "", "", false); err == nil {
		st.StoreConfigured = true
		st.add("PASS", "platform store configured (pull=%s)", cfg.PullDir)
	} else {
		st.add("FAIL", "platform store not configured: %v", err)
	}

	st.Enabled = marker == MarkerConfigValue && filterOK

	files, err := ListTrackedLfsFiles(repoRoot)
	if err != nil {
		st.add("FAIL", "enumerate tracked LFS files: %v", err)
		return st, nil
	}
	st.TrackedLfsFiles = len(files)

	if len(files) == 0 {
		st.add("PASS", "no LFS-tracked files in this repository")
		return st, nil
	}

	// Index blob classification.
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
		st.add("FAIL", "inspect index blobs: %v", err)
	} else {
		var small []string
		for _, oid := range oids {
			if bi, ok := info[oid]; ok && bi.Type == "blob" && bi.Size <= pointer.MaxSize {
				small = append(small, oid)
			}
		}
		blobs, err := BatchReadBlobs(repoRoot, small)
		if err != nil {
			st.add("FAIL", "read index blobs: %v", err)
		} else {
			for _, f := range files {
				data, ok := blobs[f.IndexOid]
				if !ok {
					continue
				}
				p, err := pointer.Parse(data)
				if err != nil {
					continue
				}
				switch p.Format {
				case pointer.FormatEnvelope:
					st.EnvelopeIndexBlobs++
				case pointer.FormatStandard:
					st.StandardIndexBlobs++
				}
			}
		}
	}
	switch {
	case st.StandardIndexBlobs > 0:
		st.add("FAIL", "%d standard Git LFS pointer blobs remain in the index (run: elastic-git-storage enable --repo <path>)", st.StandardIndexBlobs)
	case st.EnvelopeIndexBlobs > 0:
		st.add("PASS", "%d tracked LFS index blob(s) use the platform pointer envelope", st.EnvelopeIndexBlobs)
	default:
		st.add("WARN", "no pointer blobs found among tracked LFS files")
	}

	// Worktree hydration classification.
	for _, f := range files {
		full := filepath.Join(repoRoot, filepath.FromSlash(f.Path))
		fi, err := os.Lstat(full)
		if err != nil {
			if os.IsNotExist(err) {
				st.MissingWorktreeFiles++
				continue
			}
			continue
		}
		if !fi.Mode().IsRegular() || fi.Size() > pointer.MaxSize {
			st.HydratedWorktreeFiles++
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		if pointer.IsPointer(data) {
			st.UnhydratedWorktreePointers++
		} else {
			st.HydratedWorktreeFiles++
		}
	}
	if st.MissingWorktreeFiles > 0 {
		st.add("WARN", "%d tracked LFS file(s) are missing from the working tree (run: elastic-git-storage hydrate --repo <path>)", st.MissingWorktreeFiles)
	}
	if st.UnhydratedWorktreePointers > 0 {
		st.add("WARN", "%d tracked LFS file(s) are still pointers in the working tree (run: elastic-git-storage hydrate --repo <path>)", st.UnhydratedWorktreePointers)
	} else if st.MissingWorktreeFiles == 0 {
		st.add("PASS", "%d tracked LFS file(s) are materialized in the working tree", st.HydratedWorktreeFiles)
	}
	return st, nil
}
