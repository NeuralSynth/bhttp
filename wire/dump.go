package wire

import (
	"fmt"
	"io"
	"strings"
)

// Dump writes a human-readable hexdump of one frame to w. dir is a short
// prefix such as ">>" (sent) or "<<" (received). The first line decodes the
// header, the second summarises the payload, then the raw octets follow in
// xxd style: offset, 16 hex octets split 8/8, and an ASCII gutter.
func Dump(w io.Writer, dir string, f *Frame) {
	var flags []string
	if f.EndStream() {
		flags = append(flags, "END_STREAM")
	}
	flagStr := ""
	if len(flags) > 0 {
		flagStr = " (" + strings.Join(flags, "|") + ")"
	}
	fmt.Fprintf(w, "%s %s  length=%d type=0x%02x flags=0x%02x%s request-id=%d\n",
		dir, TypeName(f.Type), len(f.Payload), f.Type, f.Flags, flagStr, f.ReqID)
	if s := Summarize(f); s != "" {
		for _, line := range strings.Split(s, "\n") {
			fmt.Fprintf(w, "%s   %s\n", dir, line)
		}
	}
	b := f.Bytes()
	for off := 0; off < len(b); off += 16 {
		end := off + 16
		if end > len(b) {
			end = len(b)
		}
		chunk := b[off:end]
		var hexs, asc strings.Builder
		for i := 0; i < 16; i++ {
			if i == 8 {
				hexs.WriteByte(' ')
			}
			if i < len(chunk) {
				fmt.Fprintf(&hexs, "%02x ", chunk[i])
			} else {
				hexs.WriteString("   ")
			}
		}
		for _, c := range chunk {
			if c >= 0x20 && c < 0x7f {
				asc.WriteByte(c)
			} else {
				asc.WriteByte('.')
			}
		}
		fmt.Fprintf(w, "%s %08x  %s |%s|\n", dir, off, hexs.String(), asc.String())
	}
	fmt.Fprintln(w, dir)
}

// Summarize decodes a frame's payload for display, best effort.
func Summarize(f *Frame) string {
	switch f.Type {
	case TypeRequest:
		r, err := ParseRequest(f.Payload)
		if err != nil {
			return "cannot decode: " + err.Error()
		}
		lines := []string{fmt.Sprintf("%s %s", MethodName(r.Method), r.Path)}
		for _, h := range r.Fields {
			lines = append(lines, fmt.Sprintf("%s: %s", h.Name, h.Value))
		}
		return strings.Join(lines, "\n")
	case TypeResponse:
		r, err := ParseResponse(f.Payload)
		if err != nil {
			return "cannot decode: " + err.Error()
		}
		lines := []string{fmt.Sprintf("%d %s", r.Status, StatusText(r.Status))}
		for _, h := range r.Fields {
			lines = append(lines, fmt.Sprintf("%s: %s", h.Name, h.Value))
		}
		return strings.Join(lines, "\n")
	case TypeData:
		return fmt.Sprintf("%d body octets", len(f.Payload))
	}
	return fmt.Sprintf("unknown type, %d octets skipped", len(f.Payload))
}
