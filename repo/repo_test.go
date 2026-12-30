package repo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinbad/lfs-folderstore/filter"
	"github.com/sinbad/lfs-folderstore/pointer"
)

func TestMain(m *testing.M) {
	if os.Getenv("EGS_TEST_HELPER") == "1" {
		os.Exit(runTestHelper())
	}
	code := m.Run()
	os.Exit(code)
}

func runTestHelper() int {
	if len(os.Args) < 2 {
		return 2
	}
	switch os.Args[1] {
	case "filter-process":
		if err := filter.RunProxy(os.Stdin, os.Stdout, os.Stderr, ""); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "filter-clean":
		if err := filter.RewriteReader(os.Stdin, os.Stdout, filter.RewriteStandardToEnvelope); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "filter-smudge":
		if err := filter.RewriteReader(os.Stdin, os.Stdout, filter.RewriteEnvelopeToStandard); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "pre-push":
		repoPath := "."
		for i := 2; i < len(os.Args); i++ {
			if os.Args[i] == "--repo" && i+1 < len(os.Args) {
				repoPath = os.Args[i+1]
				i++
			}
		}
		if _, err := PrePush(PrePushOptions{RepoPath: repoPath, Stdin: os.Stdin, Logger: func(s string) {
			fmt.Fprintln(os.Stderr, s)
		}}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	default:
		return 0
	}
}

type testRepo struct {
	t      *testing.T
	dir    string
	global string
}

func newTestRepo(t *testing.T) *testRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	global := filepath.Join(root, "empty-gitconfig")
	if err := os.WriteFile(global, nil, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	dir := filepath.Join(root, "repo")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	r := &testRepo{t: t, dir: dir, global: global}
	r.git("init", "-q")
	r.git("config", "user.email", "test@example.com")
	r.git("config", "user.name", "Test")
	r.git("config", "core.autocrlf", "false")
	r.git("config", "commit.gpgsign", "false")
	return r
}

func (r *testRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		r.t.Fatalf("git %v failed: %v\nstdout: %s\nstderr: %s", args, err, out.String(), errBuf.String())
	}
	return strings.TrimSpace(out.String())
}

func (r *testRepo) gitAt(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		r.t.Fatalf("git %v in %s failed: %v\nstdout: %s\nstderr: %s", args, dir, err, out.String(), errBuf.String())
	}
	return strings.TrimSpace(out.String())
}

func (r *testRepo) gitErr(args ...string) (string, error) {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return out.String() + errBuf.String(), err
}

func (r *testRepo) hashObject(data []byte) string {
	r.t.Helper()
	cmd := exec.Command("git", "hash-object", "-w", "--stdin", "--no-filters")
	cmd.Dir = r.dir
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("hash-object: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *testRepo) writeFile(rel string, data []byte, mode os.FileMode) string {
	r.t.Helper()
	full := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, data, mode); err != nil {
		r.t.Fatal(err)
	}
	return full
}

func (r *testRepo) addCommitAttributes() {
	r.t.Helper()
	r.writeFile(".gitattributes", []byte("*.bin filter=lfs diff=lfs merge=lfs -text\n"), 0644)
	r.git("add", ".gitattributes")
	r.git("commit", "-qm", "add attributes")
}

func (r *testRepo) addPointerToIndex(rel string, ptrData []byte, worktreeData []byte) {
	r.t.Helper()
	blobOid := r.hashObject(ptrData)
	r.git("update-index", "--add", "--cacheinfo", "100644,"+blobOid+","+rel)
	r.git("commit", "-qm", "add "+rel)
	if worktreeData != nil {
		r.writeFile(rel, worktreeData, 0644)
	}
}

func makePointer(format pointer.Format, data []byte) (oid string, ptr []byte) {
	sum := sha256.Sum256(data)
	oid = hex.EncodeToString(sum[:])
	if format == pointer.FormatEnvelope {
		text := fmt.Sprintf("%s\noid-sha256 %s\nsize %d\n", pointer.EnvelopeHeader, oid, len(data))
		return oid, []byte(text)
	}
	text := fmt.Sprintf("%s\noid sha256:%s\nsize %d\n", pointer.StandardHeader, oid, len(data))
	return oid, []byte(text)
}

func makeWrapper(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexport EGS_TEST_HELPER=1\nexec " + shellQuote(exe) + " \"$@\"\n"
	path := filepath.Join(t.TempDir(), "egs-wrapper.sh")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(path, 0755)
	return path
}

func requireGitLfs(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("git-lfs not installed")
	}
}

func TestResolveGitDirPathHandlesRelativeOutput(t *testing.T) {
	base := t.TempDir()
	gotMain := resolveGitDirPath(base, ".git")
	wantMain := filepath.Join(base, ".git")
	if gotMain != wantMain {
		t.Fatalf("relative .git resolved to %q, want %q", gotMain, wantMain)
	}
	gotWorktree := resolveGitDirPath(base, filepath.Join("..", "main", ".git"))
	wantWorktree := filepath.Join(base, "..", "main", ".git")
	if gotWorktree != filepath.Clean(wantWorktree) {
		t.Fatalf("relative common dir resolved to %q, want %q", gotWorktree, filepath.Clean(wantWorktree))
	}
}

func TestLinkedWorktreeUsesCommonObjectStore(t *testing.T) {
	r := newTestRepo(t)
	r.addCommitAttributes()

	content := []byte("LINKED-WORKTREE-ENVELOPE")
	oid, envPtr := makePointer(pointer.FormatEnvelope, content)
	r.addPointerToIndex("linked.bin", envPtr, nil)

	wtDir := filepath.Join(t.TempDir(), "linked-worktree")
	r.git("worktree", "add", "-q", "-b", "linked-wt", wtDir)

	// Resolve the common git dir and the worktree-specific git dir from a
	// real linked worktree. The regression is that object lookups must use
	// the shared common dir, not the per-worktree gitdir.
	commonDir, err := gitDir(wtDir)
	if err != nil {
		t.Fatalf("gitDir(linked worktree): %v", err)
	}
	mainCommonDir, err := gitDir(r.dir)
	if err != nil {
		t.Fatalf("gitDir(main checkout): %v", err)
	}
	wantCommon := resolveGitDirPath(r.dir, ".git")
	if commonDir != wantCommon || mainCommonDir != wantCommon {
		t.Fatalf("gitDir mismatch: linked=%q main=%q want=%q", commonDir, mainCommonDir, wantCommon)
	}
	worktreeGitDir := resolveGitDirPath(wtDir, r.gitAt(wtDir, "rev-parse", "--absolute-git-dir"))
	if worktreeGitDir == commonDir {
		t.Fatalf("linked worktree gitdir unexpectedly equals common dir: %q", worktreeGitDir)
	}

	// Store the object only under <common-git-dir>/lfs/objects; the
	// worktree-specific gitdir has no lfs/objects entry.
	writeStoreObject(t, filepath.Join(commonDir, "lfs", "objects"), oid, content)
	if _, err := os.Stat(filepath.Join(worktreeGitDir, "lfs", "objects", oid[:2], oid[2:4], oid)); !os.IsNotExist(err) {
		t.Fatalf("fixture unexpectedly has worktree-local object: %v", err)
	}

	hyd, err := Hydrate(HydrateOptions{RepoPath: wtDir})
	if err != nil {
		t.Fatalf("Hydrate from linked worktree: %v", err)
	}
	if hyd.Enumerated != 1 || hyd.ObjectsPresent != 1 || hyd.Materialized != 1 {
		t.Fatalf("unexpected linked-worktree hydrate result: %+v", hyd)
	}
	got, err := os.ReadFile(filepath.Join(wtDir, "linked.bin"))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("linked worktree file not materialized: %v %q", err, got)
	}

	pushStore := filepath.Join(t.TempDir(), "pushstore")
	if err := os.MkdirAll(pushStore, 0755); err != nil {
		t.Fatal(err)
	}
	head := r.gitAt(wtDir, "rev-parse", "HEAD")
	refLine := fmt.Sprintf("refs/heads/linked-wt %s refs/heads/linked-wt %s\n", head, strings.Repeat("0", 40))
	pre, err := PrePush(PrePushOptions{
		RepoPath: wtDir,
		BaseDir:  pushStore,
		Stdin:    strings.NewReader(refLine),
	})
	if err != nil {
		t.Fatalf("PrePush from linked worktree: %v", err)
	}
	if pre.EnvelopeObjects != 1 || pre.Uploaded != 1 {
		t.Fatalf("unexpected linked-worktree prepush result: %+v", pre)
	}
	stored, err := os.ReadFile(filepath.Join(pushStore, oid[:2], oid[2:4], oid))
	if err != nil || !bytes.Equal(stored, content) {
		t.Fatalf("linked worktree pre-push did not upload object: %v %q", err, stored)
	}
}

func TestParseTransferArgs(t *testing.T) {
	p := parseTransferArgs(`-d "GameLfsWebDav:" -p "GameLfsWebDav:"`)
	if p.pullDir != "GameLfsWebDav:" || p.pushDir != "GameLfsWebDav:" || p.writeAll {
		t.Fatalf("legacy args parse: %+v", p)
	}
	p = parseTransferArgs(`--pushdir 'C:\My Push' --compression=lz4 'C:\My Store'`)
	if p.pullDir != `--compression=lz4 C:\My Store` || p.pushDir != `C:\My Push` {
		t.Fatalf("editor args parse: %+v", p)
	}
	p = parseTransferArgs(`--basedir=/x/store --writeall`)
	if p.pullDir != "/x/store" || !p.writeAll {
		t.Fatalf("flag=value parse: %+v", p)
	}
}

func TestEnableConvertsIndexAndInstallsHook(t *testing.T) {
	requireGitLfs(t)
	r := newTestRepo(t)
	r.addCommitAttributes()

	content := []byte("HELLO")
	_, stdPtr := makePointer(pointer.FormatStandard, content)
	_, envPtr := makePointer(pointer.FormatEnvelope, content)
	// Commit a standard pointer blob while leaving actual content in the
	// working tree (the normal LFS state).
	r.addPointerToIndex("a.bin", stdPtr, content)

	store := filepath.Join(t.TempDir(), "store")
	if err := os.MkdirAll(store, 0755); err != nil {
		t.Fatal(err)
	}
	fakeBin := makeWrapper(t)

	// Simulate an existing pre-push hook to verify chaining/preservation.
	hooksDir := filepath.Join(r.dir, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0755); err != nil {
		t.Fatal(err)
	}
	existingHook := "#!/bin/sh\necho existing\n"
	hookPath := filepath.Join(hooksDir, "pre-push")
	if err := os.WriteFile(hookPath, []byte(existingHook), 0755); err != nil {
		t.Fatal(err)
	}

	headBefore := r.git("rev-parse", "HEAD")
	res, err := Enable(EnableOptions{
		RepoPath:   r.dir,
		BinaryPath: fakeBin,
		BaseDir:    store,
	})
	if err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	if res.Converted != 1 || len(res.Files) != 1 || res.Files[0] != "a.bin" {
		t.Fatalf("unexpected conversion result: %+v", res)
	}
	if res.Commit == "" || res.Commit == headBefore {
		t.Fatalf("expected new conversion commit, got %q", res.Commit)
	}
	if !res.HookInstalled || res.HookBackup == "" {
		t.Fatalf("hook result: %+v", res)
	}
	backupData, err := os.ReadFile(res.HookBackup)
	if err != nil || string(backupData) != existingHook {
		t.Fatalf("existing hook not preserved: %v %q", err, backupData)
	}
	hookData, err := os.ReadFile(hookPath)
	if err != nil || !bytes.Contains(hookData, []byte(HookMarker)) {
		t.Fatalf("installed hook missing marker: %v", err)
	}
	if !bytes.Contains(hookData, []byte(filepath.ToSlash(res.HookBackup))) {
		t.Fatalf("installed hook does not chain preserved hook")
	}

	// New commit contains the envelope; the previous commit still has standard.
	if got := r.git("show", "HEAD:a.bin"); got != strings.TrimSpace(string(envPtr)) {
		t.Fatalf("HEAD blob is not envelope: %q", got)
	}
	if got := r.git("show", "HEAD^:a.bin"); got != strings.TrimSpace(string(stdPtr)) {
		t.Fatalf("previous blob unexpectedly changed: %q", got)
	}
	// Working tree was untouched.
	wt, err := os.ReadFile(filepath.Join(r.dir, "a.bin"))
	if err != nil || !bytes.Equal(wt, content) {
		t.Fatalf("working tree changed: %q %v", wt, err)
	}
	// Config points at the filter and transfer store.
	if got := r.git("config", "--local", "--get", "filter.lfs.process"); !strings.Contains(got, "filter-process") {
		t.Fatalf("filter process config: %q", got)
	}
	if got := r.git("config", "--local", "--get", "filter.lfs.required"); got != "true" {
		t.Fatalf("filter required config: %q", got)
	}
	if got := r.git("config", "--local", "--get", MarkerConfigKey); got != MarkerConfigValue {
		t.Fatalf("marker config: %q", got)
	}
	if got := r.git("config", "--local", "--get", "lfs.standalonetransferagent"); got != "elastic-git-storage" {
		t.Fatalf("transfer agent config: %q", got)
	}

	// git status stays clean for the converted pointer through the real
	// filter-process proxy.
	if status, err := r.gitErr("status", "--porcelain"); err != nil || strings.TrimSpace(status) != "" {
		t.Fatalf("expected clean working tree after conversion: %v %q", err, status)
	}

	// Validate reports a clean setup.
	st, err := Validate(r.dir)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !st.Enabled || !st.FilterConfigured || !st.HookInstalled || !st.StoreConfigured {
		t.Fatalf("validate flags: %+v", st)
	}
	if st.TrackedLfsFiles != 1 || st.EnvelopeIndexBlobs != 1 || st.StandardIndexBlobs != 0 {
		t.Fatalf("validate blob counts: %+v", st)
	}
	for _, vr := range st.Results {
		if vr.Status == "FAIL" {
			t.Fatalf("unexpected validation failure: %+v", vr)
		}
	}

	// Idempotent second run: no new commit, no re-backup of hook.
	countBefore := r.git("rev-list", "--count", "HEAD")
	res2, err := Enable(EnableOptions{RepoPath: r.dir, BinaryPath: fakeBin, BaseDir: store})
	if err != nil {
		t.Fatalf("second Enable failed: %v", err)
	}
	if res2.Converted != 0 || res2.AlreadyEnvelope != 1 || res2.Commit != "" {
		t.Fatalf("second enable should be no-op for conversion: %+v", res2)
	}
	if res2.HookBackup != res.HookBackup {
		t.Fatalf("hook backup changed on second enable: %q vs %q", res2.HookBackup, res.HookBackup)
	}
	if countAfter := r.git("rev-list", "--count", "HEAD"); countAfter != countBefore {
		t.Fatalf("unexpected commit on idempotent enable: %s -> %s", countBefore, countAfter)
	}
}

func TestEnableRefusesStagedChangesAndRollsBack(t *testing.T) {
	requireGitLfs(t)
	r := newTestRepo(t)
	r.addCommitAttributes()
	content := []byte("HELLO")
	_, stdPtr := makePointer(pointer.FormatStandard, content)
	r.addPointerToIndex("a.bin", stdPtr, content)
	// Stage an unrelated change.
	r.writeFile("other.txt", []byte("staged"), 0644)
	r.git("add", "other.txt")

	store := filepath.Join(t.TempDir(), "store")
	_ = os.MkdirAll(store, 0755)
	fakeBin := makeWrapper(t)
	headBefore := r.git("rev-parse", "HEAD")
	_, err := Enable(EnableOptions{RepoPath: r.dir, BinaryPath: fakeBin, BaseDir: store})
	if err == nil {
		t.Fatal("expected Enable to refuse when index has staged changes")
	}
	if got := r.git("rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("commit should not have been created")
	}
	// Filter config restored to absent on rollback.
	cmd := exec.Command("git", "config", "--local", "--get", "filter.lfs.process")
	cmd.Dir = r.dir
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("filter config not rolled back: %s", out)
	}
	// Index still contains the standard pointer blob.
	if got := r.git("show", ":a.bin"); got != strings.TrimSpace(string(stdPtr)) {
		t.Fatalf("index blob changed on failed enable: %q", got)
	}
}

func TestEnableRejectsNonPointerAndPreservesExisting(t *testing.T) {
	// Covered by conversion tests; ensure a non-LFS-tracked file is untouched.
	r := newTestRepo(t)
	r.writeFile("plain.txt", []byte("plain"), 0644)
	r.git("add", "plain.txt")
	r.git("commit", "-qm", "plain")
	store := filepath.Join(t.TempDir(), "store")
	_ = os.MkdirAll(store, 0755)
	fakeBin := makeWrapper(t)
	res, err := Enable(EnableOptions{RepoPath: r.dir, BinaryPath: fakeBin, BaseDir: store})
	if err != nil {
		t.Fatalf("Enable on non-LFS repo: %v", err)
	}
	if res.Converted != 0 || res.Commit != "" {
		t.Fatalf("unexpected conversion on non-LFS repo: %+v", res)
	}
}

func TestHydrateBothFormatsAndVerification(t *testing.T) {
	r := newTestRepo(t)
	r.addCommitAttributes()
	contentA := []byte("HELLO")
	oidA, envPtrA := makePointer(pointer.FormatEnvelope, contentA)
	contentB := []byte("WORLD!")
	oidB, stdPtrB := makePointer(pointer.FormatStandard, contentB)

	// Commit pointers with no worktree files (files are "missing").
	r.addPointerToIndex("a.bin", envPtrA, nil)
	r.addPointerToIndex("b.bin", stdPtrB, nil)
	// Leave a pointer in the worktree for b.bin to cover both missing and
	// pointer-file enumeration.
	r.writeFile("b.bin", stdPtrB, 0644)

	store := filepath.Join(t.TempDir(), "store")
	writeStoreObject(t, store, oidA, contentA)
	writeStoreObject(t, store, oidB, contentB)

	res, err := Hydrate(HydrateOptions{RepoPath: r.dir, BaseDir: store})
	if err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	if res.Enumerated != 2 || res.Materialized != 2 || res.ObjectsDownloaded != 2 || res.MissingWorktree != 1 {
		t.Fatalf("unexpected hydrate result: %+v", res)
	}
	a, err := os.ReadFile(filepath.Join(r.dir, "a.bin"))
	if err != nil || !bytes.Equal(a, contentA) {
		t.Fatalf("a.bin not materialized: %q %v", a, err)
	}
	b, err := os.ReadFile(filepath.Join(r.dir, "b.bin"))
	if err != nil || !bytes.Equal(b, contentB) {
		t.Fatalf("b.bin not materialized: %q %v", b, err)
	}
	// Local object store populated.
	if err := verifyLocalObject(r.dir, oidA, contentA); err != nil {
		t.Fatal(err)
	}
	if err := verifyLocalObject(r.dir, oidB, contentB); err != nil {
		t.Fatal(err)
	}

	// Second run is a no-op.
	res2, err := Hydrate(HydrateOptions{RepoPath: r.dir, BaseDir: store})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Materialized != 0 || res2.AlreadyHydrated != 2 {
		t.Fatalf("second hydrate not idempotent: %+v", res2)
	}

	// Dry run on a fresh missing pointer does not write.
	r.writeFile("a.bin", envPtrA, 0644)
	if err := os.Remove(localObjectPath(r.dir, oidA)); err != nil {
		t.Fatal(err)
	}
	dry, err := Hydrate(HydrateOptions{RepoPath: r.dir, BaseDir: store, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.WouldDownload != 1 || dry.WouldMaterialize != 1 {
		t.Fatalf("dry run counts: %+v", dry)
	}
	if got, _ := os.ReadFile(filepath.Join(r.dir, "a.bin")); string(got) != string(envPtrA) {
		t.Fatalf("dry run modified worktree: %q", got)
	}

	// Corrupt store object must fail verification and not materialize.
	writeStoreObject(t, store, oidA, []byte("BAD!!"))
	if _, err := Hydrate(HydrateOptions{RepoPath: r.dir, BaseDir: store}); err == nil {
		t.Fatal("expected hydrate to fail on stored object hash mismatch")
	}
	if got, _ := os.ReadFile(filepath.Join(r.dir, "a.bin")); string(got) != string(envPtrA) {
		t.Fatalf("failed hydrate modified worktree: %q", got)
	}
}

func verifyLocalObject(repoDir, oid string, content []byte) error {
	path := localObjectPath(repoDir, oid)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, content) {
		return fmt.Errorf("local object %s mismatch: %q", oid, data)
	}
	return nil
}

func localObjectPath(repoDir, oid string) string {
	// The temp repos are normal repositories, so .git is the git dir.
	return filepath.Join(repoDir, ".git", "lfs", "objects", oid[:2], oid[2:4], oid)
}

func writeStoreObject(t *testing.T, store, oid string, content []byte) {
	t.Helper()
	dir := filepath.Join(store, oid[:2], oid[2:4])
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, oid), content, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestPrePushUploadsEnvelopeAndIgnoresStandard(t *testing.T) {
	r := newTestRepo(t)
	r.addCommitAttributes()

	contentE := []byte("ENVELOPE")
	oidE, envPtr := makePointer(pointer.FormatEnvelope, contentE)
	r.addPointerToIndex("e.bin", envPtr, nil)

	contentS := []byte("STANDARD")
	_, stdPtr := makePointer(pointer.FormatStandard, contentS)
	r.addPointerToIndex("s.bin", stdPtr, nil)

	// Put the envelope object in local LFS storage; leave standard object
	// absent to prove standard pointers are ignored by this scan.
	writeStoreObject(t, filepath.Join(r.dir, ".git", "lfs", "objects"), oidE, contentE)
	store := filepath.Join(t.TempDir(), "pushstore")
	_ = os.MkdirAll(store, 0755)

	head := r.git("rev-parse", "HEAD")
	refLine := fmt.Sprintf("refs/heads/main %s refs/heads/main %s\n", head, strings.Repeat("0", 40))
	res, err := PrePush(PrePushOptions{
		RepoPath: r.dir,
		BaseDir:  store,
		Stdin:    strings.NewReader(refLine),
	})
	if err != nil {
		t.Fatalf("PrePush: %v", err)
	}
	if res.Refs != 1 || res.EnvelopeObjects != 1 || res.Uploaded != 1 {
		t.Fatalf("unexpected prepush result: %+v", res)
	}
	stored, err := os.ReadFile(filepath.Join(store, oidE[:2], oidE[2:4], oidE))
	if err != nil || !bytes.Equal(stored, contentE) {
		t.Fatalf("envelope object not uploaded: %v %q", err, stored)
	}

	// Missing/corrupt local object must fail the push.
	if err := os.WriteFile(filepath.Join(r.dir, ".git", "lfs", "objects", oidE[:2], oidE[2:4], oidE), []byte("WRONG"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := PrePush(PrePushOptions{
		RepoPath: r.dir,
		BaseDir:  filepath.Join(t.TempDir(), "pushstore2"),
		Stdin:    strings.NewReader(refLine),
	}); err == nil {
		t.Fatal("expected PrePush to fail when local object is corrupt")
	}
}

func TestGitHubPreReceiveSimulation(t *testing.T) {
	requireGitLfs(t)
	r := newTestRepo(t)
	r.addCommitAttributes()
	content := []byte("HELLO")
	_, stdPtr := makePointer(pointer.FormatStandard, content)
	_, envPtr := makePointer(pointer.FormatEnvelope, content)
	r.addPointerToIndex("a.bin", stdPtr, content)

	mainBranch := r.git("rev-parse", "--abbrev-ref", "HEAD")

	bare := filepath.Join(t.TempDir(), "bare.git")
	cmd := exec.Command("git", "init", "-q", "--bare", bare)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+r.global, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("init bare: %v: %s", err, out)
	}
	r.git("remote", "add", "origin", bare)

	// Seed the remote with the existing standard-pointer history before the
	// rejection hook is installed (representing history already on GitHub).
	if out, err := r.gitErr("push", "origin", "HEAD:refs/heads/"+mainBranch); err != nil {
		t.Fatalf("seed push failed: %v\n%s", err, out)
	}

	// Simulate GitHub's pre-receive rejection of newly pushed standard LFS
	// pointers.
	hook := `#!/bin/sh
while read old new ref; do
  zero=0000000000000000000000000000000000000000
  if [ "$new" = "$zero" ]; then continue; fi
  if [ "$old" = "$zero" ]; then range="$new"; else range="$old..$new"; fi
  for oid in $(git rev-list --objects $range 2>/dev/null | awk '{print $1}'); do
    type=$(git cat-file -t "$oid" 2>/dev/null) || continue
    [ "$type" = "blob" ] || continue
    size=$(git cat-file -s "$oid" 2>/dev/null) || continue
    [ "$size" -le 1024 ] || continue
    if git cat-file blob "$oid" 2>/dev/null | grep -q "^oid sha256:"; then
      echo "GH008 simulated: LFS pointer $oid rejected" >&2
      exit 1
    fi
  done
done
exit 0
`
	hookPath := filepath.Join(bare, "hooks", "pre-receive")
	if err := os.WriteFile(hookPath, []byte(hook), 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(hookPath, 0755)

	// A new commit introducing a standard pointer on a side branch must be
	// rejected by the simulated GH008 detector.
	r.git("checkout", "-q", "-b", "bad")
	_, stdPtr2 := makePointer(pointer.FormatStandard, []byte("BAD"))
	r.addPointerToIndex("b.bin", stdPtr2, nil)
	out, err := r.gitErr("push", "origin", "HEAD:refs/heads/bad")
	if err == nil {
		t.Fatalf("expected standard-pointer push to be rejected; output: %s", out)
	}
	if !strings.Contains(out, "GH008 simulated") {
		t.Fatalf("expected simulated GH008 rejection, got: %s", out)
	}
	r.git("checkout", "-q", mainBranch)
	r.git("branch", "-D", "bad")

	// Enable converts the tracked pointer to an envelope; the resulting new
	// commit contains only envelope pointer blobs and pushes cleanly.
	oid := extractOid(string(envPtr))
	writeStoreObject(t, filepath.Join(r.dir, ".git", "lfs", "objects"), oid, content)
	store := filepath.Join(t.TempDir(), "store")
	_ = os.MkdirAll(store, 0755)
	fakeBin := makeWrapper(t)
	if _, err := Enable(EnableOptions{RepoPath: r.dir, BinaryPath: fakeBin, BaseDir: store}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	out, err = r.gitErr("push", "origin", "HEAD:refs/heads/"+mainBranch)
	if err != nil {
		t.Fatalf("expected envelope push to succeed: %v\n%s", err, out)
	}
	if got := r.git("ls-remote", "origin", "refs/heads/"+mainBranch); !strings.Contains(got, r.git("rev-parse", "HEAD")) {
		t.Fatalf("remote ref not updated: %s", got)
	}
}

func TestValidateReportsMissingSetup(t *testing.T) {
	r := newTestRepo(t)
	st, err := Validate(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.HookInstalled || st.FilterConfigured {
		t.Fatalf("expected disabled status: %+v", st)
	}
	hasFail := false
	for _, vr := range st.Results {
		if vr.Status == "FAIL" {
			hasFail = true
		}
	}
	if !hasFail {
		t.Fatalf("expected FAIL results for unconfigured repo: %+v", st.Results)
	}
	if _, err := st.JSON(); err != nil {
		t.Fatalf("JSON: %v", err)
	}
}

func extractOid(ptr string) string {
	for _, line := range strings.Split(ptr, "\n") {
		if strings.HasPrefix(line, "oid sha256:") {
			return strings.TrimPrefix(line, "oid sha256:")
		}
		if strings.HasPrefix(line, "oid-sha256 ") {
			return strings.TrimPrefix(line, "oid-sha256 ")
		}
	}
	return ""
}

func TestHydrateResumesAfterMissingObjectWithAliases(t *testing.T) {
	r := newTestRepo(t)
	r.addCommitAttributes()
	store := t.TempDir()
	missing, available := []byte("alpha"), []byte("beta")
	missingOID, missingPtr := makePointer(pointer.FormatEnvelope, missing)
	availableOID, availablePtr := makePointer(pointer.FormatStandard, available)
	if missingOID >= availableOID {
		t.Fatal("fixture must encounter the missing object first")
	}
	for _, path := range []string{"first.bin", "alias.bin"} {
		r.addPointerToIndex(path, missingPtr, nil)
		r.writeFile(path, missingPtr, 0644)
	}
	r.addPointerToIndex("later.bin", availablePtr, nil)
	writeStoreObject(t, store, availableOID, available)
	opts := HydrateOptions{RepoPath: r.dir, BaseDir: store}
	result, err := Hydrate(opts)
	if err == nil || !strings.Contains(err.Error(), missingOID) || result.Materialized != 1 {
		t.Fatalf("expected one successful path and exact missing object: %+v %v", result, err)
	}
	for path, want := range map[string][]byte{"first.bin": missingPtr, "alias.bin": missingPtr, "later.bin": available} {
		if got, err := os.ReadFile(filepath.Join(r.dir, path)); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("unexpected path %s: %q %v", path, got, err)
		}
	}
	writeStoreObject(t, store, missingOID, missing)
	result, err = Hydrate(opts)
	if err != nil || result.Materialized != 2 || result.ObjectsDownloaded != 1 || result.AlreadyHydrated != 1 {
		t.Fatalf("retry should only hydrate the missing aliases: %+v %v", result, err)
	}
}

func TestHydrateOutageBoundsDownloadsAndStillRestoresLocalCache(t *testing.T) {
	r := newTestRepo(t)
	r.addCommitAttributes()
	var lastOID, lastPath string
	var content []byte
	for n := 0; n < 12; n++ {
		data := []byte(fmt.Sprintf("asset-%d", n))
		path := fmt.Sprintf("%d.bin", n)
		oid, ptr := makePointer(pointer.FormatEnvelope, data)
		r.addPointerToIndex(path, ptr, nil)
		r.writeFile(path, ptr, 0644)
		if oid > lastOID {
			lastOID, lastPath, content = oid, path, data
		}
	}
	// The cache hit sorts after every cold miss.
	writeStoreObject(t, filepath.Join(r.dir, ".git", "lfs", "objects"), lastOID, content)
	var attempts int
	opts := HydrateOptions{RepoPath: r.dir, BaseDir: t.TempDir(), Logger: func(msg string) {
		if strings.HasPrefix(msg, "downloading ") {
			attempts++
		}
	}}
	result, err := Hydrate(opts)
	if err == nil || attempts != 3 || result.ObjectsPresent != 1 || result.Materialized != 1 {
		t.Fatalf("expected bounded outage and one cached asset: attempts=%d %+v %v", attempts, result, err)
	}
	if got, err := os.ReadFile(filepath.Join(r.dir, lastPath)); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("cached asset was not restored: %q %v", got, err)
	}
}
