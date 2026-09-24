// bcurl is a BHTTP/1 command-line client. See SPEC.md for the protocol.
//
//	bcurl [-v] [-X GET|HEAD] host:port/path [/more/paths ...]
//
// It opens exactly one TCP connection, sends one REQUEST frame per path on
// that connection, writes response bodies to stdout, and exits non-zero if
// any response was 4xx or 5xx. With -v every frame in both directions is
// hexdumped to stderr.
//
// Two flags exist only to exercise a server's error handling:
//
//	--send-unknown-frame  send a frame of type 0x7e first; the server must skip it
//	--send-malformed      send a broken REQUEST first; the server must answer 400
//	                      and keep the connection open for the real request
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

	"bhttp/wire"
)

const (
	exitOK       = 0
	exitFailure  = 1  // connection or protocol error
	exitHTTPFail = 22 // a 4xx or 5xx response (same code curl --fail uses)
)

var verbose bool

func main() {
	os.Exit(run())
}

// run does the work and returns the exit code, so deferred cleanup (closing
// the connection politely) runs before the process exits.
func run() int {
	var method string
	var sendUnknown, sendMalformed bool
	flag.BoolVar(&verbose, "v", false, "hexdump every frame sent and received to stderr")
	flag.StringVar(&method, "X", "GET", "request method: GET or HEAD")
	flag.BoolVar(&sendUnknown, "send-unknown-frame", false, "test: send an unknown frame type (0x7e) before the first request")
	flag.BoolVar(&sendMalformed, "send-malformed", false, "test: send a malformed REQUEST before the first request")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: bcurl [-v] [-X GET|HEAD] host:port/path [/path ...]")
		fmt.Fprintln(os.Stderr, "  all paths are fetched over one TCP connection, in order")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() < 1 {
		flag.Usage()
		return 2
	}

	var m uint8
	switch strings.ToUpper(method) {
	case "GET":
		m = wire.MethodGet
	case "HEAD":
		m = wire.MethodHead
	default:
		return fail("unsupported method %q (GET or HEAD)", method)
	}

	hostport, paths, err := parseTargets(flag.Args())
	if err != nil {
		return fail("%v", err)
	}

	conn, err := net.Dial("tcp", hostport)
	if err != nil {
		return fail("connect: %v", err)
	}
	defer conn.Close() // a clean FIN, so the server sees io.EOF between frames
	if verbose {
		fmt.Fprintf(os.Stderr, "* connected to %s (one connection for %d request(s))\n", conn.RemoteAddr(), len(paths))
	}
	br := bufio.NewReader(conn)
	bw := bufio.NewWriter(conn)

	var reqID uint32 = 1
	if sendUnknown {
		f := &wire.Frame{Type: 0x7e, ReqID: reqID, Payload: []byte("this frame type is from the future")}
		if err := sendFrame(bw, f); err != nil {
			return fail("write: %v", err)
		}
		fmt.Fprintln(os.Stderr, "* sent frame of unknown type 0x7e; a conforming server skips it silently")
	}
	if sendMalformed {
		// Method GET, PathLen 64, but only two octets of path follow.
		f := &wire.Frame{Type: wire.TypeRequest, Flags: wire.FlagEndStream, ReqID: reqID,
			Payload: []byte{wire.MethodGet, 0x00, 0x40, '/', 'x'}}
		if err := sendFrame(bw, f); err != nil {
			return fail("write: %v", err)
		}
		status, err := readResponse(br, reqID, io.Discard)
		if err != nil {
			return fail("after malformed probe: %v", err)
		}
		fmt.Fprintf(os.Stderr, "* sent malformed REQUEST; server answered %d %s and the connection is still open\n", status, wire.StatusText(status))
		reqID++
	}

	exit := exitOK
	for _, p := range paths {
		payload, err := (&wire.Request{Method: m, Path: p, Fields: []wire.Field{
			{Name: "host", Value: hostport},
			{Name: "user-agent", Value: "bcurl/1"},
			{Name: "accept", Value: "*/*"},
			{Name: "accept-encoding", Value: "identity"},
		}}).Marshal()
		if err != nil {
			return fail("%v", err)
		}
		f := &wire.Frame{Type: wire.TypeRequest, Flags: wire.FlagEndStream, ReqID: reqID, Payload: payload}
		if err := sendFrame(bw, f); err != nil {
			return fail("write: %v", err)
		}
		status, err := readResponse(br, reqID, os.Stdout)
		if err != nil {
			return fail("%v", err)
		}
		if status >= 400 {
			exit = exitHTTPFail
		}
		reqID++
	}
	return exit
}

// parseTargets turns the positional arguments into one host:port and a list
// of paths. Every argument must name the same host:port, because bcurl never
// opens a second connection.
func parseTargets(args []string) (string, []string, error) {
	var hostport string
	var paths []string
	for _, a := range args {
		if strings.HasPrefix(a, "/") && hostport != "" {
			paths = append(paths, a)
			continue
		}
		a = strings.TrimPrefix(a, "bhttp://")
		a = strings.TrimPrefix(a, "http://")
		hp, p := a, "/"
		if i := strings.IndexByte(a, '/'); i >= 0 {
			hp, p = a[:i], a[i:]
		}
		if hp == "" {
			return "", nil, fmt.Errorf("missing host in %q", a)
		}
		if !strings.Contains(hp, ":") {
			hp += ":9000"
		}
		if hostport == "" {
			hostport = hp
		} else if hp != hostport {
			return "", nil, fmt.Errorf("%q is on a different host than %q; bcurl opens exactly one connection", hp, hostport)
		}
		paths = append(paths, p)
	}
	return hostport, paths, nil
}

func sendFrame(bw *bufio.Writer, f *wire.Frame) error {
	if verbose {
		wire.Dump(os.Stderr, ">>", f)
	}
	if err := wire.WriteFrame(bw, f); err != nil {
		return err
	}
	return bw.Flush()
}

// readResponse reads frames until the response for reqID is complete,
// writing body octets to out. It returns the status code.
func readResponse(br *bufio.Reader, reqID uint32, out io.Writer) (uint16, error) {
	var status uint16
	gotResponse := false
	for {
		f, err := wire.ReadFrame(br)
		if err != nil {
			switch {
			case errors.Is(err, wire.ErrFrameTooLarge):
				return 0, fmt.Errorf("server sent a frame longer than %d octets", wire.MaxPayload)
			case errors.Is(err, io.EOF):
				return 0, errors.New("server closed the connection before the response was complete")
			}
			return 0, fmt.Errorf("read: %w", err)
		}
		if verbose {
			wire.Dump(os.Stderr, "<<", f)
		}
		switch f.Type {
		case wire.TypeResponse:
			if f.ReqID != reqID {
				fmt.Fprintf(os.Stderr, "* ignoring RESPONSE for request-id %d (waiting for %d)\n", f.ReqID, reqID)
				continue
			}
			r, err := wire.ParseResponse(f.Payload)
			if err != nil {
				return 0, fmt.Errorf("server sent a malformed RESPONSE: %w", err)
			}
			status = r.Status
			gotResponse = true
			if f.EndStream() {
				return status, nil
			}
		case wire.TypeData:
			if !gotResponse || f.ReqID != reqID {
				fmt.Fprintf(os.Stderr, "* ignoring stray DATA frame (request-id %d)\n", f.ReqID)
				continue
			}
			if _, err := out.Write(f.Payload); err != nil {
				return 0, err
			}
			if f.EndStream() {
				return status, nil
			}
		case wire.TypeRequest:
			fmt.Fprintln(os.Stderr, "* ignoring REQUEST frame sent by server")
		default:
			if verbose {
				fmt.Fprintf(os.Stderr, "* skipped unknown frame type 0x%02x (%d octets)\n", f.Type, len(f.Payload))
			}
		}
	}
}

func fail(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "bcurl: "+format+"\n", args...)
	return exitFailure
}
