package wire

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	in := &Frame{Type: TypeData, Flags: FlagEndStream, ReqID: 0xabcdef, Payload: []byte("hello")}
	var buf bytes.Buffer
	if err := WriteFrame(&buf, in); err != nil {
		t.Fatal(err)
	}
	want := []byte{0x00, 0x00, 0x05, 0x03, 0x01, 0xab, 0xcd, 0xef, 'h', 'e', 'l', 'l', 'o'}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("wire bytes = % x, want % x", buf.Bytes(), want)
	}
	out, err := ReadFrame(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Type != in.Type || out.Flags != in.Flags || out.ReqID != in.ReqID || !bytes.Equal(out.Payload, in.Payload) {
		t.Fatalf("round trip mismatch: %+v vs %+v", out, in)
	}
}

func TestReadFrameTooLarge(t *testing.T) {
	// Length = 0x004001 = 16385, one over the limit.
	hdr := []byte{0x00, 0x40, 0x01, TypeData, 0x00, 0x00, 0x00, 0x07}
	f, err := ReadFrame(bytes.NewReader(hdr))
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("err = %v, want ErrFrameTooLarge", err)
	}
	if f == nil || f.ReqID != 7 {
		t.Fatalf("header not returned for error reporting: %+v", f)
	}
}

func TestReadFrameEOF(t *testing.T) {
	if _, err := ReadFrame(bytes.NewReader(nil)); err != io.EOF {
		t.Fatalf("clean end: err = %v, want io.EOF", err)
	}
	half := []byte{0x00, 0x00, 0x05, TypeData, 0x01, 0x00, 0x00, 0x01, 'h', 'e'}
	if _, err := ReadFrame(bytes.NewReader(half)); err != io.ErrUnexpectedEOF {
		t.Fatalf("truncated payload: err = %v, want io.ErrUnexpectedEOF", err)
	}
	if _, err := ReadFrame(bytes.NewReader(half[:3])); err != io.ErrUnexpectedEOF {
		t.Fatalf("truncated header: err = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestRequestRoundTrip(t *testing.T) {
	in := &Request{Method: MethodGet, Path: "/index.html", Fields: []Field{
		{"host", "localhost:9000"},
		{"User-Agent", "bcurl/1"},
		{"x-custom", "literal name"},
	}}
	b, err := in.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	// method, pathlen(2), path(11), count(1)
	if b[0] != MethodGet || b[1] != 0x00 || b[2] != 0x0b || b[14] != 3 {
		t.Fatalf("prefix wrong: % x", b[:15])
	}
	if b[15] != 1 { // host is static code 1
		t.Fatalf("host not encoded as static code 1: %d", b[15])
	}
	out, err := ParseRequest(b)
	if err != nil {
		t.Fatal(err)
	}
	if out.Method != MethodGet || out.Path != in.Path || len(out.Fields) != 3 {
		t.Fatalf("mismatch: %+v", out)
	}
	if out.Fields[1].Name != "user-agent" || out.Fields[2].Name != "x-custom" || out.Fields[2].Value != "literal name" {
		t.Fatalf("fields decoded wrong: %+v", out.Fields)
	}
}

func TestResponseRoundTrip(t *testing.T) {
	in := &Response{Status: 404, Fields: []Field{{"content-type", "text/plain"}, {"content-length", "3"}}}
	b, err := in.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if b[0] != 0x01 || b[1] != 0x94 { // 404 = 0x0194
		t.Fatalf("status bytes = % x", b[:2])
	}
	out, err := ParseResponse(b)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != 404 || Get(out.Fields, "Content-Length") != "3" {
		t.Fatalf("mismatch: %+v", out)
	}
}

func TestTrailingOctetsIgnored(t *testing.T) {
	b, _ := (&Response{Status: 200}).Marshal()
	b = append(b, 0xde, 0xad, 0xbe, 0xef) // a version-2 extension we do not understand
	if _, err := ParseResponse(b); err != nil {
		t.Fatalf("trailing octets must be ignored, got %v", err)
	}
}

func TestMalformedRequests(t *testing.T) {
	cases := map[string][]byte{
		"empty":               {},
		"path truncated":      {MethodGet, 0x00, 0x40, '/', 'x'},
		"no leading slash":    {MethodGet, 0x00, 0x01, 'x', 0x00},
		"empty path":          {MethodGet, 0x00, 0x00, 0x00},
		"missing count":       {MethodGet, 0x00, 0x01, '/'},
		"header truncated":    {MethodGet, 0x00, 0x01, '/', 0x01},
		"unknown static code": {MethodGet, 0x00, 0x01, '/', 0x01, 0x0b, 0x00, 0x00},
		"value truncated":     {MethodGet, 0x00, 0x01, '/', 0x01, 0x01, 0x00, 0x05, 'a'},
		"literal name empty":  {MethodGet, 0x00, 0x01, '/', 0x01, 0x00, 0x00, 0x00, 0x00},
	}
	for name, b := range cases {
		if _, err := ParseRequest(b); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
}
