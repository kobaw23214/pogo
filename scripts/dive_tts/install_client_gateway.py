"""Install a LAN speech endpoint for one client. Does not restart Pogo or MLX."""
import argparse
import os
from pathlib import Path
import plistlib
import secrets
import shutil
import ssl
import subprocess
import tempfile
import time

from client_gateway import private_ip

HOME = Path.home() / "Library/Application Support/Pogo/DiveSpeech"
NAME = "local.awesomedive.speech-gateway"


def certificates(folder, bind):
    # One short chain per server. Only the server leaf key is retained.
    cert = folder / "server.pem"
    key = folder / "server.key"
    root = folder / "root.pem"
    if any(p.exists() for p in (cert, key, root)):
        if any(p.is_symlink() or not p.is_file() for p in (cert, key, root)):
            raise SystemExit("Incomplete certificate installation")
    else:
        with tempfile.TemporaryDirectory(dir=folder) as tmp:
            def run(*args):
                subprocess.run(["openssl", *args], check=True, cwd=tmp, stdout=subprocess.DEVNULL)

            params = ["-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes", "-sha256"]
            run("req", "-x509", *params, "-subj", "/CN=AwesomeDive Speech Root",
                "-days", "1825", "-keyout", "root.key", "-out", "root.pem",
                "-addext", "basicConstraints=critical,CA:TRUE,pathlen:0", "-addext", "keyUsage=critical,keyCertSign,cRLSign")
            run("req", "-new", *params, "-subj", "/CN=AwesomeDive Speech",
                "-keyout", "server.key", "-out", "leaf.csr")
            Path(tmp,"leaf.ext").write_text("basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\n"
                                           f"extendedKeyUsage=serverAuth\nsubjectAltName=IP:{bind}\n")
            run("x509", "-req", "-in", "leaf.csr", "-CA", "root.pem", "-CAkey", "root.key",
                "-CAcreateserial", "-extfile", "leaf.ext", "-out", "server.pem", "-days", "825", "-sha256")
            for out in (cert, key, root):
                Path(tmp, out.name).replace(out)
    subprocess.run(["openssl", "verify", "-verify_ip", bind, "-CAfile", str(root), str(cert)], check=True)
    ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER).load_cert_chain(cert, key)
    return cert, key


def install(bind, client, port):
    os.umask(0o077)
    python = HOME / "venv/bin/python"
    upstream = HOME / "key"
    folder = HOME / "client-gateway"
    if not python.exists() or not upstream.is_file() or upstream.stat().st_mode & 0o077:
        raise SystemExit("Set up the local Pogo speech worker first")
    if folder.is_symlink() or not 1024 <= port <= 65535 or client == bind:
        raise SystemExit("Check install directory, addresses and port")
    folder.mkdir(exist_ok=True, mode=0o700)
    token = folder / "client.token"
    if not token.exists():
        with token.open("x") as f:
            f.write(secrets.token_hex(32) + "\n")
    if token.is_symlink() or token.stat().st_mode & 0o077:
        raise SystemExit("Review client token permissions")
    cert, key = certificates(folder, bind)
    script = folder / "client_gateway.py"
    source = Path(__file__).with_name(script.name).read_bytes()
    plist = Path.home() / "Library/LaunchAgents" / (NAME + ".plist")
    plist.parent.mkdir(exist_ok=True)
    domain = f"gui/{os.getuid()}"
    args = [python, "-Bu", script, "--bind", bind, "--allow", client, "--port", port, "--cert-file",
            cert, "--private-key-file", key, "--token-file", token, "--key-file", upstream]
    spec = dict(Label=NAME, WorkingDirectory=str(folder), RunAtLoad=True, KeepAlive=True,
                ProgramArguments=list(map(str, args)), ThrottleInterval=15, ProcessType="Interactive")
    loaded = not subprocess.run(["launchctl", "print", domain + "/" + NAME], capture_output=True).returncode
    if plist.is_symlink() or script.is_symlink() or ((loaded or plist.exists()) and
            (not plist.exists() or plistlib.loads(plist.read_bytes()).get("WorkingDirectory") != str(folder))):
        raise SystemExit("LaunchAgent label is already in use")
    if loaded:
        if plistlib.loads(plist.read_bytes()) == spec and script.read_bytes() == source:
            return
        subprocess.run(["launchctl", "bootout", domain + "/" + NAME], check=True)
    script.write_bytes(source)
    plist.write_bytes(plistlib.dumps(spec))
    for delay in (0, .25, .5, 1, 2):
        time.sleep(delay)
        result = subprocess.run(["launchctl", "bootstrap", domain, str(plist)], capture_output=True)
        if result.returncode == 0:
            return
    result.check_returncode()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--bind", required=True, type=private_ip)
    parser.add_argument("--allow", required=True, type=private_ip)
    parser.add_argument("--port", type=int, default=19887)
    opts = parser.parse_args()
    install(opts.bind, opts.allow, opts.port)
