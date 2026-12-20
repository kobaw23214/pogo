# The scripted model (mock_model.py) served over HTTPS on every address of its
# container, the way a company's own model service answers inside its network.
# For intranet-model.sh; the certificate is the throwaway one that script makes.
# Usage: python3 intranet-model-server.py <mock_model.py> <port> <cert.pem> <key.pem>
import importlib.util
import ssl
import sys
from http.server import ThreadingHTTPServer

spec = importlib.util.spec_from_file_location("mock_model", sys.argv[1])
mock = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mock)

server = ThreadingHTTPServer(("0.0.0.0", int(sys.argv[2])), mock.Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.minimum_version = ssl.TLSVersion.TLSv1_2
context.load_cert_chain(sys.argv[3], sys.argv[4])
server.socket = context.wrap_socket(server.socket, server_side=True)
print(f"scripted model on https://0.0.0.0:{sys.argv[2]}", flush=True)
server.serve_forever()
