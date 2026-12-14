package pointer

import (
	"bytes"
	"strings"
	"testing"
)

const (
	testOid = "3733cd977ff8eb18b987357e22ced99f46097f31ecb239e878ae63760e83e4d5"
	stdPtr  = "version https://git-lfs.github.com/spec/v1\noid sha256:" + testOid + "\nsize 5\n"
	envPtr  = "platform-lfs-pointer v1\noid sha256:" + testOid + "\nsize 5\n"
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
	if string(out) != strings.Replace(in, StandardHeader, EnvelopeHeader, 1) {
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
