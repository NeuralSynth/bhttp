// Package wire implements the frame layer of BHTTP/1, the binary HTTP
// protocol described in SPEC.md. Every multi-octet integer on the wire is
// big-endian (network byte order).
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// HeaderLen is the size of the fixed frame header in octets.
	HeaderLen = 8
	// MaxPayload is the largest payload a version-1 receiver must accept.
	// The Length field can express up to 16 MiB; version 1 uses 16 KiB, the
	// same default HTTP/2 chose, so a peer can never force a large buffer.
	MaxPayload = 16384
	// MaxReqID is the largest Request-ID (24 bits).
	MaxReqID = 1<<24 - 1
)

// Frame types. Any value not listed here is unknown and MUST be skipped.
const (
	TypeRequest  uint8 = 0x01
	TypeResponse uint8 = 0x02
	TypeData     uint8 = 0x03
)

// Flags. Undefined bits MUST be ignored by receivers.
const FlagEndStream uint8 = 0x01

// Methods carried in the first octet of a REQUEST payload.
const (
	MethodGet  uint8 = 0x01
	MethodHead uint8 = 0x02
)

var (
	// ErrFrameTooLarge is returned by ReadFrame when the Length field exceeds
	// MaxPayload. The header has been consumed, the payload has not, and the
	// connection can no longer be trusted.
	ErrFrameTooLarge = errors.New("frame length exceeds MaxPayload")
	// ErrMalformed wraps every payload-level parse error.
	ErrMalformed = errors.New("malformed payload")
)

// Frame is one unit on the wire: an 8-octet header followed by Payload.
type Frame struct {
	Type    uint8
	Flags   uint8
	ReqID   uint32 // only the low 24 bits are carried
	Payload []byte
}

// EndStream reports whether the END_STREAM flag is set.
func (f *Frame) EndStream() bool { return f.Flags&FlagEndStream != 0 }

// Bytes returns the frame exactly as it appears on the wire.
func (f *Frame) Bytes() []byte {
	n := len(f.Payload)
	b := make([]byte, HeaderLen, HeaderLen+n)
	b[0], b[1], b[2] = byte(n>>16), byte(n>>8), byte(n)
	b[3] = f.Type
	b[4] = f.Flags
	b[5], b[6], b[7] = byte(f.ReqID>>16), byte(f.ReqID>>8), byte(f.ReqID)
	return append(b, f.Payload...)
}

// WriteFrame writes one frame to w.
func WriteFrame(w io.Writer, f *Frame) error {
	if len(f.Payload) > MaxPayload {
		return ErrFrameTooLarge
	}
	_, err := w.Write(f.Bytes())
	return err
}

// ReadFrame reads exactly one frame from r. io.EOF is returned only when the
// stream ends cleanly between frames; a stream that ends inside a frame
// yields io.ErrUnexpectedEOF. On ErrFrameTooLarge the returned frame carries
// the parsed header (for error reporting) and a nil payload.
func ReadFrame(r io.Reader) (*Frame, error) {
	var h [HeaderLen]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err // io.EOF here means a clean end between frames
	}
	n := int(h[0])<<16 | int(h[1])<<8 | int(h[2])
	f := &Frame{
		Type:  h[3],
		Flags: h[4],
		ReqID: uint32(h[5])<<16 | uint32(h[6])<<8 | uint32(h[7]),
	}
	if n > MaxPayload {
		return f, ErrFrameTooLarge
	}
	f.Payload = make([]byte, n)
	if _, err := io.ReadFull(r, f.Payload); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return f, nil
}

// ---------------------------------------------------------------------------
// Header block
// ---------------------------------------------------------------------------

// Field is one header name/value pair.
type Field struct {
	Name  string
	Value string
}

// StaticTable numbers the ten header names version 1 actually sends.
// Index 0 means "a literal name follows".
var StaticTable = [...]string{
	0:  "",
	1:  "host",
	2:  "user-agent",
	3:  "accept",
	4:  "accept-encoding",
	5:  "content-type",
	6:  "content-length",
	7:  "server",
	8:  "date",
	9:  "last-modified",
	10: "etag",
}

// StaticIndex returns the static-table code for a lowercase name, or 0.
func StaticIndex(name string) uint8 {
	for i := 1; i < len(StaticTable); i++ {
		if StaticTable[i] == name {
			return uint8(i)
		}
	}
	return 0
}

// Get returns the value of the first field named name (case-insensitive).
func Get(fields []Field, name string) string {
	name = strings.ToLower(name)
	for _, f := range fields {
		if strings.ToLower(f.Name) == name {
			return f.Value
		}
	}
	return ""
}

func appendFields(b []byte, fields []Field) ([]byte, error) {
	if len(fields) > 255 {
		return nil, fmt.Errorf("%w: more than 255 header fields", ErrMalformed)
	}
	b = append(b, byte(len(fields)))
	for _, f := range fields {
		name := strings.ToLower(f.Name)
		if idx := StaticIndex(name); idx != 0 {
			b = append(b, idx)
		} else {
			if len(name) == 0 || len(name) > 255 {
				return nil, fmt.Errorf("%w: header name length %d out of range", ErrMalformed, len(name))
			}
			b = append(b, 0, byte(len(name)))
			b = append(b, name...)
		}
		if len(f.Value) > 65535 {
			return nil, fmt.Errorf("%w: header value longer than 65535", ErrMalformed)
		}
		b = binary.BigEndian.AppendUint16(b, uint16(len(f.Value)))
		b = append(b, f.Value...)
	}
	return b, nil
}

// parseFields decodes a header block and returns the fields plus any
// trailing octets, which callers MUST ignore (room for version 2).
func parseFields(b []byte) ([]Field, []byte, error) {
	if len(b) < 1 {
		return nil, nil, fmt.Errorf("%w: missing header count", ErrMalformed)
	}
	count := int(b[0])
	b = b[1:]
	fields := make([]Field, 0, count)
	for i := 0; i < count; i++ {
		if len(b) < 1 {
			return nil, nil, fmt.Errorf("%w: header %d truncated", ErrMalformed, i)
		}
		code := b[0]
		b = b[1:]
		var name string
		switch {
		case code == 0:
			if len(b) < 1 {
				return nil, nil, fmt.Errorf("%w: header %d literal name length missing", ErrMalformed, i)
			}
			n := int(b[0])
			b = b[1:]
			if n == 0 || len(b) < n {
				return nil, nil, fmt.Errorf("%w: header %d literal name truncated", ErrMalformed, i)
			}
			name = string(b[:n])
			b = b[n:]
		case int(code) < len(StaticTable):
			name = StaticTable[code]
		default:
			return nil, nil, fmt.Errorf("%w: header %d uses unknown static code %d", ErrMalformed, i, code)
		}
		if len(b) < 2 {
			return nil, nil, fmt.Errorf("%w: header %d value length missing", ErrMalformed, i)
		}
		vn := int(binary.BigEndian.Uint16(b))
		b = b[2:]
		if len(b) < vn {
			return nil, nil, fmt.Errorf("%w: header %d value truncated", ErrMalformed, i)
		}
		fields = append(fields, Field{Name: name, Value: string(b[:vn])})
		b = b[vn:]
	}
	return fields, b, nil
}

// ---------------------------------------------------------------------------
// REQUEST and RESPONSE payloads
// ---------------------------------------------------------------------------

// Request is the decoded payload of a REQUEST frame.
type Request struct {
	Method uint8
	Path   string
	Fields []Field
}

// Marshal encodes the request payload.
func (r *Request) Marshal() ([]byte, error) {
	if len(r.Path) > 65535 {
		return nil, fmt.Errorf("%w: path longer than 65535", ErrMalformed)
	}
	b := []byte{r.Method}
	b = binary.BigEndian.AppendUint16(b, uint16(len(r.Path)))
	b = append(b, r.Path...)
	return appendFields(b, r.Fields)
}

// ParseRequest decodes a REQUEST payload. Errors wrap ErrMalformed.
func ParseRequest(b []byte) (*Request, error) {
	if len(b) < 3 {
		return nil, fmt.Errorf("%w: request shorter than method+pathlen (3 octets)", ErrMalformed)
	}
	r := &Request{Method: b[0]}
	n := int(binary.BigEndian.Uint16(b[1:3]))
	b = b[3:]
	if len(b) < n {
		return nil, fmt.Errorf("%w: path truncated (declared %d octets, only %d present)", ErrMalformed, n, len(b))
	}
	r.Path = string(b[:n])
	b = b[n:]
	if n == 0 || r.Path[0] != '/' {
		return nil, fmt.Errorf("%w: path must begin with '/'", ErrMalformed)
	}
	if strings.IndexByte(r.Path, 0) >= 0 {
		return nil, fmt.Errorf("%w: path contains NUL", ErrMalformed)
	}
	fields, _, err := parseFields(b)
	if err != nil {
		return nil, err
	}
	r.Fields = fields
	return r, nil
}

// Response is the decoded payload of a RESPONSE frame.
type Response struct {
	Status uint16
	Fields []Field
}

// Marshal encodes the response payload.
func (r *Response) Marshal() ([]byte, error) {
	b := binary.BigEndian.AppendUint16(nil, r.Status)
	return appendFields(b, r.Fields)
}

// ParseResponse decodes a RESPONSE payload. Errors wrap ErrMalformed.
func ParseResponse(b []byte) (*Response, error) {
	if len(b) < 2 {
		return nil, fmt.Errorf("%w: response shorter than status (2 octets)", ErrMalformed)
	}
	r := &Response{Status: binary.BigEndian.Uint16(b)}
	fields, _, err := parseFields(b[2:])
	if err != nil {
		return nil, err
	}
	r.Fields = fields
	return r, nil
}

// ---------------------------------------------------------------------------
// Names, for humans
// ---------------------------------------------------------------------------

// TypeName returns a printable name for a frame type.
func TypeName(t uint8) string {
	switch t {
	case TypeRequest:
		return "REQUEST"
	case TypeResponse:
		return "RESPONSE"
	case TypeData:
		return "DATA"
	}
	return "UNKNOWN"
}

// MethodName returns a printable name for a method octet.
func MethodName(m uint8) string {
	switch m {
	case MethodGet:
		return "GET"
	case MethodHead:
		return "HEAD"
	}
	return fmt.Sprintf("METHOD(0x%02x)", m)
}

// StatusText returns the conventional HTTP reason phrase for a status.
func StatusText(code uint16) string {
	switch code {
	case 200:
		return "OK"
	case 400:
		return "Bad Request"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 405:
		return "Method Not Allowed"
	case 500:
		return "Internal Server Error"
	}
	return ""
}
