package filter

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
)

const (
	// maxPacketPayload is the largest pkt-line payload Git permits
	// (65520 total bytes including the 4-byte length prefix).
	maxPacketPayload = 65520 - 4

	kindData    = 0
	kindSpecial = 1
	kindFlush   = 2
)

// Frame is one pkt-line frame. Kind values: 0 = data payload, 1 = special
// control packet (0001 delim, 0002 response-end), 2 = flush packet (0000).
type Frame struct {
	Kind    int
	Payload []byte
	Raw     []byte
}

// ReadFrame reads a single pkt-line frame from r.
func ReadFrame(r *bufio.Reader) (Frame, error) {
	return readFrameAllowSpecial(r)
}

func readFrameAllowSpecial(r *bufio.Reader) (Frame, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	n, err := strconv.ParseInt(string(hdr[:]), 16, 32)
	if err != nil {
		return Frame{}, fmt.Errorf("invalid pkt-line length %q: %w", string(hdr[:]), err)
	}
	switch n {
	case 0:
		return Frame{Kind: kindFlush, Raw: append([]byte(nil), hdr[:]...)}, nil
	case 1, 2:
		return Frame{Kind: kindSpecial, Payload: append([]byte(nil), hdr[:]...), Raw: append([]byte(nil), hdr[:]...)}, nil
	}
	if n < 4 || n > 65520 {
		return Frame{}, fmt.Errorf("invalid pkt-line length %d", n)
	}
	raw := make([]byte, n)
	copy(raw[:4], hdr[:])
	if _, err := io.ReadFull(r, raw[4:]); err != nil {
		return Frame{}, err
	}
	return Frame{Kind: kindData, Payload: raw[4:], Raw: raw}, nil
}

// ReadBlock reads frames up to and including the terminating flush. Control
// frames before the flush are preserved in the returned slice so callers can
// forward them unchanged.
func ReadBlock(r *bufio.Reader) ([]Frame, error) {
	var frames []Frame
	for {
		f, err := readFrameAllowSpecial(r)
		if err != nil {
			if len(frames) == 0 {
				return nil, err
			}
			return frames, err
		}
		if f.Kind == kindFlush {
			return frames, nil
		}
		frames = append(frames, f)
	}
}

// WriteFrame writes a data pkt-line.
func WriteFrame(w *bufio.Writer, payload []byte) error {
	if len(payload) > maxPacketPayload {
		return fmt.Errorf("payload too large for pkt-line: %d", len(payload))
	}
	if _, err := fmt.Fprintf(w, "%04x", len(payload)+4); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// WriteFlush writes the pkt-line flush packet.
func WriteFlush(w *bufio.Writer) error {
	_, err := w.WriteString("0000")
	return err
}

// writeRawFrame writes a previously read frame verbatim.
func writeRawFrame(w *bufio.Writer, f Frame) error {
	if f.Kind == kindFlush {
		return WriteFlush(w)
	}
	_, err := w.Write(f.Raw)
	return err
}

// writeBlockRaw forwards frames verbatim followed by a flush.
func writeBlockRaw(w *bufio.Writer, frames []Frame) error {
	for _, f := range frames {
		if f.Kind == kindFlush {
			continue
		}
		if err := writeRawFrame(w, f); err != nil {
			return err
		}
	}
	return WriteFlush(w)
}

// writeBlockPayload writes a single logical payload split into pkt-line
// frames followed by a flush.
func writeBlockPayload(w *bufio.Writer, payload []byte) error {
	for len(payload) > 0 {
		n := len(payload)
		if n > maxPacketPayload {
			n = maxPacketPayload
		}
		if err := WriteFrame(w, payload[:n]); err != nil {
			return err
		}
		payload = payload[n:]
	}
	return WriteFlush(w)
}

// blockText concatenates all data frame payloads in a block.
func blockText(frames []Frame) string {
	var b []byte
	for _, f := range frames {
		if f.Kind == kindData {
			b = append(b, f.Payload...)
		}
	}
	return string(b)
}
