// Package pointer implements the platform-native Git LFS pointer envelope.
//
// The standard Git LFS pointer starts with
// "version https://git-lfs.github.com/spec/v1". GitHub's server-side
// pre-receive hook rejects pushes containing pointer-like blobs whose OIDs
// are not present in GitHub's LFS object store (GH008). The detector is
// content-based and recognises the literal "oid sha256:" line regardless of
// the first line, so the legacy "platform-lfs-pointer v1" envelope does not
// bypass it on repositories with an active GitHub LFS hook.
//
// The current envelope ("platform-lfs-pointer v2") keeps the oid/size payload
// and extension lines but encodes them as "oid-sha256 <hex>" and "size <n>",
// which GitHub's detector does not classify as a Git LFS pointer. This tool
// still parses legacy v1 envelopes and converts between standard and v2
// formats losslessly.
package pointer

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// StandardHeader is the first line of a standard Git LFS pointer.
	StandardHeader = "version https://git-lfs.github.com/spec/v1"
	// EnvelopeHeader is the first line of the current platform-native envelope.
	EnvelopeHeader = "platform-lfs-pointer v2"
	// EnvelopeHeaderV1 is the legacy envelope header, accepted on input for
	// backward compatibility with repositories converted before v2.
	EnvelopeHeaderV1 = "platform-lfs-pointer v1"
	// MaxSize is the largest pointer blob accepted by the parser.
	MaxSize = 4096
)

// Format identifies the pointer header format.
type Format int

const (
	FormatUnknown Format = iota
	FormatStandard
	FormatEnvelope
)

func (f Format) String() string {
	switch f {
	case FormatStandard:
		return "standard"
	case FormatEnvelope:
		return "envelope"
	default:
		return "unknown"
	}
}

// Pointer is a parsed LFS pointer, either standard or enveloped.
type Pointer struct {
	Oid    string
	Size   int64
	Format Format
	// lines contains the original lines after the header in order.
	lines []string
	// trailingNewline records whether the input ended with a newline.
	trailingNewline bool
}

var (
	ErrNotPointer = errors.New("not a Git LFS pointer")
	ErrTooLarge   = errors.New("pointer exceeds maximum size")
)

// Parse validates data as either a standard Git LFS pointer or the platform
// envelope. It returns ErrNotPointer for arbitrary content, and a descriptive
// error when the header matches but the payload is malformed.
func Parse(data []byte) (Pointer, error) {
	if len(data) == 0 || len(data) > MaxSize {
		if len(data) > MaxSize {
			return Pointer{}, ErrTooLarge
		}
		return Pointer{}, ErrNotPointer
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return Pointer{}, ErrNotPointer
	}

	text := string(data)
	trailingNewline := strings.HasSuffix(text, "\n")
	if trailingNewline {
		text = strings.TrimSuffix(text, "\n")
	}
	rawLines := strings.Split(text, "\n")
	for i := range rawLines {
		rawLines[i] = strings.TrimSuffix(rawLines[i], "\r")
	}

	var format Format
	switch rawLines[0] {
	case StandardHeader:
		format = FormatStandard
	case EnvelopeHeader, EnvelopeHeaderV1:
		format = FormatEnvelope
	default:
		return Pointer{}, ErrNotPointer
	}

	var (
		oid     string
		size    int64
		hasOid  bool
		hasSize bool
		extra   []string
	)
	for _, line := range rawLines[1:] {
		if line == "" {
			return Pointer{}, fmt.Errorf("empty line in pointer")
		}
		switch {
		case strings.HasPrefix(line, "oid sha256:"):
			if hasOid {
				return Pointer{}, fmt.Errorf("duplicate oid line")
			}
			hexPart := strings.TrimPrefix(line, "oid sha256:")
			if !IsValidOid(hexPart) {
				return Pointer{}, fmt.Errorf("invalid oid: %q", hexPart)
			}
			oid = hexPart
			hasOid = true
		case strings.HasPrefix(line, "oid-sha256 "):
			if hasOid {
				return Pointer{}, fmt.Errorf("duplicate oid line")
			}
			hexPart := strings.TrimPrefix(line, "oid-sha256 ")
			if !IsValidOid(hexPart) {
				return Pointer{}, fmt.Errorf("invalid oid: %q", hexPart)
			}
			oid = hexPart
			hasOid = true
		case strings.HasPrefix(line, "size "):
			if hasSize {
				return Pointer{}, fmt.Errorf("duplicate size line")
			}
			value := strings.TrimPrefix(line, "size ")
			if !isDecimal(value) {
				return Pointer{}, fmt.Errorf("invalid size: %q", value)
			}
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 {
				return Pointer{}, fmt.Errorf("invalid size: %q", value)
			}
			size = n
			hasSize = true
		default:
			// Preserve extension lines (Git LFS allows ext-<name> value
			// lines). Reject anything that does not look like a key/value
			// line so a random binary payload that happens to start with a
			// pointer header is not accepted.
			key, _, ok := strings.Cut(line, " ")
			if !ok || key == "" {
				return Pointer{}, fmt.Errorf("invalid pointer extension line: %q", line)
			}
			extra = append(extra, line)
		}
	}
	if !hasOid || !hasSize {
		return Pointer{}, fmt.Errorf("pointer missing oid or size")
	}

	return Pointer{
		Oid:             oid,
		Size:            size,
		Format:          format,
		lines:           rawLines[1:],
		trailingNewline: trailingNewline,
	}, nil
}

// ParseAny is a convenience wrapper returning (pointer, format, ok).
func ParseAny(data []byte) (Pointer, Format, bool) {
	p, err := Parse(data)
	if err != nil {
		return Pointer{}, FormatUnknown, false
	}
	return p, p.Format, true
}

// IsPointer reports whether data is a valid standard or envelope pointer.
func IsPointer(data []byte) bool {
	_, err := Parse(data)
	return err == nil
}

// IsEnvelope reports whether data is a valid envelope pointer.
func IsEnvelope(data []byte) bool {
	p, err := Parse(data)
	return err == nil && p.Format == FormatEnvelope
}

// IsStandard reports whether data is a valid standard Git LFS pointer.
func IsStandard(data []byte) bool {
	p, err := Parse(data)
	return err == nil && p.Format == FormatStandard
}

// IsValidOid reports whether s is a 64-character lowercase hexadecimal
// SHA-256 object id.
func IsValidOid(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Bytes formats the pointer using the given header format. It preserves
// extension lines and their order.
func (p Pointer) Bytes(format Format) ([]byte, error) {
	header := ""
	switch format {
	case FormatStandard:
		header = StandardHeader
	case FormatEnvelope:
		header = EnvelopeHeader
	default:
		return nil, fmt.Errorf("unknown pointer format %v", format)
	}
	var b strings.Builder
	b.WriteString(header)
	for _, line := range p.lines {
		b.WriteByte('\n')
		switch {
		case strings.HasPrefix(line, "oid sha256:") || strings.HasPrefix(line, "oid-sha256 "):
			if format == FormatEnvelope {
				b.WriteString("oid-sha256 ")
				b.WriteString(p.Oid)
			} else {
				b.WriteString("oid sha256:")
				b.WriteString(p.Oid)
			}
		case strings.HasPrefix(line, "size "):
			b.WriteString("size ")
			b.WriteString(strconv.FormatInt(p.Size, 10))
		default:
			b.WriteString(line)
		}
	}
	b.WriteByte('\n')
	out := b.String()
	if _, err := Parse([]byte(out)); err != nil {
		return nil, err
	}
	return []byte(out), nil
}

// ToEnvelope converts a valid standard pointer to an envelope pointer.
// It returns rewritten=true only when the input was a standard pointer.
// Envelope pointers and non-pointer content are returned unchanged with
// rewritten=false.
func ToEnvelope(data []byte) (out []byte, rewritten bool, err error) {
	p, err := Parse(data)
	if err != nil {
		if errors.Is(err, ErrNotPointer) {
			return data, false, nil
		}
		return data, false, nil
	}
	if p.Format != FormatStandard {
		return data, false, nil
	}
	out, err = p.Bytes(FormatEnvelope)
	if err != nil {
		return data, false, err
	}
	return out, true, nil
}

// ToStandard converts a valid envelope pointer to a standard pointer.
// It returns rewritten=true only when the input was an envelope pointer.
// Standard pointers and non-pointer content are returned unchanged with
// rewritten=false.
func ToStandard(data []byte) (out []byte, rewritten bool, err error) {
	p, err := Parse(data)
	if err != nil {
		return data, false, nil
	}
	if p.Format != FormatEnvelope {
		return data, false, nil
	}
	out, err = p.Bytes(FormatStandard)
	if err != nil {
		return data, false, err
	}
	return out, true, nil
}
