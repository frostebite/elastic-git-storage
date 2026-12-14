package repo

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/sinbad/lfs-folderstore/pointer"
	"github.com/sinbad/lfs-folderstore/service"
)

// PrePushOptions configures the envelope-aware pre-push uploader.
type PrePushOptions struct {
	RepoPath string
	BaseDir  string
	PushDir  string
	WriteAll bool
	Stdin    io.Reader
	Logger   func(string)
}

// PrePushResult reports what the pre-push scan found and uploaded.
type PrePushResult struct {
	Refs            int
	EnvelopeObjects int
	Uploaded        int
}

// PrePush reads git pre-push ref lines from stdin, scans the commits being
// pushed for envelope pointer blobs, and uploads their LFS objects to the
// configured platform push store after verifying size and SHA-256.
func PrePush(opts PrePushOptions) (PrePushResult, error) {
	var res PrePushResult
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
	in := opts.Stdin
	if in == nil {
		in = os.Stdin
	}

	type refUpdate struct {
		localRef, localSha, remoteRef, remoteSha string
	}
	var updates []refUpdate
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			return res, fmt.Errorf("unexpected pre-push ref line: %q", line)
		}
		if isZeroSHA(fields[1]) {
			continue // deletion
		}
		updates = append(updates, refUpdate{
			localRef:  fields[0],
			localSha:  fields[1],
			remoteRef: fields[2],
			remoteSha: fields[3],
		})
	}
	if err := scanner.Err(); err != nil {
		return res, err
	}
	res.Refs = len(updates)
	if len(updates) == 0 {
		return res, nil
	}

	// Collect candidate objects across all pushed refs.
	oidSet := map[string]bool{}
	var candidateOids []string
	addOid := func(oid string) {
		if oid != "" && !oidSet[oid] {
			oidSet[oid] = true
			candidateOids = append(candidateOids, oid)
		}
	}
	for _, u := range updates {
		oids, err := pushedObjects(repoRoot, u.localSha, u.remoteSha)
		if err != nil {
			return res, err
		}
		for _, oid := range oids {
			addOid(oid)
		}
	}
	if len(candidateOids) == 0 {
		return res, nil
	}

	info, err := BatchCheckObjects(repoRoot, candidateOids)
	if err != nil {
		return res, err
	}
	var smallBlobOids []string
	for _, oid := range candidateOids {
		if bi, ok := info[oid]; ok && bi.Type == "blob" && bi.Size <= pointer.MaxSize {
			smallBlobOids = append(smallBlobOids, oid)
		}
	}
	blobs, err := BatchReadBlobs(repoRoot, smallBlobOids)
	if err != nil {
		return res, err
	}
	envelope := map[string]int64{}
	for _, oid := range smallBlobOids {
		data, ok := blobs[oid]
		if !ok {
			continue
		}
		p, err := pointer.Parse(data)
		if err != nil || p.Format != pointer.FormatEnvelope {
			continue
		}
		envelope[p.Oid] = p.Size
	}
	if len(envelope) == 0 {
		return res, nil
	}
	res.EnvelopeObjects = len(envelope)

	storeCfg, err := ResolveStore(repoRoot, opts.BaseDir, opts.PushDir, opts.WriteAll)
	if err != nil {
		return res, fmt.Errorf("envelope LFS objects found in push but no platform push store is configured: %w", err)
	}

	envelopeOids := make([]string, 0, len(envelope))
	for oid := range envelope {
		envelopeOids = append(envelopeOids, oid)
	}
	sort.Strings(envelopeOids)
	for _, oid := range envelopeOids {
		size := envelope[oid]
		localPath := service.LocalObjectPath(gd, oid)
		if err := service.VerifyObjectFile(localPath, oid, size); err != nil {
			return res, fmt.Errorf("envelope LFS object %s is missing or invalid locally (%s): %w", oid, localPath, err)
		}
		logf(fmt.Sprintf("uploading %s (%d bytes)", oid, size))
		if err := service.StoreObject(storeCfg.PushDir, storeCfg.WriteAll, oid, size, localPath); err != nil {
			return res, err
		}
		res.Uploaded++
	}
	return res, nil
}

func pushedObjects(repoRoot, localSha, remoteSha string) ([]string, error) {
	args := []string{"rev-list", "--objects", localSha}
	if !isZeroSHA(remoteSha) {
		if _, _, err := gitOutput(repoRoot, nil, "cat-file", "-e", remoteSha+"^{commit}"); err == nil {
			args = append(args, "--not", remoteSha)
		} else {
			args = append(args, "--not", "--remotes")
		}
	} else {
		args = append(args, "--not", "--remotes")
	}
	out, errBuf, err := gitOutput(repoRoot, nil, args...)
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(errBuf)))
	}
	var oids []string
	seen := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		// Format: "<oid>" for commits/trees, "<oid> <path>" for blobs.
		oid := line
		if idx := strings.IndexByte(line, ' '); idx >= 0 {
			oid = line[:idx]
		}
		if oid != "" && !seen[oid] {
			seen[oid] = true
			oids = append(oids, oid)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return oids, nil
}
