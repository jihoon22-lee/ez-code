#!/usr/bin/env python3
"""A pinned OpenCode binary that reports another version: a stand-in for a build no pin names.

    native-version-proxy.py <opencode binary> <version> [arguments...]

`--version` prints <version>. `serve --hostname H --port P` starts the real
binary's serve on a free loopback port and answers on H:P for it, passing
every request and response through unchanged (event streams as they come)
except GET /api/info, whose version field says <version>. Any other command
runs the real binary.

The real serve stays in this process's group, as the Daemon expects of a
Provider: it ends the group when this process ends. It also dies with this
process (PR_SET_PDEATHSIG), and this process ends when it does.
"""

import ctypes
import http.client
import json
import os
import signal
import socket
import subprocess
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HOP = {"connection", "keep-alive", "proxy-connection", "transfer-encoding", "te", "trailer", "upgrade", "content-length"}


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def die_with_parent():
    ctypes.CDLL(None, use_errno=True).prctl(1, signal.SIGKILL)  # PR_SET_PDEATHSIG


def serve(binary, version, args):
    host = args[args.index("--hostname") + 1]
    port = int(args[args.index("--port") + 1])
    upstream = free_port()
    child = subprocess.Popen([binary, "serve", "--hostname", "127.0.0.1", "--port", str(upstream)], preexec_fn=die_with_parent)
    signal.signal(signal.SIGTERM, lambda *_: (child.terminate(), os._exit(0)))
    deadline = time.monotonic() + 60
    while True:
        try:
            socket.create_connection(("127.0.0.1", upstream), timeout=1).close()
            break
        except OSError:
            if child.poll() is not None or time.monotonic() > deadline:
                sys.exit(f"the real serve did not start (exit {child.poll()})")
            time.sleep(0.1)

    class Proxy(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def forward(self):
            length = int(self.headers.get("Content-Length") or 0)
            body = self.rfile.read(length) if length else None
            headers = {k: v for k, v in self.headers.items() if k.lower() not in HOP and k.lower() != "host"}
            connection = http.client.HTTPConnection("127.0.0.1", upstream, timeout=None)
            try:
                connection.request(self.command, self.path, body, headers)
                response = connection.getresponse()
                info = self.command == "GET" and self.path.split("?", 1)[0] == "/api/info" and response.status == 200
                if info or response.getheader("Content-Length") is not None:
                    data = response.read()
                    if info:
                        document = json.loads(data)
                        for target in (document, document.get("data")):
                            if isinstance(target, dict) and "version" in target:
                                target["version"] = version
                        data = json.dumps(document).encode()
                    self.send_response(response.status, response.reason)
                    for k, v in response.getheaders():
                        if k.lower() not in HOP:
                            self.send_header(k, v)
                    self.send_header("Content-Length", str(len(data)))
                    self.end_headers()
                    self.wfile.write(data)
                    return
                # A stream (the event stream): passed on as it comes, ended by closing.
                self.close_connection = True
                self.send_response(response.status, response.reason)
                for k, v in response.getheaders():
                    if k.lower() not in HOP:
                        self.send_header(k, v)
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.flush()
                while chunk := response.read1(65536):
                    self.wfile.write(chunk)
                    self.wfile.flush()
            except (OSError, http.client.HTTPException):
                self.close_connection = True
            finally:
                connection.close()

        do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = do_OPTIONS = forward

    server = ThreadingHTTPServer((host, port), Proxy)
    server.daemon_threads = True
    threading.Thread(target=server.serve_forever, daemon=True).start()
    os._exit(child.wait())


def main():
    binary, version, args = sys.argv[1], sys.argv[2], sys.argv[3:]
    if args == ["--version"]:
        print(version)
        return
    if args[:1] == ["serve"] and "--hostname" in args and "--port" in args and "--help" not in args:
        serve(binary, version, args)
        return
    os.execv(binary, [binary, *args])


if __name__ == "__main__":
    main()
