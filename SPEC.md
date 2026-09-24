# BHTTP/1 — HTTP in binary frames

*Version 1. A fixed 8-octet frame header, three frame types, and a header block that numbers the ten names actually sent. This document is everything a stranger needs to write a client or server that interoperates with `bserve` and `bcurl`.*

## 1. Scope and transport

BHTTP/1 carries HTTP semantics (method, path, status, headers, body) over a single TCP connection as a sequence of **frames**. The client opens the connection, sends requests one at a time, and reads the response to each before sending the next. The connection stays open until either side closes it. There is no text on the wire, no line endings, no chunked encoding: every field has a fixed width or a length prefix. All multi-octet integers are big-endian (network byte order). Octet offsets are counted from 0.

## 2. The frame header

Every frame begins with exactly 8 octets. Nothing precedes the first frame, nothing separates frames.

```
 0                   1                   2                   3
 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
+-----------------------------------------------+---------------+
|                  Length (24)                  |   Type (8)    |
+---------------+-----------------------------------------------+
|   Flags (8)   |                Request-ID (24)                |
+---------------+-----------------------------------------------+
|                    Payload (Length octets) ...
```

| Field | Bits | Meaning |
|---|---|---|
| Length | 24 | Number of payload octets that follow the header. Does not count the header itself. |
| Type | 8 | What the payload is. Version 1 defines `0x01` REQUEST, `0x02` RESPONSE, `0x03` DATA. |
| Flags | 8 | Bit 0 (`0x01`) is END_STREAM. Other bits are reserved; receivers MUST ignore bits they do not understand. |
| Request-ID | 24 | Pairs a response with its request. The client picks it; the server echoes it on every frame of the reply. |

**Why 24 / 8 / 8 / 24.** The header is two 32-bit words, so it is trivially aligned and can be read in two fixed reads. HTTP/2 chose 24 / 8 / 8 / 31 for the same first three fields, and the reasoning holds here: 8 bits is plenty for a type and a flag set, and a 24-bit length is the largest a receiver can afford to promise to buffer from an untrusted peer. HTTP/2's fourth field is a 31-bit stream identifier because it multiplexes many concurrent streams; BHTTP/1 serialises requests, so 24 bits (16 million requests per connection) is ample and keeps the header at 8 octets instead of 9.

**Length limit.** Although the field can express up to 16,777,215 octets, version 1 caps every payload at **16,384 octets** (`MaxPayload`), HTTP/2's default frame size. A sender MUST NOT exceed it; a receiver that sees a larger Length cannot know where the next frame begins and MUST treat the connection as lost (section 6). Bodies longer than 16,384 octets are split across several DATA frames.

## 3. Frame types

**REQUEST (`0x01`)**, client to server. Opens a request. The payload is:

```
+--------+----------------+------------------+--------------+
| Method | PathLen (16)   | Path (PathLen)   | Header block |
| (8)    |                | UTF-8, starts / |  (section 4) |
+--------+----------------+------------------+--------------+
```

Method octets: `0x01` GET, `0x02` HEAD. Any other value is well-formed but unsupported; the server answers 405. Path is the request target with optional query string, exactly as it would appear in HTTP/1.1, and MUST begin with `/`. A REQUEST normally carries END_STREAM. If it does not, DATA frames with the same Request-ID follow and the last of them carries END_STREAM; version 1 servers consume such a body and ignore it.

**RESPONSE (`0x02`)**, server to client. Payload:

```
+-------------+--------------+
| Status (16) | Header block |
+-------------+--------------+
```

Status is the numeric HTTP status code; there is no reason phrase on the wire. If END_STREAM is set the response has no body (HEAD, or an empty file). Otherwise DATA frames follow.

**DATA (`0x03`)**, either direction. The payload is raw body octets, at most 16,384 per frame. The receiver concatenates the payloads of all DATA frames with the same Request-ID in the order received. The last one carries END_STREAM. The `content-length` header, when present, equals the total number of body octets.

**Any other Type.** A receiver that meets a frame type it does not know **MUST read exactly Length octets and discard them, then continue with the next frame on the same connection.** It MUST NOT close the connection, send an error, or treat the frame as part of any request. This is how version 2 adds frames without breaking version 1 peers. A receiver that meets a known type it did not expect (a server receiving RESPONSE, a client receiving REQUEST, DATA for a Request-ID with no open request) discards it the same way.

## 4. The header block

Both REQUEST and RESPONSE end with a header block. It is HPACK reduced to its two simplest mechanisms: a static table of numbered names, and literal names with a length prefix. There is no dynamic table and no Huffman coding.

```
+-----------+---------------------------+
| Count (8) | Count × Field             |
+-----------+---------------------------+

Field, static name:    Code (8, 1..10) | ValueLen (16) | Value
Field, literal name:   0x00 | NameLen (8) | Name | ValueLen (16) | Value
```

Names are lowercase ASCII. Values are arbitrary octets, normally UTF-8. A block may contain any number of fields, zero included. Octets that remain after Count fields have been parsed are reserved for future versions and MUST be ignored.

| Code | Name | Sent by | Code | Name | Sent by |
|---|---|---|---|---|---|
| 1 | `host` | client | 6 | `content-length` | server |
| 2 | `user-agent` | client | 7 | `server` | server |
| 3 | `accept` | client | 8 | `date` | server |
| 4 | `accept-encoding` | client | 9 | `last-modified` | server |
| 5 | `content-type` | server | 10 | `etag` | server |

A code of 11 or more is malformed in version 1 (the sender is using a table this receiver does not have). Anything not in the table, including headers version 2 might add, travels as a literal.

## 5. One exchange

1. The client connects and sends a REQUEST with END_STREAM and a Request-ID it has not used on this connection. IDs start at 1 and increase; 0 is reserved.
2. The server maps the path to a file under its root (`/` and directories resolve to `index.html`) and replies: one RESPONSE, then zero or more DATA frames, all carrying the same Request-ID, the last frame carrying END_STREAM.
3. The client reads until it sees END_STREAM for that Request-ID, then may send the next REQUEST on the same connection. It MUST NOT open a second connection to fetch further resources from the same server.
4. Either side closes the TCP connection when it is done. A server may close an idle connection (bserve waits 60 seconds). A close between frames is normal; a close in the middle of a frame is an error.

Version 1 never has two requests in flight, so Request-ID carries no information yet. It is there so that version 2 can pipeline or multiplex without changing the header.

## 6. Errors

| Condition | Who | Action |
|---|---|---|
| Length > 16,384 | any | Send RESPONSE 400 with the offending Request-ID, then close. Framing cannot be recovered. |
| Unknown frame type | any | Skip Length octets, continue. Never an error. |
| REQUEST payload does not parse (truncated path, bad header count, unknown static code, path not starting with `/`) | server | RESPONSE 400 plus a short `text/plain` body naming the problem. **Connection stays open**; the next REQUEST is processed normally. |
| Path resolves to no file | server | 404, `text/plain` body. |
| Path percent-decodes badly | server | 400. |
| Method octet not GET or HEAD | server | 405. |
| File exists but cannot be read | server | 500. |
| RESPONSE payload does not parse | client | Report and close; exit non-zero. |
| Peer closes mid-frame | any | Close. Log if you like. |

Status 4xx and 5xx responses carry a body like `404 Not Found: no such file: /missing.html`, so a client can show a reason without any reason phrase on the wire. `bcurl` exits 22 after any 4xx or 5xx, 1 on connection or framing errors, 0 otherwise.

## 7. Conformance checklist

A peer conforms to BHTTP/1 if it: reads and writes the 8-octet header exactly as in section 2; rejects any Length over 16,384 as in section 6; skips unknown frame types without closing; encodes the ten static names by code and everything else as a literal; ignores trailing octets in a header block and unknown flag bits; reuses one TCP connection for consecutive requests; and, for a server, answers a malformed REQUEST with 400 without closing. `HEXDUMP.md` shows every octet of one complete exchange between `bcurl` and `bserve`; `test.sh` exercises each row of the error table.
