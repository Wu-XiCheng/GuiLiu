"""Range-capable static HTTP server for throughput tests.

Usage: python scripts/range_server.py [port] [size_mb] [--rate BYTES_PER_SEC]

The body is synthesized from a repeating 1 MiB block, so a 512 MB test costs
almost no server memory. --rate throttles each connection so pause/resume can
be observed; without it the loopback run finishes faster than a poll interval.
"""

import re
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

BLOCK = bytes(range(256)) * 4096  # 1 MiB
BLOCK_LEN = len(BLOCK)
RANGE_RE = re.compile(r"bytes=(\d*)-(\d*)")


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    total = 0
    honor_range = True
    rate = 0  # bytes per second per connection; 0 = unthrottled

    def log_message(self, fmt, *args):  # keep test output readable
        pass

    def _send_body(self, start: int, end: int):
        remaining = end - start + 1
        offset = start % BLOCK_LEN
        chunk = 65536
        while remaining > 0:
            take = min(chunk, remaining, BLOCK_LEN - offset)
            self.wfile.write(BLOCK[offset:offset + take])
            remaining -= take
            offset = (offset + take) % BLOCK_LEN
            if self.rate:
                time.sleep(take / self.rate)

    def do_HEAD(self):
        self._common(send_body=False)

    def do_GET(self):
        self._common(send_body=True)

    def _common(self, send_body: bool):
        total = self.total
        header = self.headers.get("Range")
        start, end = 0, total - 1
        status = 200
        if header and self.honor_range:
            m = RANGE_RE.fullmatch(header.strip())
            if m:
                first, last = m.groups()
                if first:
                    start = int(first)
                    if last:
                        end = min(int(last), total - 1)
                elif last:  # suffix range: last N bytes
                    start = max(0, total - int(last))
                if start >= total or start > end:
                    self.send_response(416)
                    self.send_header("Content-Range", f"bytes */{total}")
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
                status = 206

        length = end - start + 1
        self.send_response(status)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("Accept-Ranges", "bytes")
        self.send_header("Content-Length", str(length))
        if status == 206:
            self.send_header("Content-Range", f"bytes {start}-{end}/{total}")
        self.end_headers()
        if send_body:
            try:
                self._send_body(start, end)
            except (BrokenPipeError, ConnectionResetError):
                pass


def main() -> None:
    args = sys.argv[1:]
    rate = 0
    if "--rate" in args:
        i = args.index("--rate")
        rate = int(args[i + 1])
        del args[i:i + 2]
    port = int(args[0]) if len(args) > 0 else 8899
    size_mb = int(args[1]) if len(args) > 1 else 200
    Handler.total = size_mb * 1024 * 1024
    Handler.rate = rate
    server = ThreadingHTTPServer(("127.0.0.1", port), Handler)
    server.daemon_threads = True
    note = f", {rate / 1e6:.1f} MB/s per connection" if rate else ""
    print(f"range server on http://127.0.0.1:{port}/file.bin ({size_mb} MiB{note})", flush=True)
    server.serve_forever()


if __name__ == "__main__":
    main()
