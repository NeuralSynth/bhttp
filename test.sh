#!/usr/bin/env bash
# End-to-end tests for bserve and bcurl. Run from the project directory:
#   ./test.sh
# Builds both programs, starts a server on a spare port, and checks every
# behaviour SPEC.md promises: keep-alive, 404, 400 on malformed frames,
# unknown frame types skipped, bodies chunked across DATA frames, HEAD.
set -euo pipefail
cd "$(dirname "$0")"
export MSYS_NO_PATHCONV=1   # Git Bash on Windows: keep /style.css as a path, not C:/...

PORT=${PORT:-9123}
go build -o bserve ./cmd/bserve
go build -o bcurl ./cmd/bcurl
go test ./wire/

./bserve ./www "$PORT" 2> server.log &
SRV=$!
trap 'kill $SRV 2>/dev/null; wait $SRV 2>/dev/null || true; rm -f www/big.bin out.tmp err.tmp server.log' EXIT
sleep 0.5

pass() { echo "PASS  $1"; }
fail() { echo "FAIL  $1"; echo "--- server.log ---"; cat server.log; exit 1; }

# 1. Plain GET returns the file byte for byte.
./bcurl "localhost:$PORT/index.html" > out.tmp
cmp -s out.tmp www/index.html && pass "GET /index.html body matches file" || fail "GET body differs"

# 2. Directory maps to index.html.
./bcurl "localhost:$PORT/" > out.tmp
cmp -s out.tmp www/index.html && pass "GET / serves index.html" || fail "GET / wrong"

# 3. Missing file: 404 and exit code 22.
set +e; ./bcurl "localhost:$PORT/missing.html" > out.tmp 2> err.tmp; rc=$?; set -e
[ "$rc" -eq 22 ] && grep -q "^404 Not Found" out.tmp && pass "GET missing file -> 404, exit 22" || fail "404 handling (rc=$rc)"

# 4. Keep-alive: three requests, one connection, bodies concatenated in order.
./bcurl "localhost:$PORT/index.html" /style.css /index.html > out.tmp
cat www/index.html www/style.css www/index.html | cmp -s - out.tmp \
  && [ "$(grep -c 'connection opened' server.log)" -eq 4 ] \
  && pass "three requests reuse one connection" || fail "keep-alive"

# 5. Unknown frame type is skipped and the request after it still works.
./bcurl --send-unknown-frame "localhost:$PORT/index.html" > out.tmp 2> err.tmp
cmp -s out.tmp www/index.html && grep -q "skipping unknown frame type 0x7e" server.log \
  && pass "unknown frame type 0x7e skipped cleanly" || fail "unknown frame skip"

# 6. Malformed REQUEST gets 400, connection stays open, next request succeeds.
./bcurl --send-malformed "localhost:$PORT/index.html" > out.tmp 2> err.tmp
cmp -s out.tmp www/index.html && grep -q "server answered 400 Bad Request and the connection is still open" err.tmp \
  && pass "malformed frame -> 400, connection kept open" || fail "malformed frame handling"

# 7. A body larger than one frame is split across DATA frames and reassembled.
head -c 50000 /dev/urandom > www/big.bin
./bcurl -v "localhost:$PORT/big.bin" > out.tmp 2> err.tmp
cmp -s out.tmp www/big.bin && [ "$(grep -c '^<< DATA' err.tmp)" -eq 4 ] \
  && pass "50000-octet body arrives in 4 DATA frames, intact" || fail "chunked body"

# 8. HEAD returns headers with END_STREAM and no body.
./bcurl -X HEAD -v "localhost:$PORT/index.html" > out.tmp 2> err.tmp
[ ! -s out.tmp ] && grep -q "content-length: $(stat -c %s www/index.html)" err.tmp \
  && grep -q "^<< RESPONSE.*END_STREAM" err.tmp \
  && pass "HEAD: headers only, END_STREAM on RESPONSE" || fail "HEAD"

# 9. Path traversal cannot escape the root.
set +e; ./bcurl "localhost:$PORT/../../go.mod" > out.tmp 2>/dev/null; rc=$?; set -e
[ "$rc" -eq 22 ] && pass "/../../go.mod does not escape root" || fail "traversal (rc=$rc)"

# 10. Over-long Length field: 400 then close.
python3 - "$PORT" <<'PY'
import socket, sys
s = socket.create_connection(("localhost", int(sys.argv[1])))
s.sendall(bytes([0x00,0x40,0x01, 0x01, 0x01, 0x00,0x00,0x09]))  # Length 16385
data = b""
while True:
    chunk = s.recv(4096)
    if not chunk: break
    data += chunk
assert data[3] == 0x02 and data[8:10] == b"\x01\x90", data[:12]   # RESPONSE, status 400
assert b"frame length exceeds" in data
PY
pass "Length > 16384 -> 400 and close"

echo
echo "all tests passed"
