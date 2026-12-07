import hmac
import http.server
import json
import os
import queue
import secrets
import shutil
import sys
import tempfile
import threading

CLIENT = '''#!/usr/bin/env python3
import json
import sys
import urllib.error
import urllib.request

if len(sys.argv) != 2:
    sys.exit("usage: host-open <http(s)://url>")
request = urllib.request.Request(
    ENDPOINT, data=json.dumps({"url": sys.argv[1]}).encode(),
    headers={"Authorization": "Bearer " + TOKEN, "Content-Type": "application/json"},
)
try:
    with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(request, timeout=15) as response:
        response.read()
except (OSError, urllib.error.URLError):
    sys.exit("host-open: could not open URL in host Firefox; check the dcx session")
'''

replies = queue.Queue()
token = secrets.token_hex(32)
directory = tempfile.mkdtemp(prefix="dcx-browser-", dir="/tmp")


def read_replies():
    for line in sys.stdin:
        replies.put(json.loads(line))
    shutil.rmtree(directory)
    os._exit(0)


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        if self.path != "/open":
            self.send_error(404)
            return
        authorization = self.headers.get("Authorization", "").encode()
        if not hmac.compare_digest(authorization, ("Bearer " + token).encode()):
            self.send_error(403)
            return
        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 16384:
                raise ValueError()
            request = json.loads(self.rfile.read(size))
            url = request["url"]
            if not isinstance(url, str):
                raise ValueError()
        except (ValueError, KeyError, TypeError):
            self.send_error(400)
            return
        print(json.dumps({"url": url}), flush=True)
        try:
            reply = replies.get(timeout=15)
        except queue.Empty:
            self.send_error(504)
            return
        self.send_response(200 if reply.get("ok") else 502)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def setup(self):
        super().setup()
        self.connection.settimeout(20)


try:
    server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
    endpoint = "http://127.0.0.1:%d/open" % server.server_port
    client = CLIENT.replace(
        "import json\n",
        "import json\nENDPOINT = %r\nTOKEN = %r\n" % (endpoint, token),
        1,
    )
    filename = os.path.join(directory, "host-open")
    with open(filename, "w") as stream:
        stream.write(client)
    os.chmod(filename, 0o700)
    for name in ("xdg-open", "open"):
        os.symlink("host-open", os.path.join(directory, name))
    threading.Thread(target=read_replies, daemon=True).start()
    print(json.dumps({"bin": directory}), flush=True)
    server.serve_forever()
finally:
    shutil.rmtree(directory, ignore_errors=True)
