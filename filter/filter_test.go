package filter

import (
	"bufio"
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/sinbad/lfs-folderstore/pointer"
)

const (
	testOid = "3733cd977ff8eb18b987357e22ced99f46097f31ecb239e878ae63760e83e4d5"
	stdPtr  = "version https://git-lfs.github.com/spec/v1\noid sha256:" + testOid + "\nsize 5\n"
	envPtr  = "platform-lfs-pointer v1\noid sha256:" + testOid + "\nsize 5\n"
)

func appendBlock(t *testing.T, buf *bytes.Buffer, payloads ...[]byte) {
	t.Helper()
	w := bufio.NewWriter(buf)
	for _, p := range payloads {
		if err := WriteFrame(w, p); err != nil {
			t.Fatalf("WriteFrame: %v", err)
		}
	}
	if err := WriteFlush(w); err != nil {
		t.Fatalf("WriteFlush: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
}

func TestRewriteReaderStreaming(t *testing.T) {
	var out bytes.Buffer
	if err := RewriteReader(strings.NewReader(stdPtr), &out, RewriteStandardToEnvelope); err != nil {
		t.Fatal(err)
	}
	if out.String() != envPtr {
		t.Fatalf("expected envelope, got %q", out.String())
	}

	out.Reset()
	if err := RewriteReader(strings.NewReader(envPtr), &out, RewriteEnvelopeToStandard); err != nil {
		t.Fatal(err)
	}
	if out.String() != stdPtr {
		t.Fatalf("expected standard pointer, got %q", out.String())
	}

	// Large non-pointer content must stream through unchanged.
	large := bytes.Repeat([]byte("0123456789abcdef"), pointer.MaxSize)
	out.Reset()
	if err := RewriteReader(bytes.NewReader(large), &out, RewriteStandardToEnvelope); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), large) {
		t.Fatalf("large content changed: got %d bytes, want %d", out.Len(), len(large))
	}

	// Non-pointer content passes through unchanged.
	out.Reset()
	if err := RewriteReader(strings.NewReader("HELLO"), &out, RewriteStandardToEnvelope); err != nil {
		t.Fatal(err)
	}
	if out.String() != "HELLO" {
		t.Fatalf("non-pointer content changed: %q", out.String())
	}
}

func TestFilterCapabilitiesDropsDelay(t *testing.T) {
	var in bytes.Buffer
	w := bufio.NewWriter(&in)
	_ = WriteFrame(w, []byte("capability=clean\n"))
	_ = WriteFrame(w, []byte("capability=smudge\n"))
	_ = WriteFrame(w, []byte("capability=delay\n"))
	_ = WriteFlush(w)
	_ = w.Flush()
	frames, err := ReadBlock(bufio.NewReader(&in))
	if err != nil {
		t.Fatal(err)
	}
	filtered := filterCapabilities(frames)
	text := blockText(filtered)
	if strings.Contains(text, "delay") {
		t.Fatalf("delay capability not removed: %q", text)
	}
	if !strings.Contains(text, "capability=clean") || !strings.Contains(text, "capability=smudge") {
		t.Fatalf("clean/smudge capabilities lost: %q", text)
	}
}

func TestProxyWithRealGitLfs(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("git-lfs not installed")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repoDir := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	var input bytes.Buffer
	appendBlock(t, &input, []byte("git-filter-client\n"), []byte("version=2\n"))
	appendBlock(t, &input,
		[]byte("capability=clean\n"),
		[]byte("capability=smudge\n"),
		[]byte("capability=delay\n"),
	)
	// Clean request: HELLO -> standard pointer from git-lfs -> envelope.
	appendBlock(t, &input, []byte("command=clean\n"), []byte("pathname=a.bin\n"))
	appendBlock(t, &input, []byte("HELLO"))
	// Smudge request with an envelope pointer -> standard pointer to git-lfs -> HELLO.
	appendBlock(t, &input, []byte("command=smudge\n"), []byte("pathname=a.bin\n"))
	appendBlock(t, &input, []byte(envPtr))
	// Legacy standard pointer smudge must pass through unchanged.
	appendBlock(t, &input, []byte("command=smudge\n"), []byte("pathname=a.bin\n"))
	appendBlock(t, &input, []byte(stdPtr))

	var out, errOut bytes.Buffer
	if err := runProxyInDir(&input, &out, &errOut, "git-lfs", repoDir); err != nil {
		t.Fatalf("proxy failed: %v (stderr=%s)", err, errOut.String())
	}

	br := bufio.NewReader(&out)
	blocks := make([]string, 0, 12)
	for {
		frames, err := ReadBlock(br)
		if err != nil {
			break
		}
		blocks = append(blocks, blockText(frames))
	}
	// Expected blocks:
	// 0 server hello, 1 caps, 2 status, 3 clean envelope, 4 trailing status,
	// 5 status, 6 smudge HELLO, 7 trailing status,
	// 8 status, 9 standard pointer smudge HELLO, 10 trailing status.
	if len(blocks) < 11 {
		t.Fatalf("expected at least 11 response blocks, got %d: %#v", len(blocks), blocks)
	}
	if !strings.Contains(blocks[0], "version=2") {
		t.Fatalf("bad server hello: %q", blocks[0])
	}
	if strings.Contains(blocks[1], "delay") || !strings.Contains(blocks[1], "smudge") {
		t.Fatalf("bad negotiated capabilities: %q", blocks[1])
	}
	if blocks[2] != "status=success\n" {
		t.Fatalf("clean status: %q", blocks[2])
	}
	if blocks[3] != envPtr {
		t.Fatalf("clean response not enveloped:\n%q", blocks[3])
	}
	if blocks[4] != "status=success\n" {
		t.Fatalf("clean trailing status: %q", blocks[4])
	}
	if blocks[6] != "HELLO" {
		t.Fatalf("smudge envelope response: %q", blocks[6])
	}
	if blocks[9] != "HELLO" {
		t.Fatalf("smudge legacy standard pointer response: %q", blocks[9])
	}
}

func TestPktLineBlockRoundTrip(t *testing.T) {
	var b bytes.Buffer
	appendBlock(t, &b, []byte("command=clean\n"), []byte("pathname=a.bin\n"))
	frames, err := ReadBlock(bufio.NewReader(&b))
	if err != nil {
		t.Fatal(err)
	}
	if got := blockText(frames); got != "command=clean\npathname=a.bin\n" {
		t.Fatalf("unexpected block text: %q", got)
	}
}
