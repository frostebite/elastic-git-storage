package repo

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinbad/lfs-folderstore/pointer"
)

func addUninitializedSubmoduleEntry(t *testing.T, r *testRepo, sha, name string) {
	t.Helper()
	gitmodules := filepath.Join(r.dir, ".gitmodules")
	existing, err := os.ReadFile(gitmodules)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if existing == nil {
		existing = []byte{}
	}
	entry := "[submodule \"" + name + "\"]\n\tpath = " + name + "\n\turl = ../" + name + "\n"
	if err := os.WriteFile(gitmodules, append(existing, []byte(entry)...), 0644); err != nil {
		t.Fatal(err)
	}
	r.git("update-index", "--add", "--cacheinfo", "160000,"+sha+","+name)
}

func findWorkspaceRepo(t *testing.T, wres WorkspaceEnableResult, path string) WorkspaceRepoResult {
	t.Helper()
	for _, entry := range wres.Repos {
		if entry.Path == path {
			return entry
		}
	}
	t.Fatalf("workspace result missing repo %q; got %+v", path, wres.Repos)
	return WorkspaceRepoResult{}
}

func TestWorkspaceEnableDryRunApplyAndIdempotence(t *testing.T) {
	requireGitLfs(t)
	t.Setenv("GIT_LFS_SKIP_SMUDGE", "1")

	parent := newTestRepo(t)
	parent.addCommitAttributes()
	rootContent := []byte("ROOT-CONTENT")
	_, rootStdPtr := makePointer(pointer.FormatStandard, rootContent)
	parent.addPointerToIndex("root.bin", rootStdPtr, rootContent)

	child := newTestRepo(t)
	child.addCommitAttributes()
	subContent := []byte("SUB-CONTENT")
	_, subStdPtr := makePointer(pointer.FormatStandard, subContent)
	child.addPointerToIndex("sub.bin", subStdPtr, subContent)
	childHead := child.git("rev-parse", "HEAD")

	parent.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", filepath.ToSlash(child.dir), "sub")
	addUninitializedSubmoduleEntry(t, parent, childHead, "uninit-sub")
	parent.git("add", ".gitmodules")
	parent.git("commit", "-qm", "add submodule and uninitialized entry")

	subDir := filepath.Join(parent.dir, "sub")
	parent.gitAt(subDir, "config", "user.email", "test@example.com")
	parent.gitAt(subDir, "config", "user.name", "Test")
	parent.gitAt(subDir, "config", "commit.gpgsign", "false")
	var err error
	if _, err = os.Stat(filepath.Join(subDir, ".git")); err != nil {
		t.Fatalf("submodule checkout not initialized: %v", err)
	}

	// Ensure the submodule checkout also has a standard pointer committed.
	if got := parent.gitAt(subDir, "show", "HEAD:sub.bin"); got != strings.TrimSpace(string(subStdPtr)) {
		t.Fatalf("submodule fixture HEAD blob is not the expected standard pointer: %q", got)
	}

	store := filepath.Join(t.TempDir(), "store")
	if err := os.MkdirAll(store, 0755); err != nil {
		t.Fatal(err)
	}
	fakeBin := makeWrapper(t)

	rootHeadBefore := parent.git("rev-parse", "HEAD")
	subHeadBefore := parent.gitAt(subDir, "rev-parse", "HEAD")

	// Dry-run reports the plan without changing config, hooks, or HEADs.
	wres, err := WorkspaceEnable(EnableOptions{
		RepoPath:   parent.dir,
		BinaryPath: fakeBin,
		BaseDir:    store,
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("WorkspaceEnable dry-run: %v", err)
	}
	if wres.Summary.Failed != 0 || wres.Summary.Skipped != 1 {
		t.Fatalf("unexpected dry-run summary: %+v", wres.Summary)
	}
	rootDry := findWorkspaceRepo(t, wres, ".")
	if rootDry.State != "planned" || rootDry.Result == nil || rootDry.Result.Converted != 1 {
		t.Fatalf("unexpected root dry-run result: %+v", rootDry)
	}
	subDry := findWorkspaceRepo(t, wres, "sub")
	if subDry.State != "planned" || subDry.Result == nil || subDry.Result.Converted != 1 {
		t.Fatalf("unexpected submodule dry-run result: %+v", subDry)
	}
	uninit := findWorkspaceRepo(t, wres, "uninit-sub")
	if uninit.State != "skipped" || uninit.Reason != "uninitialized submodule" {
		t.Fatalf("unexpected uninitialized submodule result: %+v", uninit)
	}
	if got, err := parent.gitErr("config", "--local", "--get", MarkerConfigKey); err == nil {
		t.Fatalf("dry-run wrote marker config: %q", got)
	}
	if _, err := os.Stat(filepath.Join(parent.dir, ".git", "hooks", "pre-push")); !os.IsNotExist(err) {
		t.Fatalf("dry-run installed root pre-push hook: %v", err)
	}
	if got := parent.git("rev-parse", "HEAD"); got != rootHeadBefore {
		t.Fatalf("dry-run changed root HEAD: %s -> %s", rootHeadBefore, got)
	}
	if got := parent.gitAt(subDir, "rev-parse", "HEAD"); got != subHeadBefore {
		t.Fatalf("dry-run changed submodule HEAD: %s -> %s", subHeadBefore, got)
	}

	// JSON output is valid and carries per-repo entries.
	jsonText, err := wres.JSON()
	if err != nil {
		t.Fatalf("WorkspaceEnableResult.JSON: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(jsonText), &decoded); err != nil {
		t.Fatalf("JSON output is not valid JSON: %v\n%s", err, jsonText)
	}

	// Apply the workspace-wide enable.
	wresApply, err := WorkspaceEnable(EnableOptions{
		RepoPath:   parent.dir,
		BinaryPath: fakeBin,
		BaseDir:    store,
	})
	if err != nil {
		t.Fatalf("WorkspaceEnable apply: %v", err)
	}
	if wresApply.Summary.Failed != 0 || wresApply.Summary.Enabled != 2 || wresApply.Summary.Skipped != 1 {
		t.Fatalf("unexpected apply summary: %+v repos=%+v", wresApply.Summary, wresApply.Repos)
	}
	rootApply := findWorkspaceRepo(t, wresApply, ".")
	if rootApply.State != "enabled" || rootApply.Result == nil || rootApply.Result.Converted != 1 {
		t.Fatalf("unexpected root apply result: %+v", rootApply)
	}
	subApply := findWorkspaceRepo(t, wresApply, "sub")
	if subApply.State != "enabled" || subApply.Result == nil || subApply.Result.Converted != 1 {
		t.Fatalf("unexpected submodule apply result: %+v", subApply)
	}
	rootHeadAfter := parent.git("rev-parse", "HEAD")
	subHeadAfter := parent.gitAt(subDir, "rev-parse", "HEAD")
	if rootHeadAfter == rootHeadBefore || subHeadAfter == subHeadBefore {
		t.Fatalf("conversion did not commit: root %s->%s sub %s->%s",
			rootHeadBefore, rootHeadAfter, subHeadBefore, subHeadAfter)
	}
	_, envRoot := makePointer(pointer.FormatEnvelope, rootContent)
	_, envSub := makePointer(pointer.FormatEnvelope, subContent)
	if got := parent.git("show", "HEAD:root.bin"); got != strings.TrimSpace(string(envRoot)) {
		t.Fatalf("root blob is not envelope after workspace enable: %q", got)
	}
	if got := parent.gitAt(subDir, "show", "HEAD:sub.bin"); got != strings.TrimSpace(string(envSub)) {
		t.Fatalf("submodule blob is not envelope after workspace enable: %q", got)
	}
	for _, dir := range []string{parent.dir, subDir} {
		if got := parent.gitAt(dir, "config", "--local", "--get", MarkerConfigKey); got != MarkerConfigValue {
			t.Fatalf("marker missing in %s: %q", dir, got)
		}
		if got := parent.gitAt(dir, "config", "--local", "--get", "filter.lfs.process"); !strings.Contains(got, "filter-process") {
			t.Fatalf("filter not configured in %s: %q", dir, got)
		}
		hooksPath, err := gitPath(dir, "hooks")
		if err != nil {
			t.Fatalf("hooks path for %s: %v", dir, err)
		}
		hookPath := filepath.Join(hooksPath, "pre-push")
		hookData, err := os.ReadFile(hookPath)
		if err != nil || !bytes.Contains(hookData, []byte(HookMarker)) {
			t.Fatalf("envelope-aware hook missing in %s at %s: %v", dir, hookPath, err)
		}
	}

	// Idempotent second run makes no changes and no new commits.
	wresAgain, err := WorkspaceEnable(EnableOptions{
		RepoPath:   parent.dir,
		BinaryPath: fakeBin,
		BaseDir:    store,
	})
	if err != nil {
		t.Fatalf("second WorkspaceEnable: %v", err)
	}
	if wresAgain.Summary.Unchanged != 2 || wresAgain.Summary.Enabled != 0 || wresAgain.Summary.Skipped != 1 {
		t.Fatalf("second workspace enable was not idempotent: %+v", wresAgain.Summary)
	}
	if got := parent.git("rev-parse", "HEAD"); got != rootHeadAfter {
		t.Fatalf("idempotent workspace enable changed root HEAD: %s -> %s", rootHeadAfter, got)
	}
	if got := parent.gitAt(subDir, "rev-parse", "HEAD"); got != subHeadAfter {
		t.Fatalf("idempotent workspace enable changed submodule HEAD: %s -> %s", subHeadAfter, got)
	}
}

func TestEnableNoConvertConfiguresWithoutConversion(t *testing.T) {
	r := newTestRepo(t)
	r.addCommitAttributes()
	content := []byte("NO-CONVERT")
	_, stdPtr := makePointer(pointer.FormatStandard, content)
	r.addPointerToIndex("a.bin", stdPtr, content)
	headBefore := r.git("rev-parse", "HEAD")
	fakeBin := makeWrapper(t)

	res, err := Enable(EnableOptions{
		RepoPath:   r.dir,
		BinaryPath: fakeBin,
		NoConvert:  true,
	})
	if err != nil {
		t.Fatalf("Enable --no-convert: %v", err)
	}
	if res.Converted != 0 || res.Commit != "" || !res.NoConvert {
		t.Fatalf("unexpected no-convert result: %+v", res)
	}
	if !res.FilterConfigured || !res.HookInstalled {
		t.Fatalf("no-convert did not configure filter/hook: %+v", res)
	}
	if got := r.git("rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("no-convert created a commit: %s -> %s", headBefore, got)
	}
	if got := r.git("show", "HEAD:a.bin"); got != strings.TrimSpace(string(stdPtr)) {
		t.Fatalf("no-convert changed the pointer blob: %q", got)
	}
	if got := r.git("config", "--local", "--get", MarkerConfigKey); got != MarkerConfigValue {
		t.Fatalf("marker not set in no-convert mode: %q", got)
	}
}

func TestEnableInLinkedWorktreeInstallsCommonHook(t *testing.T) {
	r := newTestRepo(t)
	r.writeFile("plain.txt", []byte("plain"), 0644)
	r.git("add", "plain.txt")
	r.git("commit", "-qm", "plain")

	wtDir := filepath.Join(t.TempDir(), "linked-wt")
	r.git("worktree", "add", "-q", "-b", "linked-enable", wtDir)
	fakeBin := makeWrapper(t)

	res, err := Enable(EnableOptions{RepoPath: wtDir, BinaryPath: fakeBin})
	if err != nil {
		t.Fatalf("Enable in linked worktree: %v", err)
	}
	if !res.HookInstalled {
		t.Fatalf("linked worktree enable did not install hook: %+v", res)
	}
	commonHook := filepath.Join(r.dir, ".git", "hooks", "pre-push")
	data, err := os.ReadFile(commonHook)
	if err != nil || !bytes.Contains(data, []byte(HookMarker)) {
		t.Fatalf("hook not installed in common hooks dir %s: %v", commonHook, err)
	}
	if got := r.gitAt(wtDir, "config", "--local", "--get", MarkerConfigKey); got != MarkerConfigValue {
		t.Fatalf("marker not set for linked worktree checkout: %q", got)
	}
}
