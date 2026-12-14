package repo

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/sinbad/lfs-folderstore/pointer"
)

// TrackedLfsFile is one stage-0 index entry whose path has the
// filter=lfs attribute.
type TrackedLfsFile struct {
	Path     string
	Mode     string
	IndexOid string
}

type indexEntry struct {
	Path  string
	Mode  string
	Oid   string
	Stage int
}

// ListTrackedLfsFiles enumerates index entries via git ls-files and selects
// those whose filter attribute is lfs via git check-attr.
func ListTrackedLfsFiles(repoRoot string) ([]TrackedLfsFile, error) {
	entries, err := listIndexEntries(repoRoot)
	if err != nil {
		return nil, err
	}
	var candidatePaths []string
	for _, e := range entries {
		if e.Mode == "160000" {
			continue // submodule gitlink
		}
		candidatePaths = append(candidatePaths, e.Path)
	}
	if len(candidatePaths) == 0 {
		return nil, nil
	}
	attrs, err := checkFilterAttr(repoRoot, candidatePaths)
	if err != nil {
		return nil, err
	}
	var out []TrackedLfsFile
	for _, e := range entries {
		if e.Mode == "160000" || e.Stage != 0 {
			continue
		}
		if attrs[e.Path] == "lfs" {
			out = append(out, TrackedLfsFile{Path: e.Path, Mode: e.Mode, IndexOid: e.Oid})
		}
	}
	return out, nil
}

func listIndexEntries(repoRoot string) ([]indexEntry, error) {
	out, errBuf, err := gitOutput(repoRoot, nil, "ls-files", "-s", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files -s -z: %w: %s", err, strings.TrimSpace(string(errBuf)))
	}
	var entries []indexEntry
	for _, record := range bytes.Split(out, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		tab := bytes.IndexByte(record, '\t')
		if tab < 0 {
			return nil, fmt.Errorf("unexpected ls-files entry: %q", string(record))
		}
		meta := strings.Fields(string(record[:tab]))
		if len(meta) != 3 {
			return nil, fmt.Errorf("unexpected ls-files metadata: %q", string(record[:tab]))
		}
		stage, err := strconv.Atoi(meta[2])
		if err != nil {
			return nil, fmt.Errorf("invalid ls-files stage %q: %w", meta[2], err)
		}
		entries = append(entries, indexEntry{
			Path:  string(record[tab+1:]),
			Mode:  meta[0],
			Oid:   meta[1],
			Stage: stage,
		})
	}
	return entries, nil
}

func checkFilterAttr(repoRoot string, paths []string) (map[string]string, error) {
	var input bytes.Buffer
	for _, p := range paths {
		input.WriteString(p)
		input.WriteByte(0)
	}
	out, errBuf, err := gitOutput(repoRoot, bytes.NewReader(input.Bytes()), "check-attr", "-z", "--stdin", "filter")
	if err != nil {
		return nil, fmt.Errorf("git check-attr: %w: %s", err, strings.TrimSpace(string(errBuf)))
	}
	fields := bytes.Split(out, []byte{0})
	// Drop trailing empty field after the final NUL.
	if len(fields) > 0 && len(fields[len(fields)-1]) == 0 {
		fields = fields[:len(fields)-1]
	}
	if len(fields)%3 != 0 {
		return nil, fmt.Errorf("unexpected check-attr output field count %d", len(fields))
	}
	result := make(map[string]string, len(fields)/3)
	for i := 0; i < len(fields); i += 3 {
		result[string(fields[i])] = string(fields[i+2])
	}
	return result, nil
}

// BlobInfo is the result of git cat-file --batch-check for one object.
type BlobInfo struct {
	Type string
	Size int64
}

// BatchCheckObjects checks object type and size for the supplied object ids.
// Missing objects are omitted from the returned map.
func BatchCheckObjects(repoRoot string, oids []string) (map[string]BlobInfo, error) {
	if len(oids) == 0 {
		return map[string]BlobInfo{}, nil
	}
	var input bytes.Buffer
	for _, oid := range oids {
		input.WriteString(oid)
		input.WriteByte('\n')
	}
	out, errBuf, err := gitOutput(repoRoot, bytes.NewReader(input.Bytes()), "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch-check: %w: %s", err, strings.TrimSpace(string(errBuf)))
	}
	result := make(map[string]BlobInfo, len(oids))
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == "missing" {
			continue
		}
		if len(fields) != 3 {
			return nil, fmt.Errorf("unexpected cat-file --batch-check line %q", line)
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid object size in %q: %w", line, err)
		}
		result[fields[0]] = BlobInfo{Type: fields[1], Size: size}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// BatchReadBlobs reads blob contents for oids that are <= pointer.MaxSize
// bytes. Larger blobs are skipped (their bytes are drained from the stream).
func BatchReadBlobs(repoRoot string, oids []string) (map[string][]byte, error) {
	if len(oids) == 0 {
		return map[string][]byte{}, nil
	}
	cmd := newGitCmd(repoRoot, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	writeErrCh := make(chan error, 1)
	go func() {
		w := bufio.NewWriter(stdin)
		var werr error
		for _, oid := range oids {
			if _, err := w.WriteString(oid + "\n"); err != nil {
				werr = err
				break
			}
		}
		if werr == nil {
			werr = w.Flush()
		}
		_ = stdin.Close()
		writeErrCh <- werr
	}()

	result := make(map[string][]byte)
	br := bufio.NewReader(stdout)
	for {
		line, err := br.ReadString('\n')
		if err == io.EOF && strings.TrimSpace(line) == "" {
			break
		}
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, fmt.Errorf("read cat-file --batch header: %w", err)
		}
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == "missing" {
			continue
		}
		if len(fields) != 3 {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, fmt.Errorf("unexpected cat-file --batch header %q", line)
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, fmt.Errorf("invalid cat-file --batch size %q", line)
		}
		// Always drain the content plus the trailing LF.
		if size > pointer.MaxSize {
			if _, err := io.CopyN(io.Discard, br, size+1); err != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return nil, err
			}
			continue
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(br, data); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, err
		}
		if _, err := br.ReadByte(); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, fmt.Errorf("consume cat-file trailing newline: %w", err)
		}
		result[fields[0]] = data
	}
	if werr := <-writeErrCh; werr != nil && !errors.Is(werr, os.ErrClosed) {
		// stdin may close early if git exits; only report if wait also fails.
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return result, nil
}
