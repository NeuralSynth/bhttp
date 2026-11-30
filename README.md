# BHTTP/1: a binary-framed HTTP-semantics protocol, with a Go server and client

HTTP semantics over binary frames on one TCP connection. The protocol is in
`SPEC.md`; one complete exchange, byte by byte, is in `HEXDUMP.md`.

## What is here

| Path | What |
|---|---|
| `SPEC.md` | The protocol specification. |
| `HEXDUMP.md` | Annotated hexdump of one request and response, captured from the programs below. |
| `cmd/bserve/` | Track 1: the server. Serves files under a root directory. |
| `cmd/bcurl/` | Track 2: the client. Built here to test the server and to produce the hexdump. |
| `wire/` | The frame layer both programs share: header, header block, REQUEST/RESPONSE encoding, hexdump. Unit tests in `wire_test.go`. |
| `www/` | A small document root to serve. |
| `test.sh` | End-to-end tests: keep-alive, 404, 400 on a malformed frame, unknown frame type skipped, multi-frame bodies, HEAD, path traversal, oversize Length. |

## Design decisions

Full rationale is in [`SPEC.md`](SPEC.md); one exchange byte by byte is in [`HEXDUMP.md`](HEXDUMP.md).

- **Length-prefixed frames.** Every frame starts with a fixed 8-octet header carrying a 24-bit payload length and an 8-bit type. A reader needs two fixed reads per frame and never scans for delimiters, so there is no line-ending ambiguity and no chunked encoding.
- **Unknown frames are skipped.** A receiver that sees a type it does not know reads exactly `Length` octets, discards them and carries on over the same connection. Future versions can add frame types without breaking v1 peers (`bcurl --send-unknown-frame` exercises this).
- **Oversize lengths end the connection.** Payloads are capped at 16,384 octets. A larger `Length` means the receiver cannot know where the next frame starts, so the server answers 400 and closes. Larger bodies are split across several DATA frames.
- **Malformed requests do not.** A REQUEST that fails to parse gets a 400 and the connection stays open, because framing is still intact.

## Build and run

Requires Go 1.22 or newer. No third-party dependencies.

```
go build -o bserve ./cmd/bserve
go build -o bcurl  ./cmd/bcurl

./bserve ./www 9000                          # serve ./www on port 9000
./bcurl -v localhost:9000/index.html         # fetch, hexdumping every frame to stderr
./bcurl localhost:9000/index.html /style.css # two requests, one connection
./bcurl -X HEAD localhost:9000/index.html    # headers only
```

Add `-v` to `bserve` to hexdump every frame the server sends and receives.

`bcurl` exits 0 on success, 22 after any 4xx or 5xx response, 1 on a
connection or framing error. Two flags exist only to poke at a server's error
handling: `--send-unknown-frame` sends a frame of type `0x7e` first, which a
conforming server skips; `--send-malformed` sends a broken REQUEST first,
which a conforming server answers with 400 without closing the connection.

## Test

```
./test.sh
```

Builds both programs, runs the unit tests, starts a server on port 9123, and
runs ten end-to-end checks against it. On Windows run it from Git Bash.

## Interoperating with someone else's implementation

Everything a partner needs is in `SPEC.md`. To check their client against
this server: `./bserve -v ./www 9000` and read the dumps. To check their
server with this client: `./bcurl -v host:port/path`. If the two dumps
disagree on a byte, the spec decides who is wrong.
