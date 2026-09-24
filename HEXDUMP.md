# Annotated hexdump: one complete BHTTP/1 exchange

Captured with `./bserve -v ./www 9000` and `./bcurl -v localhost:9000/index.html`. Both programs print identical dumps for the same frame, one marked `>>` (sent) and the other `<<` (received); the bytes below are exactly what crossed the TCP connection. Three frames total: the client's REQUEST, the server's RESPONSE, and one DATA frame carrying the 255-octet file. Offsets are hex, counted from the start of each frame.

## Frame 1 — REQUEST, client → server (8 + 59 = 67 octets)

```
00000000  00 00 3b 01 01 00 00 01  01 00 0b 2f 69 6e 64 65  |..;......../inde|
00000010  78 2e 68 74 6d 6c 04 01  00 0e 6c 6f 63 61 6c 68  |x.html....localh|
00000020  6f 73 74 3a 39 30 30 30  02 00 07 62 63 75 72 6c  |ost:9000...bcurl|
00000030  2f 31 03 00 03 2a 2f 2a  04 00 08 69 64 65 6e 74  |/1...*/*...ident|
00000040  69 74 79                                          |ity|
```

| Offset | Octets                                      | Field           | Meaning                                 |
|--------|---------------------------------------------|-----------------|-----------------------------------------|
| 00     | `00 00 3b`                                  | Length (24)     | 59 payload octets follow the header     |
| 03     | `01`                                        | Type (8)        | REQUEST                                 |
| 04     | `01`                                        | Flags (8)       | END_STREAM: no request body             |
| 05     | `00 00 01`                                  | Request-ID (24) | 1, the first request on this connection |
| 08     | `01`                                        | Method          | GET                                     |
| 09     | `00 0b`                                     | PathLen (16)    | 11                                      |
| 0b     | `2f 69 6e 64 65 78 2e 68 74 6d 6c`          | Path            | `/index.html`                           |
| 16     | `04`                                        | Count           | 4 header fields follow                  |
| 17     | `01`                                        | Code            | static 1 = `host`                       |
| 18     | `00 0e`                                     | ValueLen        | 14                                      |
| 1a     | `6c 6f 63 61 6c 68 6f 73 74 3a 39 30 30 30` | Value           | `localhost:9000`                        |
| 28     | `02`                                        | Code            | static 2 = `user-agent`                 |
| 29     | `00 07`                                     | ValueLen        | 7                                       |
| 2b     | `62 63 75 72 6c 2f 31`                      | Value           | `bcurl/1`                               |
| 32     | `03`                                        | Code            | static 3 = `accept`                     |
| 33     | `00 03`                                     | ValueLen        | 3                                       |
| 35     | `2a 2f 2a`                                  | Value           | `*/*`                                   |
| 38     | `04`                                        | Code            | static 4 = `accept-encoding`            |
| 39     | `00 08`                                     | ValueLen        | 8                                       |
| 3b     | `69 64 65 6e 74 69 74 79`                   | Value           | `identity`                              |

Check: 1 + 2 + 11 + 1 + (3+14) + (3+7) + (3+3) + (3+8) = 59 = `0x3b`. The same four headers in HTTP/1.1 text cost 111 octets including the request line and blank line; here the names cost one octet each.

## Frame 2 — RESPONSE, server → client (8 + 127 = 135 octets)

```
00000000  00 00 7f 02 00 00 00 01  00 c8 06 07 00 08 62 73  |..............bs|
00000010  65 72 76 65 2f 31 08 00  1d 54 68 75 2c 20 32 34  |erve/1...Thu, 24|
00000020  20 53 65 70 20 32 30 32  36 20 31 38 3a 33 34 3a  | Sep 2026 18:34:|
00000030  32 39 20 47 4d 54 05 00  18 74 65 78 74 2f 68 74  |29 GMT...text/ht|
00000040  6d 6c 3b 20 63 68 61 72  73 65 74 3d 75 74 66 2d  |ml; charset=utf-|
00000050  38 06 00 03 32 35 35 09  00 1d 54 68 75 2c 20 32  |8...255...Thu, 2|
00000060  34 20 53 65 70 20 32 30  32 36 20 31 38 3a 33 33  |4 Sep 2026 18:33|
00000070  3a 30 39 20 47 4d 54 0a  00 0d 22 66 66 2d 36 61  |:09 GMT..."ff-6a|
00000080  62 35 36 63 65 35 22                              |b56ce5"|
```

| Offset | Octets                                                | Field       | Meaning                                                |
|--------|-------------------------------------------------------|-------------|--------------------------------------------------------|
| 00     | `00 00 7f`                                            | Length      | 127 payload octets                                     |
| 03     | `02`                                                  | Type        | RESPONSE                                               |
| 04     | `00`                                                  | Flags       | no END_STREAM: a body follows in DATA frames           |
| 05     | `00 00 01`                                            | Request-ID  | 1, echoed from the request                             |
| 08     | `00 c8`                                               | Status (16) | 200                                                    |
| 0a     | `06`                                                  | Count       | 6 header fields                                        |
| 0b     | `07` `00 08` `62 73 65 72 76 65 2f 31`                | field       | `server`: `bserve/1`                                   |
| 16     | `08` `00 1d` `54 68 75 2c ... 47 4d 54`               | field       | `date`: `Thu, 24 Sep 2026 18:34:29 GMT` (29 octets)    |
| 36     | `05` `00 18` `74 65 78 74 2f ... 2d 38`               | field       | `content-type`: `text/html; charset=utf-8` (24 octets) |
| 51     | `06` `00 03` `32 35 35`                               | field       | `content-length`: `255`                                |
| 57     | `09` `00 1d` `54 68 75 2c ... 47 4d 54`               | field       | `last-modified`: `Thu, 24 Sep 2026 18:33:09 GMT`       |
| 77     | `0a` `00 0d` `22 66 66 2d 36 61 62 35 36 63 65 35 22` | field       | `etag`: `"ff-6ab56ce5"` (size-mtime in hex)            |

Check: 2 + 1 + 11 + 32 + 27 + 6 + 32 + 16 = 127 = `0x7f`. Every one of the six names is in the static table, so each costs a single octet. A literal name would have started with `00` followed by a name length; none appears in this exchange.

## Frame 3 — DATA, server → client (8 + 255 = 263 octets)

```
00000000  00 00 ff 03 01 00 00 01  3c 21 44 4f 43 54 59 50  |........<!DOCTYP|
00000010  45 20 68 74 6d 6c 3e 0a  3c 68 74 6d 6c 20 6c 61  |E html>.<html la|
00000020  6e 67 3d 22 65 6e 22 3e  0a 3c 68 65 61 64 3e 0a  |ng="en">.<head>.|
00000030  3c 6d 65 74 61 20 63 68  61 72 73 65 74 3d 22 75  |<meta charset="u|
00000040  74 66 2d 38 22 3e 0a 3c  74 69 74 6c 65 3e 42 48  |tf-8">.<title>BH|
00000050  54 54 50 2f 31 3c 2f 74  69 74 6c 65 3e 0a 3c 6c  |TTP/1</title>.<l|
00000060  69 6e 6b 20 72 65 6c 3d  22 73 74 79 6c 65 73 68  |ink rel="stylesh|
00000070  65 65 74 22 20 68 72 65  66 3d 22 2f 73 74 79 6c  |eet" href="/styl|
00000080  65 2e 63 73 73 22 3e 0a  3c 2f 68 65 61 64 3e 0a  |e.css">.</head>.|
00000090  3c 62 6f 64 79 3e 0a 3c  68 31 3e 53 65 72 76 65  |<body>.<h1>Serve|
000000a0  64 20 6f 76 65 72 20 42  48 54 54 50 2f 31 3c 2f  |d over BHTTP/1</|
000000b0  68 31 3e 0a 3c 70 3e 54  68 69 73 20 70 61 67 65  |h1>.<p>This page|
000000c0  20 61 72 72 69 76 65 64  20 61 73 20 6f 6e 65 20  | arrived as one |
000000d0  52 45 53 50 4f 4e 53 45  20 66 72 61 6d 65 20 61  |RESPONSE frame a|
000000e0  6e 64 20 6f 6e 65 20 44  41 54 41 20 66 72 61 6d  |nd one DATA fram|
000000f0  65 2e 3c 2f 70 3e 0a 3c  2f 62 6f 64 79 3e 0a 3c  |e.</p>.</body>.<|
00000100  2f 68 74 6d 6c 3e 0a                              |/html>.|
```

| Offset | Octets            | Field      | Meaning                                               |
|--------|-------------------|------------|-------------------------------------------------------|
| 00     | `00 00 ff`        | Length     | 255 payload octets, matching `content-length`         |
| 03     | `03`              | Type       | DATA                                                  |
| 04     | `01`              | Flags      | END_STREAM: this is the last frame for request 1      |
| 05     | `00 00 01`        | Request-ID | 1                                                     |
| 08     | `3c 21 44 4f ...` | Payload    | the file `www/index.html`, byte for byte, no encoding |

The client sees END_STREAM, writes the 255 octets to stdout, exits 0, and closes the connection. The server reads a clean end-of-file between frames and logs `connection closed`. Had the file been 50,000 octets it would have arrived as four DATA frames of 16,384, 16,384, 16,384 and 848 octets, only the last with END_STREAM; `test.sh` checks exactly that case.

## Two frames that are *not* in the happy path

For completeness, these are the probe frames `bcurl --send-unknown-frame` and `bcurl --send-malformed` put on the wire, so a reader can see what the server is expected to survive.

```
Unknown type:  00 00 22 7e 00 00 00 01  74 68 69 73 20 66 72 61 6d 65 ...
               Length 34, Type 0x7e (undefined), no flags, Request-ID 1, 34 octets of text.
               Server logs "skipping unknown frame type 0x7e (34 octets)" and reads on.

Malformed:     00 00 05 01 01 00 00 01  01 00 40 2f 78
               A valid header (Length 5, REQUEST, END_STREAM, Request-ID 1) whose payload
               declares a 64-octet path but supplies two. Server answers:
               RESPONSE 400 + DATA "400 Bad Request: malformed payload: path truncated
               (declared 64 octets, only 2 present)" and keeps the connection open.
```
