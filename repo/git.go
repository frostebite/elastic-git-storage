package repo

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/sinbad/lfs-folderstore/util"
)

func newGitCmd(repoDir string, args ...string) *exec.Cmd {
	cmd := util.NewCmd("git", args...)
	if repoDir != "" {
		cmd.Dir = repoDir
	}
	return cmd
}

func runGit(repoDir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
	cmd := newGitCmd(repoDir, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func gitOutput(repoDir string, stdin io.Reader, args ...string) ([]byte, []byte, error) {
	var out, errBuf bytes.Buffer
	cmd := newGitCmd(repoDir, args...)
	cmd.Stdin = stdin
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return out.Bytes(), errBuf.Bytes(), err
}

func gitOutputString(repoDir string, args ...string) (string, error) {
	out, errBuf, err := gitOutput(repoDir, nil, args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(errBuf)))
	}
	return strings.TrimSpace(string(out)), nil
}

// ResolveRepoRoot resolves path (default ".") to the top-level working tree
// directory of a git repository.
func ResolveRepoRoot(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		path = "."
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if stat, err := os.Stat(abs); err != nil {
		return "", fmt.Errorf("repo path %q: %w", abs, err)
	} else if !stat.IsDir() {
		abs = filepath.Dir(abs)
	}
	root, err := gitOutputString(abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not a git working tree at %q: %w", abs, err)
	}
	root = filepath.Clean(root)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return root, nil
}

// gitDir returns the repository's common git directory (shared by the main
// checkout and all linked worktrees). git-lfs stores its local object and temp
// data under <common-git-dir>/lfs, so resolving the worktree-specific
// --absolute-git-dir here breaks linked worktrees. `git rev-parse
// --git-common-dir` may return a relative path (for example `.git` in the main
// checkout) or an absolute path (commonly from a linked worktree), so resolve
// relative output against repoRoot before cleaning.
func gitDir(repoRoot string) (string, error) {
	out, err := gitOutputString(repoRoot, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return resolveGitDirPath(repoRoot, out), nil
}

func resolveGitDirPath(repoRoot, raw string) string {
	path := strings.TrimSpace(raw)
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(repoRoot, path)
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return filepath.Clean(path)
}

func gitPath(repoRoot, rel string) (string, error) {
	out, err := gitOutputString(repoRoot, "rev-parse", "--git-path", rel)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(repoRoot, out)
	}
	return filepath.Clean(out), nil
}

func hooksDir(repoRoot string) (string, error) {
	return gitPath(repoRoot, "hooks")
}

func configGet(repoRoot, key string, localOnly bool) (string, bool, error) {
	args := []string{"config"}
	if localOnly {
		args = append(args, "--local")
	}
	args = append(args, "--get", key)
	out, errBuf, err := gitOutput(repoRoot, nil, args...)
	if err != nil {
		// Exit status 1 means key not found; report others as errors.
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("git config --get %s: %w: %s", key, err, strings.TrimSpace(string(errBuf)))
	}
	return strings.TrimSpace(string(out)), true, nil
}

func configGetValue(repoRoot, key string, localOnly bool) string {
	v, _, err := configGet(repoRoot, key, localOnly)
	if err != nil {
		return ""
	}
	return v
}

func configGetBool(repoRoot, key string, localOnly bool) bool {
	v := strings.ToLower(strings.TrimSpace(configGetValue(repoRoot, key, localOnly)))
	return v == "true" || v == "yes" || v == "on" || v == "1"
}

func configSetLocal(repoRoot, key, value string) error {
	out, errBuf, err := gitOutput(repoRoot, nil, "config", "--local", key, value)
	_ = out
	if err != nil {
		return fmt.Errorf("git config --local %s: %w: %s", key, err, strings.TrimSpace(string(errBuf)))
	}
	return nil
}

func configUnsetLocal(repoRoot, key string) error {
	_, _, err := gitOutput(repoRoot, nil, "config", "--local", "--unset", key)
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 5 {
			return nil
		}
		// git config --unset exits 1 when the key is absent on some
		// versions; treat that as success too.
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return nil
		}
		return fmt.Errorf("git config --local --unset %s: %w", key, err)
	}
	return nil
}

type configRestore struct {
	key      string
	hadValue bool
	oldValue string
}

func snapshotLocalConfig(repoRoot string, keys ...string) ([]configRestore, error) {
	snaps := make([]configRestore, 0, len(keys))
	for _, key := range keys {
		v, ok, err := configGet(repoRoot, key, true)
		if err != nil {
			return nil, err
		}
		snaps = append(snaps, configRestore{key: key, hadValue: ok, oldValue: v})
	}
	return snaps, nil
}

func restoreLocalConfig(repoRoot string, snaps []configRestore) error {
	var firstErr error
	for _, s := range snaps {
		var err error
		if s.hadValue {
			err = configSetLocal(repoRoot, s.key, s.oldValue)
		} else {
			err = configUnsetLocal(repoRoot, s.key)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// shellQuote quotes a path or argument for a POSIX shell (Git for Windows
// runs filter commands and hooks through its bundled sh).
func runtimeIsWindows() bool {
	return runtime.GOOS == "windows"
}

func shellQuote(s string) string {
	if runtimeIsWindows() {
		s = strings.ReplaceAll(s, "\\", "/")
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func isZeroSHA(s string) bool {
	if s == "" {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '0' {
			return false
		}
	}
	return true
}
