package service

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/pierrec/lz4/v4"

	"github.com/sinbad/lfs-folderstore/util"
)

// LocalObjectPath returns the git-lfs object store path for oid under the
// repository's common git directory (shared by all linked worktrees).
func LocalObjectPath(commonGitDir, oid string) string {
	return filepath.Join(commonGitDir, "lfs", "objects", oid[0:2], oid[2:4], oid)
}

// VerifyObjectFile checks a local object file's size and SHA-256 against the
// pointer metadata.
func VerifyObjectFile(path, oid string, expectedSize int64) error {
	stat, err := os.Stat(path)
	if err != nil {
		return err
	}
	if stat.Size() != expectedSize {
		return fmt.Errorf("size mismatch for %s: expected %d, got %d", oid, expectedSize, stat.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != oid {
		return fmt.Errorf("sha256 mismatch for %s: got %s", oid, got)
	}
	return nil
}

// StoreObject uploads one object to the configured push providers without
// emitting git-lfs custom-transfer protocol messages. It is used by the
// envelope-aware pre-push uploader and hydration tooling.
func StoreObject(pushBaseDir string, writeAll bool, oid string, size int64, fromPath string) error {
	dirs := splitBaseDirs(pushBaseDir)
	if len(dirs) == 0 {
		return fmt.Errorf("no push provider configured")
	}
	statFrom, err := os.Stat(fromPath)
	if err != nil {
		return fmt.Errorf("cannot stat %q: %w", fromPath, err)
	}
	if size >= 0 && statFrom.Size() != size {
		return fmt.Errorf("object %s size mismatch: pointer %d, local %d", oid, size, statFrom.Size())
	}
	// Reuse storeToDir/storeUsingScript with silent mode; they only need
	// buffered writers for diagnostic lines, which go to io.Discard here.
	discard := bufio.NewWriter(io.Discard)
	errWriter := bufio.NewWriter(io.Discard)

	if writeAll {
		anySuccess := false
		var lastErr error
		for _, d := range dirs {
			var err error
			if d.script {
				err = storeUsingScript(d.path, d.compression, oid, statFrom, fromPath, true, discard, errWriter)
			} else {
				err = storeToDir(d.path, d.compression, oid, statFrom, fromPath, true, discard, errWriter)
			}
			if err != nil {
				lastErr = err
			} else {
				anySuccess = true
			}
		}
		if !anySuccess {
			return fmt.Errorf("unable to store %s to any destination: %w", oid, lastErr)
		}
		return nil
	}

	var lastErr error
	for _, d := range dirs {
		var err error
		if d.script {
			err = storeUsingScript(d.path, d.compression, oid, statFrom, fromPath, true, discard, errWriter)
		} else {
			err = storeToDir(d.path, d.compression, oid, statFrom, fromPath, true, discard, errWriter)
		}
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return fmt.Errorf("unable to store %s: %w", oid, lastErr)
}

// DownloadObject fetches an object from the configured pull providers into
// finalDest, verifying its size and SHA-256 before atomically renaming it into
// place. Existing finalDest is left untouched on failure.
func DownloadObject(pullBaseDir, gitDir, oid string, expectedSize int64, finalDest string) error {
	dirs := splitBaseDirs(pullBaseDir)
	if len(dirs) == 0 {
		return fmt.Errorf("no pull provider configured")
	}
	if err := os.MkdirAll(filepath.Dir(finalDest), 0755); err != nil {
		return err
	}
	tmpPath := fmt.Sprintf("%s.partial-%d", finalDest, os.Getpid())
	var lastErr error
	for _, d := range dirs {
		_ = os.Remove(tmpPath)
		err := downloadProviderToFile(d, gitDir, oid, expectedSize, tmpPath)
		if err == nil {
			err = VerifyObjectFile(tmpPath, oid, expectedSize)
		}
		if err != nil {
			_ = os.Remove(tmpPath)
			lastErr = err
			continue
		}
		if err := os.Rename(tmpPath, finalDest); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("move downloaded object into place: %w", err)
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("object not found")
	}
	return fmt.Errorf("unable to download %s from %d provider(s): %w", oid, len(dirs), lastErr)
}

func downloadProviderToFile(d baseDirConfig, gitDir, oid string, expectedSize int64, dest string) error {
	if d.script {
		return downloadFromScript(d.path, gitDir, oid, expectedSize, d.compression, dest)
	}
	if util.IsRclonePath(d.path) {
		return downloadFromRclone(d.path, d.compression, oid, dest)
	}
	return downloadFromLocalDir(d.path, d.compression, oid, dest)
}

func createDestFile(dest string) (*os.File, error) {
	return os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
}

func copyReaderToDest(r io.Reader, dest string) error {
	f, err := createDestFile(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func downloadFromLocalDir(dir, compression, oid, dest string) error {
	filePath := storagePath(dir, oid)
	switch compression {
	case "zip":
		zr, err := zip.OpenReader(filePath + ".zip")
		if err != nil {
			return err
		}
		defer zr.Close()
		if len(zr.File) == 0 {
			return fmt.Errorf("zip file empty")
		}
		rc, err := zr.File[0].Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		return copyReaderToDest(rc, dest)
	case "lz4":
		f, err := os.Open(filePath + ".lz4")
		if err != nil {
			return err
		}
		defer f.Close()
		return copyReaderToDest(lz4.NewReader(f), dest)
	default:
		f, err := os.Open(filePath)
		if err != nil {
			return err
		}
		defer f.Close()
		return copyReaderToDest(f, dest)
	}
}

func downloadFromRclone(base, compression, oid, dest string) error {
	remote := storagePath(base, oid)
	switch compression {
	case "zip":
		data, err := catRclone(remote + ".zip")
		if err != nil {
			return err
		}
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return err
		}
		if len(zr.File) == 0 {
			return fmt.Errorf("zip file empty")
		}
		rc, err := zr.File[0].Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		return copyReaderToDest(rc, dest)
	case "lz4":
		cmd := util.NewCmd("rclone", "cat", remote+".lz4")
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			return err
		}
		err = copyReaderToDest(lz4.NewReader(pipe), dest)
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return fmt.Errorf("rclone lz4 download failed: %w %s", err, stderr.String())
		}
		if err := cmd.Wait(); err != nil {
			return fmt.Errorf("rclone cat failed: %w %s", err, stderr.String())
		}
		return nil
	default:
		cmd := util.NewCmd("rclone", "cat", remote)
		f, err := createDestFile(dest)
		if err != nil {
			return err
		}
		var stderr bytes.Buffer
		cmd.Stdout = f
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		closeErr := f.Close()
		if runErr != nil {
			return fmt.Errorf("rclone cat failed: %w %s", runErr, stderr.String())
		}
		return closeErr
	}
}

func downloadFromScript(script, gitDir, oid string, size int64, compression, dest string) error {
	tmpDir := filepath.Join(gitDir, "lfs", "tmp")
	if err := os.MkdirAll(tmpDir, os.ModePerm); err != nil {
		return err
	}
	tmpPath := filepath.Join(tmpDir, fmt.Sprintf("%s.fetch-%d.tmp", oid, os.Getpid()))
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)
	env := map[string]string{
		"OID":  oid,
		"DEST": tmpPath,
		"SIZE": fmt.Sprintf("%d", size),
	}
	if compression != "" {
		env["COMPRESSION"] = compression
	}
	if err := runScript(script, env); err != nil {
		return err
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		return err
	}
	defer f.Close()
	return copyReaderToDest(f, dest)
}
