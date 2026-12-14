package filter

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/sinbad/lfs-folderstore/pointer"
	"github.com/sinbad/lfs-folderstore/util"
)

// RewriteFunc rewrites a content payload. The returned changed flag tells the
// proxy whether the bytes differ from the input; when false the original
// packet frames are forwarded verbatim.
type RewriteFunc func([]byte) (out []byte, changed bool)

// RewriteStandardToEnvelope converts a standard Git LFS pointer to the
// platform envelope. Non-pointer content and envelopes pass through.
func RewriteStandardToEnvelope(data []byte) ([]byte, bool) {
	out, changed, err := pointer.ToEnvelope(data)
	if err != nil || !changed {
		return data, false
	}
	return out, true
}

// RewriteEnvelopeToStandard converts a platform envelope pointer to the
// standard Git LFS pointer. Standard pointers and non-pointer content pass
// through.
func RewriteEnvelopeToStandard(data []byte) ([]byte, bool) {
	out, changed, err := pointer.ToStandard(data)
	if err != nil || !changed {
		return data, false
	}
	return out, true
}

// DefaultGitLfsPath returns the git-lfs executable to proxy.
func DefaultGitLfsPath() string {
	if v := strings.TrimSpace(os.Getenv("ELASTIC_GIT_STORAGE_GIT_LFS")); v != "" {
		return v
	}
	return "git-lfs"
}

// RunProxy starts a single git-lfs filter-process child and proxies the Git
// filter-process protocol between gitIn/gitOut and the child, rewriting only
// pointer payloads (clean standard -> envelope, smudge envelope -> standard).
func RunProxy(gitIn io.Reader, gitOut io.Writer, gitErr io.Writer, gitLfsPath string) error {
	return runProxyInDir(gitIn, gitOut, gitErr, gitLfsPath, "")
}

func runProxyInDir(gitIn io.Reader, gitOut io.Writer, gitErr io.Writer, gitLfsPath, dir string) error {
	if gitErr == nil {
		gitErr = os.Stderr
	}
	if strings.TrimSpace(gitLfsPath) == "" {
		gitLfsPath = DefaultGitLfsPath()
	}

	cmd := util.NewCmd(gitLfsPath, "filter-process")
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stderr = gitErr
	childIn, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("create git-lfs stdin pipe: %w", err)
	}
	childOut, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("create git-lfs stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s filter-process: %w", gitLfsPath, err)
	}

	proxyErr := proxyStreams(bufio.NewReader(gitIn), bufio.NewWriter(gitOut), bufio.NewReader(childOut), bufio.NewWriter(childIn))
	_ = childIn.Close()
	if proxyErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if proxyErr != nil {
		return proxyErr
	}
	if waitErr != nil {
		return fmt.Errorf("%s filter-process exited: %w", gitLfsPath, waitErr)
	}
	return nil
}

func proxyStreams(gitIn *bufio.Reader, gitOut *bufio.Writer, childOut *bufio.Reader, childIn *bufio.Writer) error {
	// Handshake: client hello/version then server hello/version.
	if err := forwardBlock(gitIn, childIn, false); err != nil {
		return fmt.Errorf("handshake to git-lfs: %w", err)
	}
	if err := flush(childIn); err != nil {
		return err
	}
	serverHello, err := ReadBlock(childOut)
	if err != nil {
		return fmt.Errorf("handshake from git-lfs: %w", err)
	}
	if err := writeBlockRaw(gitOut, serverHello); err != nil {
		return err
	}
	if err := flush(gitOut); err != nil {
		return err
	}
	if !strings.Contains(blockText(serverHello), "version=2") {
		return fmt.Errorf("unsupported git-lfs filter-process protocol: %q", strings.TrimSpace(blockText(serverHello)))
	}

	// Capability negotiation. Drop delay in both directions: the proxy is
	// strictly lock-step and cannot service delayed responses.
	if err := forwardBlock(gitIn, childIn, true); err != nil {
		return fmt.Errorf("capabilities to git-lfs: %w", err)
	}
	if err := flush(childIn); err != nil {
		return err
	}
	caps, err := ReadBlock(childOut)
	if err != nil {
		return fmt.Errorf("capabilities from git-lfs: %w", err)
	}
	caps = filterCapabilities(caps)
	if err := writeBlockRaw(gitOut, caps); err != nil {
		return err
	}
	if err := flush(gitOut); err != nil {
		return err
	}

	for {
		header, err := ReadBlock(gitIn)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("read command header: %w", err)
		}
		headerText := blockText(header)
		if err := writeBlockRaw(childIn, header); err != nil {
			return err
		}
		if err := flush(childIn); err != nil {
			return err
		}

		status, err := ReadBlock(childOut)
		if err != nil {
			return fmt.Errorf("read command status: %w", err)
		}
		if err := writeBlockRaw(gitOut, status); err != nil {
			return err
		}
		if err := flush(gitOut); err != nil {
			return err
		}
		statusText := blockText(status)
		if !strings.Contains(statusText, "status=success") {
			// Error/delayed statuses terminate this command; Git will either
			// report the failure or send the next command.
			continue
		}

		var inRewrite, outRewrite RewriteFunc
		switch {
		case containsLine(headerText, "command=clean"):
			// git-lfs receives raw worktree content and returns a standard
			// pointer; the proxy envelopes that response for the index.
			outRewrite = RewriteStandardToEnvelope
		case containsLine(headerText, "command=smudge"):
			// The index/envelope pointer is converted back to a standard
			// pointer before git-lfs materializes the object.
			inRewrite = RewriteEnvelopeToStandard
		default:
			// No content exchange for unknown commands; any response was
			// already forwarded above.
			continue
		}

		if err := proxyContentBlock(gitIn, childIn, inRewrite); err != nil {
			return fmt.Errorf("request content proxy: %w", err)
		}
		if err := flush(childIn); err != nil {
			return err
		}

		if err := proxyContentBlock(childOut, gitOut, outRewrite); err != nil {
			return fmt.Errorf("response content proxy: %w", err)
		}
		if err := flush(gitOut); err != nil {
			return err
		}
		// git-lfs sends a trailing status block after the response content.
		trailingStatus, err := ReadBlock(childOut)
		if err != nil {
			return fmt.Errorf("read trailing status: %w", err)
		}
		if err := writeBlockRaw(gitOut, trailingStatus); err != nil {
			return err
		}
		if err := flush(gitOut); err != nil {
			return err
		}
	}
}

func flush(w *bufio.Writer) error {
	return w.Flush()
}

// forwardBlock reads one block from src, optionally stripping the delay
// capability, and writes it to dst (without flushing dst).
func forwardBlock(src *bufio.Reader, dst *bufio.Writer, filterCaps bool) error {
	frames, err := ReadBlock(src)
	if err != nil {
		return err
	}
	if filterCaps {
		frames = filterCapabilities(frames)
	}
	return writeBlockRaw(dst, frames)
}

func filterCapabilities(frames []Frame) []Frame {
	var out []Frame
	for _, f := range frames {
		if f.Kind != kindData {
			out = append(out, f)
			continue
		}
		lines := strings.SplitAfter(string(f.Payload), "\n")
		var kept []byte
		for _, line := range lines {
			if line == "" {
				continue
			}
			trimmed := strings.TrimSuffix(line, "\n")
			trimmed = strings.TrimSuffix(trimmed, "\r")
			if trimmed == "capability=delay" {
				continue
			}
			kept = append(kept, []byte(line)...)
		}
		if len(kept) == 0 {
			continue
		}
		out = append(out, Frame{Kind: kindData, Payload: kept, Raw: encodeFrameRaw(kept)})
	}
	return out
}

func encodeFrameRaw(payload []byte) []byte {
	raw := make([]byte, 4+len(payload))
	copy(raw[4:], payload)
	for i, b := range []byte(fmt.Sprintf("%04x", len(payload)+4)) {
		raw[i] = b
	}
	return raw
}

func containsLine(text, want string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSuffix(line, "\r") == want {
			return true
		}
	}
	return false
}

// proxyContentBlock reads one content block (packet frames until flush) from
// src, applies rewrite when the total payload is small enough to be a pointer,
// and writes the result to dst including the terminating flush.
func proxyContentBlock(src *bufio.Reader, dst *bufio.Writer, rewrite RewriteFunc) error {
	var buffered []Frame
	var data []byte
	exceeded := false

	for {
		f, err := readFrameAllowSpecial(src)
		if err != nil {
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		if f.Kind == kindFlush {
			break
		}

		if exceeded {
			if err := writeRawFrame(dst, f); err != nil {
				return err
			}
			continue
		}

		buffered = append(buffered, f)
		if f.Kind == kindData {
			data = append(data, f.Payload...)
			if len(data) > pointer.MaxSize {
				exceeded = true
				for _, bf := range buffered {
					if err := writeRawFrame(dst, bf); err != nil {
						return err
					}
				}
				buffered = nil
				data = nil
			}
		} else {
			// Special control frames cannot be rewritten; fall back to raw
			// pass-through for the rest of the block.
			exceeded = true
			for _, bf := range buffered {
				if err := writeRawFrame(dst, bf); err != nil {
					return err
				}
			}
			buffered = nil
			data = nil
		}
	}

	if !exceeded && rewrite != nil && len(data) <= pointer.MaxSize {
		out, changed := rewrite(data)
		if changed {
			return writeBlockPayload(dst, out)
		}
	}
	if err := writeBlockRaw(dst, buffered); err != nil {
		return err
	}
	return nil
}

// RewriteReader applies rewrite to a one-shot filter stream. Only payloads up
// to pointer.MaxSize are inspected; larger inputs are streamed through
// unchanged so arbitrarily large files can use the clean/smudge commands.
func RewriteReader(r io.Reader, w io.Writer, rewrite RewriteFunc) error {
	buf := make([]byte, pointer.MaxSize+1)
	n, err := io.ReadFull(r, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return err
	}
	if n > pointer.MaxSize {
		if _, werr := w.Write(buf[:n]); werr != nil {
			return werr
		}
		_, werr := io.Copy(w, r)
		return werr
	}
	data := buf[:n]
	if rewrite != nil {
		if out, changed := rewrite(data); changed {
			data = out
		}
	}
	if len(data) > 0 {
		if _, werr := w.Write(data); werr != nil {
			return werr
		}
	}
	return nil
}
