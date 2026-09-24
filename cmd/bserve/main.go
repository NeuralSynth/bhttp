// bserve is a BHTTP/1 static file server. See SPEC.md for the protocol.
//
//	bserve [-v] ROOT PORT
//
// It accepts TCP connections, reads binary REQUEST frames, maps the path to a
// file under ROOT, and answers with a RESPONSE frame followed by DATA frames.
// The connection stays open until the client closes it or goes idle.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"bhttp/wire"
)

const (
	serverName  = "bserve/1"
	idleTimeout = 60 * time.Second
	// httpDate is the IMF-fixdate format HTTP uses (RFC 9110 section 5.6.7).
	httpDate = "Mon, 02 Jan 2006 15:04:05 GMT"
)

var verbose bool

func main() {
	flag.BoolVar(&verbose, "v", false, "hexdump every frame sent and received to stderr")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: bserve [-v] ROOT PORT")
		fmt.Fprintln(os.Stderr, "  serve files under ROOT over BHTTP/1 on TCP port PORT")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	log.SetFlags(log.Ltime)
	log.SetPrefix("bserve: ")

	root, err := filepath.Abs(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		log.Fatalf("root %q is not a directory", root)
	}
	port := flag.Arg(1)
	if _, err := strconv.Atoi(port); err != nil {
		log.Fatalf("port %q is not a number", port)
	}

	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("serving %s on port %s", root, port)
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			continue
		}
		go serve(c, root)
	}
}

// serve handles one connection: a loop of frames until the peer closes,
// goes idle, or sends something the frame layer cannot recover from.
func serve(c net.Conn, root string) {
	defer c.Close()
	peer := c.RemoteAddr().String()
	log.Printf("%s: connection opened", peer)
	defer log.Printf("%s: connection closed", peer)

	br := bufio.NewReader(c)
	bw := bufio.NewWriter(c)
	send := func(f *wire.Frame) error {
		if verbose {
			wire.Dump(os.Stderr, ">>", f)
		}
		return wire.WriteFrame(bw, f)
	}

	for {
		c.SetReadDeadline(time.Now().Add(idleTimeout))
		f, err := wire.ReadFrame(br)
		if err != nil {
			switch {
			case errors.Is(err, wire.ErrFrameTooLarge):
				// The header parsed but the peer promised more than we will
				// buffer. We cannot resynchronise, so answer and close.
				log.Printf("%s: frame length exceeds %d octets; 400 and close", peer, wire.MaxPayload)
				sendError(send, f.ReqID, 400, "frame length exceeds 16384 octets")
				bw.Flush()
			case errors.Is(err, io.EOF):
				// Clean close between frames: the normal way a client leaves.
			case errors.Is(err, io.ErrUnexpectedEOF):
				log.Printf("%s: peer closed mid-frame", peer)
			default:
				log.Printf("%s: read: %v", peer, err)
			}
			return
		}
		if verbose {
			wire.Dump(os.Stderr, "<<", f)
		}

		switch f.Type {
		case wire.TypeRequest:
			if !f.EndStream() {
				// Version 1 has no request bodies, but a future client might
				// send one. Consume it so the connection stays in sync.
				if err := drainBody(br, f.ReqID, peer); err != nil {
					return
				}
			}
			if err := handleRequest(send, root, peer, f); err != nil {
				log.Printf("%s: write: %v", peer, err)
				return
			}
		case wire.TypeResponse, wire.TypeData:
			// Known types that make no sense arriving at a server. Discard.
			log.Printf("%s: ignoring stray %s frame (request-id %d)", peer, wire.TypeName(f.Type), f.ReqID)
		default:
			// The one rule you may not skip: unknown type, skip it cleanly.
			log.Printf("%s: skipping unknown frame type 0x%02x (%d octets, request-id %d)", peer, f.Type, len(f.Payload), f.ReqID)
		}

		if err := bw.Flush(); err != nil {
			log.Printf("%s: write: %v", peer, err)
			return
		}
	}
}

// drainBody reads and discards DATA frames for reqID until END_STREAM.
func drainBody(br *bufio.Reader, reqID uint32, peer string) error {
	for {
		f, err := wire.ReadFrame(br)
		if err != nil {
			return err
		}
		if verbose {
			wire.Dump(os.Stderr, "<<", f)
		}
		if f.Type == wire.TypeData && f.ReqID == reqID {
			if f.EndStream() {
				return nil
			}
			continue
		}
		log.Printf("%s: skipping %s frame while draining request body", peer, wire.TypeName(f.Type))
	}
}

// handleRequest parses one REQUEST frame and sends the full response.
func handleRequest(send func(*wire.Frame) error, root, peer string, f *wire.Frame) error {
	req, err := wire.ParseRequest(f.Payload)
	if err != nil {
		log.Printf("%s: %v -> 400", peer, err)
		return sendError(send, f.ReqID, 400, err.Error())
	}
	method := wire.MethodName(req.Method)

	if req.Method != wire.MethodGet && req.Method != wire.MethodHead {
		log.Printf("%s: %s %s -> 405", peer, method, req.Path)
		return sendError(send, f.ReqID, 405, "method not allowed: "+method)
	}

	file, status, msg := resolve(root, req.Path)
	if status != 200 {
		log.Printf("%s: %s %s -> %d", peer, method, req.Path, status)
		return sendError(send, f.ReqID, status, msg)
	}

	fh, err := os.Open(file)
	if err != nil {
		log.Printf("%s: %s %s -> 500 (%v)", peer, method, req.Path, err)
		return sendError(send, f.ReqID, 500, "cannot open file")
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return sendError(send, f.ReqID, 500, "cannot stat file")
	}

	fields := []wire.Field{
		{Name: "server", Value: serverName},
		{Name: "date", Value: time.Now().UTC().Format(httpDate)},
		{Name: "content-type", Value: contentType(file)},
		{Name: "content-length", Value: strconv.FormatInt(st.Size(), 10)},
		{Name: "last-modified", Value: st.ModTime().UTC().Format(httpDate)},
		{Name: "etag", Value: fmt.Sprintf("\"%x-%x\"", st.Size(), st.ModTime().Unix())},
	}
	log.Printf("%s: %s %s -> 200 (%d octets)", peer, method, req.Path, st.Size())

	if req.Method == wire.MethodHead || st.Size() == 0 {
		return sendResponse(send, f.ReqID, 200, fields, true)
	}
	if err := sendResponse(send, f.ReqID, 200, fields, false); err != nil {
		return err
	}
	return sendBody(send, f.ReqID, fh, st.Size())
}

// resolve maps a request path onto a file under root. It returns the file
// path and 200, or a status and message describing why not.
func resolve(root, reqPath string) (string, uint16, string) {
	p := reqPath
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i] // query strings are accepted and ignored
	}
	p, err := url.PathUnescape(p)
	if err != nil {
		return "", 400, "bad percent-encoding in path"
	}
	// Clean resolves "." and ".." against the root, so "/../etc/passwd"
	// becomes "/etc/passwd" under root, never above it.
	p = path.Clean("/" + p)
	file := filepath.Join(root, filepath.FromSlash(p))
	if file != root && !strings.HasPrefix(file, root+string(filepath.Separator)) {
		return "", 403, "path escapes root"
	}
	st, err := os.Stat(file)
	if err != nil {
		if os.IsNotExist(err) {
			return "", 404, "no such file: " + reqPath
		}
		return "", 500, "cannot stat path"
	}
	if st.IsDir() {
		file = filepath.Join(file, "index.html")
		if st, err = os.Stat(file); err != nil || st.IsDir() {
			return "", 404, "no index.html in directory: " + reqPath
		}
	}
	return file, 200, ""
}

// contentType picks a MIME type from the file extension. A small fixed table
// comes first so results are identical on every OS; the platform registry is
// a fallback.
func contentType(file string) string {
	ext := strings.ToLower(filepath.Ext(file))
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// sendResponse sends a RESPONSE frame. end=true marks it END_STREAM (no body).
func sendResponse(send func(*wire.Frame) error, reqID uint32, status uint16, fields []wire.Field, end bool) error {
	payload, err := (&wire.Response{Status: status, Fields: fields}).Marshal()
	if err != nil {
		return err
	}
	var flags uint8
	if end {
		flags = wire.FlagEndStream
	}
	return send(&wire.Frame{Type: wire.TypeResponse, Flags: flags, ReqID: reqID, Payload: payload})
}

// sendBody streams size octets from r as DATA frames of at most MaxPayload,
// setting END_STREAM on the last one.
func sendBody(send func(*wire.Frame) error, reqID uint32, r io.Reader, size int64) error {
	remaining := size
	for remaining > 0 {
		n := remaining
		if n > wire.MaxPayload {
			n = wire.MaxPayload
		}
		chunk := make([]byte, n)
		if _, err := io.ReadFull(r, chunk); err != nil {
			return fmt.Errorf("file shrank while sending: %w", err)
		}
		remaining -= n
		var flags uint8
		if remaining == 0 {
			flags = wire.FlagEndStream
		}
		if err := send(&wire.Frame{Type: wire.TypeData, Flags: flags, ReqID: reqID, Payload: chunk}); err != nil {
			return err
		}
	}
	return nil
}

// sendError sends a complete error response with a short text/plain body.
func sendError(send func(*wire.Frame) error, reqID uint32, status uint16, msg string) error {
	body := fmt.Sprintf("%d %s: %s\n", status, wire.StatusText(status), msg)
	fields := []wire.Field{
		{Name: "server", Value: serverName},
		{Name: "date", Value: time.Now().UTC().Format(httpDate)},
		{Name: "content-type", Value: "text/plain; charset=utf-8"},
		{Name: "content-length", Value: strconv.Itoa(len(body))},
	}
	if err := sendResponse(send, reqID, status, fields, false); err != nil {
		return err
	}
	return sendBody(send, reqID, strings.NewReader(body), int64(len(body)))
}
