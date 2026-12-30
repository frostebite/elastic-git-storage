package repo

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sinbad/lfs-folderstore/pointer"
	"github.com/sinbad/lfs-folderstore/service"
)

// HydrateOptions configures Hydrate.
type HydrateOptions struct {
	RepoPath string
	BaseDir  string
	PushDir  string
	WriteAll bool
	DryRun   bool
	Logger   func(string)
}

// HydrateResult reports what Hydrate found and materialized.
type HydrateResult struct {
	Enumerated        int
	AlreadyHydrated   int
	Materialized      int
	ObjectsPresent    int
	ObjectsDownloaded int
	WouldDownload     int
	WouldMaterialize  int
	SkippedNonPointer int
	MissingWorktree   int
}

type hydrateTask struct {
	path string
	mode string
	ptr  pointer.Pointer
}

// Hydrate enumerates LFS-tracked files via git ls-files + git check-attr,
// recognises both standard pointers and platform envelopes, downloads missing
// objects into the local LFS object store with size+SHA-256 verification, and
// materializes pointer files with atomic renames.
func Hydrate(opts HydrateOptions) (HydrateResult, error) {
	var res HydrateResult
	logf := opts.Logger
	if logf == nil {
		logf = func(string) {}
	}
	repoRoot, err := ResolveRepoRoot(opts.RepoPath)
	if err != nil {
		return res, err
	}
	gd, err := gitDir(repoRoot)
	if err != nil {
		return res, err
	}
	files, err := ListTrackedLfsFiles(repoRoot)
	if err != nil {
		return res, err
	}
	res.Enumerated = len(files)
	if len(files) == 0 {
		return res, nil
	}

	storeCfg, storeErr := ResolveStore(repoRoot, opts.BaseDir, opts.PushDir, opts.WriteAll)
	if opts.BaseDir != "" {
		storeCfg.PullDir = strings.TrimSpace(opts.BaseDir)
		if opts.PushDir == "" && storeCfg.PushDir == "" {
			storeCfg.PushDir = storeCfg.PullDir
		}
		storeErr = nil
	}

	var tasks []hydrateTask
	var missingIndex []TrackedLfsFile
	for _, f := range files {
		full := filepath.Join(repoRoot, filepath.FromSlash(f.Path))
		info, err := os.Lstat(full)
		if err != nil {
			if os.IsNotExist(err) {
				res.MissingWorktree++
				missingIndex = append(missingIndex, f)
				continue
			}
			return res, fmt.Errorf("stat %q: %w", full, err)
		}
		if !info.Mode().IsRegular() || info.Size() > pointer.MaxSize {
			res.AlreadyHydrated++
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return res, fmt.Errorf("read %q: %w", full, err)
		}
		p, err := pointer.Parse(data)
		if err != nil {
			res.AlreadyHydrated++
			continue
		}
		tasks = append(tasks, hydrateTask{path: f.Path, mode: f.Mode, ptr: p})
	}

	if len(missingIndex) > 0 {
		oidSet := map[string]bool{}
		var oids []string
		for _, f := range missingIndex {
			if !oidSet[f.IndexOid] {
				oidSet[f.IndexOid] = true
				oids = append(oids, f.IndexOid)
			}
		}
		info, err := BatchCheckObjects(repoRoot, oids)
		if err != nil {
			return res, err
		}
		var small []string
		for _, oid := range oids {
			if bi, ok := info[oid]; ok && bi.Type == "blob" && bi.Size <= pointer.MaxSize {
				small = append(small, oid)
			}
		}
		blobs, err := BatchReadBlobs(repoRoot, small)
		if err != nil {
			return res, err
		}
		for _, f := range missingIndex {
			if data, ok := blobs[f.IndexOid]; ok {
				if p, err := pointer.Parse(data); err == nil {
					tasks = append(tasks, hydrateTask{path: f.Path, mode: f.Mode, ptr: p})
					continue
				}
			}
			res.SkippedNonPointer++
		}
	}

	// Group tasks by OID so each object is downloaded and verified once.
	type oidGroup struct {
		size  int64
		tasks []hydrateTask
	}
	groups := map[string]*oidGroup{}
	for _, t := range tasks {
		g := groups[t.ptr.Oid]
		if g == nil {
			g = &oidGroup{size: t.ptr.Size}
			groups[t.ptr.Oid] = g
		}
		if t.ptr.Size != g.size {
			return res, fmt.Errorf("conflicting pointer sizes for object %s", t.ptr.Oid)
		}
		g.tasks = append(g.tasks, t)
	}
	oids := make([]string, 0, len(groups))
	for oid := range groups {
		oids = append(oids, oid)
	}
	sort.Strings(oids)

	// One missing object must not strand hundreds of independent, valid
	// objects. Preserve the first error for CI classification, keep going
	// through the local cache, and bound remote work during a store outage.
	const maxConsecutiveFailures, maxFailures = 3, 8
	var firstFailure error
	var consecutiveFailures, unavailable int
	for _, oid := range oids {
		g := groups[oid]
		localPath := service.LocalObjectPath(gd, oid)
		needDownload := false
		if err := service.VerifyObjectFile(localPath, oid, g.size); err != nil {
			needDownload = true
		} else {
			res.ObjectsPresent++
		}

		if needDownload {
			if opts.DryRun {
				res.WouldDownload++
				logf(fmt.Sprintf("would download %s (%d bytes)", oid, g.size))
			} else {
				if consecutiveFailures >= maxConsecutiveFailures || unavailable >= maxFailures {
					unavailable++
					continue
				}
				err := storeErr
				if err != nil {
					err = fmt.Errorf("object %s missing locally and no pull store is configured: %w", oid, err)
				} else {
					logf(fmt.Sprintf("downloading %s (%d bytes)", oid, g.size))
					err = service.DownloadObject(storeCfg.PullDir, gd, oid, g.size, localPath)
					if err == nil {
						err = service.VerifyObjectFile(localPath, oid, g.size)
					}
				}
				if err != nil {
					if firstFailure == nil {
						firstFailure = err
					}
					consecutiveFailures++
					unavailable++
					logf(fmt.Sprintf("unavailable object %s (%d path(s))", oid, len(g.tasks)))
					continue
				}
				consecutiveFailures = 0
				res.ObjectsDownloaded++
			}
		}

		for _, t := range g.tasks {
			if opts.DryRun {
				res.WouldMaterialize++
				logf(fmt.Sprintf("would materialize %s", t.path))
				continue
			}
			if err := materializeFile(repoRoot, t.path, localPath, t.mode); err != nil {
				return res, err
			}
			res.Materialized++
			logf(fmt.Sprintf("materialized %s", t.path))
		}
	}
	if firstFailure != nil {
		logf(fmt.Sprintf("partial hydration: materialized=%d unresolved_objects=%d", res.Materialized, unavailable))
		return res, firstFailure
	}
	return res, nil
}

func materializeFile(repoRoot, relPath, objectPath, mode string) error {
	dest := filepath.Join(repoRoot, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	perm := os.FileMode(0644)
	if mode == "100755" {
		perm = 0755
	}
	src, err := os.Open(objectPath)
	if err != nil {
		return err
	}
	defer src.Close()
	stat, err := src.Stat()
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.elastic-git-storage-%d.tmp", dest, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	copyErr := func() error {
		n, err := io.Copy(f, src)
		if err != nil {
			return err
		}
		if n != stat.Size() {
			return fmt.Errorf("short copy for %q: wrote %d of %d bytes", relPath, n, stat.Size())
		}
		return nil
	}()
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if err := os.Chmod(tmp, perm); err != nil {
		_ = err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace %q: %w", dest, err)
	}
	return nil
}
