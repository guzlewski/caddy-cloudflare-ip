"""Fake Cloudflare for smoke.sh: an HTTPS proxy that answers for www.cloudflare.com itself.

Usage: fake_cloudflare.py DIR

Reads the certificate and its key from DIR/cert.pem and DIR/key.pem, and serves DIR/ips-v4 and DIR/ips-v6 as they are at
each request. Writes its port to DIR/port, and each request for a list to DIR/requests.
"""

import http.server
import pathlib
import ssl
import sys

DIR = pathlib.Path(sys.argv[1])
TLS = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
TLS.load_cert_chain(DIR / "cert.pem", DIR / "key.pem")


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_CONNECT(self):
        if self.path != "www.cloudflare.com:443":
            self.send_error(403)
            return
        self.send_response(200)
        self.end_headers()
        # From here on, the same connection carries the requests for the lists.
        self.request = TLS.wrap_socket(self.connection, server_side=True)
        self.setup()

    def do_GET(self):
        if self.path not in ("/ips-v4", "/ips-v6"):
            self.send_error(404)
            return
        with open(DIR / "requests", "a") as requests:
            print(self.path, file=requests)
        body = (DIR / self.path[1:]).read_bytes()
        self.send_response(200)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
(DIR / "port").write_text(str(server.server_port))
server.serve_forever()
