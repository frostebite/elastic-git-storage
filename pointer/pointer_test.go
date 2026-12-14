package pointer

import (
	"bytes"
	"strings"
	"testing"
)

const (
	testOid = "3733cd977ff8eb18b987357e22ced99f46097f31ecb239e878ae63760e83e4d5"
	stdPtr  = "version https://git-lfs.github.com/spec/v1\noid sha256:" + testOid + "\nsize 5\n"
	envPtr  = "platform-lfs-pointer v2\noid-sha256 " + testOid + "\nsize 5\n"
	envV1   = "platform-lfs-pointer v1\noid sha256:" + testOid + "\nsize 5\n"
)

func TestParseStandardAndEnvelope(t *testing.T) {
	p, err := Parse([]byte(stdPtr))
	if err != nil {
		t.Fatalf("parse standard: %v", err)
	}
	if p.Format != FormatStandard || p.Oid != testOid || p.Size != 5 {
		t.Fatalf("unexpected standard pointer: %+v", p)
	}
	p, err = Parse([]byte(envPtr))
	if err != nil {
		t.Fatalf("parse envelope: %v", err)
	}
	if p.Format != FormatEnvelope || p.Oid != testOid || p.Size != 5 {
		t.Fatalf("unexpected envelope pointer: %+v", p)
	}
}

func TestToEnvelopeAndBack(t *testing.T) {
	out, changed, err := ToEnvelope([]byte(stdPtr))
	if err != nil || !changed {
		t.Fatalf("ToEnvelope: changed=%v err=%v", changed, err)
	}
	if string(out) != envPtr {
		t.Fatalf("unexpected envelope:\n%s", out)
	}
	if bytes.Contains(out, []byte("oid sha256:")) {
		t.Fatalf("envelope must not contain the GitHub-detected oid sha256 line:\n%s", out)
	}
	// Idempotent on an envelope.
	out2, changed2, err := ToEnvelope(out)
	if err != nil || changed2 || !bytes.Equal(out2, out) {
		t.Fatalf("ToEnvelope on envelope should be unchanged: changed=%v err=%v", changed2, err)
	}
	back, changed3, err := ToStandard(out)
	if err != nil || !changed3 {
		t.Fatalf("ToStandard: changed=%v err=%v", changed3, err)
	}
	if string(back) != stdPtr {
		t.Fatalf("unexpected standard roundtrip:\n%s", back)
	}
	// Standard passes through ToStandard unchanged.
	same, changed4, err := ToStandard([]byte(stdPtr))
	if err != nil || changed4 || string(same) != stdPtr {
		t.Fatalf("legacy standard pointer changed by ToStandard")
	}
}

func TestExtensionLinesPreserved(t *testing.T) {
	in := "version https://git-lfs.github.com/spec/v1\next-0-author name\noid sha256:" + testOid + "\nsize 12\n"
	out, changed, err := ToEnvelope([]byte(in))
	if err != nil || !changed {
		t.Fatalf("ToEnvelope: %v changed=%v", err, changed)
	}
	want := "platform-lfs-pointer v2\next-0-author name\noid-sha256 " + testOid + "\nsize 12\n"
	if string(out) != want {
		t.Fatalf("extension lines not preserved:\n%s", out)
	}
}

func TestNonPointerAndMalformedPassThrough(t *testing.T) {
	cases := [][]byte{
		[]byte("HELLO"),
		[]byte("hello world\n"),
		[]byte(""),
		[]byte("version https://git-lfs.github.com/spec/v1\noid sha256:short\nsize 1\n"),
		[]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.ToUpper(testOid) + "\nsize 1\n"),
		[]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + testOid + "\nsize -1\n"),
		[]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + testOid + "\n"),
		[]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + testOid + "\nsize 1\nsize 2\n"),
		[]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + testOid + "\nsize 1\ngarbage\n"),
		bytes.Repeat([]byte("a"), MaxSize+1),
	}
	for i, c := range cases {
		out, changed, err := ToEnvelope(c)
		if err != nil {
			t.Fatalf("case %d: unexpected err: %v", i, err)
		}
		if changed || !bytes.Equal(out, c) {
			t.Fatalf("case %d: expected unchanged pass-through", i)
		}
		out, changed, err = ToStandard(c)
		if err != nil {
			t.Fatalf("case %d: unexpected err: %v", i, err)
		}
		if changed || !bytes.Equal(out, c) {
			t.Fatalf("case %d: expected unchanged pass-through (standard)", i)
		}
	}
}

func TestCRLFAndMissingTrailingNewline(t *testing.T) {
	in := "version https://git-lfs.github.com/spec/v1\r\noid sha256:" + testOid + "\r\nsize 5"
	p, err := Parse([]byte(in))
	if err != nil {
		t.Fatalf("parse CRLF pointer: %v", err)
	}
	if p.Format != FormatStandard || p.Oid != testOid || p.Size != 5 {
		t.Fatalf("unexpected parsed pointer: %+v", p)
	}
	out, changed, err := ToEnvelope([]byte(in))
	if err != nil || !changed {
		t.Fatalf("ToEnvelope CRLF: changed=%v err=%v", changed, err)
	}
	if !IsEnvelope(out) {
		t.Fatalf("converted CRLF pointer is not valid envelope: %q", out)
	}
}

func TestOidValidation(t *testing.T) {
	if !IsValidOid(testOid) {
		t.Fatal("expected valid oid")
	}
	if IsValidOid(strings.ToUpper(testOid)) || IsValidOid(testOid[:63]) || IsValidOid(testOid+"0") {
		t.Fatal("expected invalid oids")
	}
}

func TestLegacyV1EnvelopeIsReadable(t *testing.T) {
	p, err := Parse([]byte(envV1))
	if err != nil {
		t.Fatalf("parse v1 envelope: %v", err)
	}
	if p.Format != FormatEnvelope || p.Oid != testOid || p.Size != 5 {
		t.Fatalf("unexpected v1 envelope: %+v", p)
	}
	back, changed, err := ToStandard([]byte(envV1))
	if err != nil || !changed || string(back) != stdPtr {
		t.Fatalf("v1 envelope -> standard: changed=%v err=%v out=%q", changed, err, back)
	}
	same, changed, err := ToEnvelope([]byte(envV1))
	if err != nil || changed || string(same) != envV1 {
		t.Fatalf("v1 envelope should pass through ToEnvelope unchanged: changed=%v err=%v out=%q", changed, err, same)
	}
}
