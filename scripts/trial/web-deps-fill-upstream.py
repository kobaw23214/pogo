"""A fake set of repositories for web-deps-fill.sh: Maven, npm, PyPI and Go,
with a little of each, answering a little slowly so that a fill can be watched.
It also writes the files that a fill is given: a project's pom.xml,
package-lock.json, requirements.txt and go.sum.

Usage: python3 -I web-deps-fill-upstream.py <port> <files dir> <address of this server as the proxy sees it>
"""
import hashlib
import http.server
import json
import pathlib
import sys
import time

PORT, FILES, SEEN_AS = int(sys.argv[1]), pathlib.Path(sys.argv[2]), sys.argv[3].rstrip("/")
DELAY = 0.35  # of each answer, so that a fill takes a few seconds

served = {}  # path -> (media, bytes)


def put(path, content, media="application/octet-stream"):
    served[path] = (media, content.encode() if isinstance(content, str) else content)


# ── Maven ──────────────────────────────────────────────────────────────────
def pom(group, artifact, version, body=""):
    return f"<project><modelVersion>4.0.0</modelVersion><groupId>{group}</groupId><artifactId>{artifact}</artifactId><version>{version}</version>{body}</project>\n"


def dependency(group, artifact, version="", more=""):
    v = f"<version>{version}</version>" if version else ""
    return f"<dependency><groupId>{group}</groupId><artifactId>{artifact}</artifactId>{v}{more}</dependency>"


def maven(group, artifact, version, body="", jar=True):
    base = f"/maven2/{group.replace('.', '/')}/{artifact}/{version}/{artifact}-{version}"
    put(base + ".pom", pom(group, artifact, version, body), "text/xml")
    if jar:
        put(base + ".jar", b"PK\x03\x04" + f"{artifact}-{version}".encode() * 64)


maven("org.acme", "parent", "1", "<packaging>pom</packaging><properties><lib.version>1.0</lib.version></properties>"
      "<dependencyManagement><dependencies>" + dependency("org.acme", "lib-b", "2.0") + "</dependencies></dependencyManagement>", jar=False)
maven("org.acme", "lib-a", "1.0", "<dependencies>" + dependency("org.acme", "lib-c", "1.1") + dependency("org.acme", "lib-only-for-tests", "1.0", "<scope>test</scope>") + "</dependencies>")
maven("org.acme", "lib-b", "2.0")
maven("org.acme", "lib-c", "1.1")
maven("org.acme", "test-kit", "1.0")
for name, version in [("maven-resources-plugin", "3.4.0"), ("maven-compiler-plugin", "3.15.0"), ("maven-surefire-plugin", "3.5.4"), ("maven-jar-plugin", "3.5.0")]:
    maven("org.apache.maven.plugins", name, version, "<packaging>maven-plugin</packaging>")

project = pom("org.acme", "shop", "1.0",
              "<parent><groupId>org.acme</groupId><artifactId>parent</artifactId><version>1</version></parent><dependencies>"
              + dependency("org.acme", "lib-a", "${lib.version}") + dependency("org.acme", "lib-b")
              + dependency("org.acme", "test-kit", "1.0", "<scope>test</scope>") + dependency("org.acme", "ghost", "9.9") + "</dependencies>")

# ── npm ────────────────────────────────────────────────────────────────────
def integrity(content):
    import base64
    return "sha512-" + base64.b64encode(hashlib.sha512(content).digest()).decode()


lock_packages = {"": {"name": "shop-web", "version": "1.0.0"}}
for name, version, platform in [("left-pad", "1.3.0", None), ("is-odd", "3.0.1", None), ("is-number", "7.0.0", None),
                                ("@esbuild/linux-x64", "0.21.5", ("linux", "x64")), ("@esbuild/linux-arm64", "0.21.5", ("linux", "arm64")),
                                ("@esbuild/darwin-arm64", "0.21.5", ("darwin", "arm64"))]:
    short = name.split("/")[-1]
    file = f"{short}-{version}.tgz"
    content = b"\x1f\x8b" + f"{name}@{version}".encode() * 64
    put(f"/npm/{name}/-/{file}", content)
    version_doc = {"name": name, "version": version, "dist": {"tarball": f"{SEEN_AS}/npm/{name}/-/{file}", "integrity": integrity(content), "shasum": hashlib.sha1(content).hexdigest()}}
    if platform:
        version_doc["os"], version_doc["cpu"] = [platform[0]], [platform[1]]
    doc = {"name": name, "dist-tags": {"latest": version}, "versions": {version: version_doc}, "time": {"modified": "2026-11-01T00:00:00Z", version: "2026-01-01T00:00:00Z"}}
    put("/npm/" + name.replace("/", "%2f"), json.dumps(doc), "application/json")
    entry = {"version": version, "resolved": f"https://registry.npmjs.org/{name}/-/{file}", "integrity": integrity(content)}
    if platform:
        entry.update({"optional": True, "os": [platform[0]], "cpu": [platform[1]]})
    lock_packages["node_modules/" + name] = entry
lock = {"name": "shop-web", "version": "1.0.0", "lockfileVersion": 3, "requires": True, "packages": lock_packages}

# ── PyPI ───────────────────────────────────────────────────────────────────
def project_page(name, files):
    listed = []
    for filename in files:
        content = f"{filename} content".encode() * 32
        put(f"/pypi/files/{filename}", content)
        listed.append({"filename": filename, "url": f"{SEEN_AS}/pypi/files/{filename}", "hashes": {"sha256": hashlib.sha256(content).hexdigest()}})
    versions = sorted({f.split("-")[1] if f.endswith(".whl") else f.rsplit("-", 1)[1].removesuffix(".tar.gz") for f in files})
    put(f"/pypi/simple/{name}/", json.dumps({"meta": {"api-version": "1.1"}, "name": name, "versions": versions, "files": listed}), "application/vnd.pypi.simple.v1+json")


project_page("six", ["six-1.16.0-py2.py3-none-any.whl", "six-1.16.0.tar.gz"])
project_page("fastmath", ["fastmath-2.0.0-cp311-cp311-manylinux_2_17_x86_64.whl", "fastmath-2.0.0-cp311-cp311-manylinux_2_17_aarch64.whl",
                          "fastmath-2.0.0-cp311-cp311-macosx_11_0_arm64.whl", "fastmath-2.0.0-cp312-cp312-manylinux_2_17_x86_64.whl", "fastmath-2.0.0.tar.gz"])
requirements = "# pinned with pip freeze\nsix==1.16.0\nfastmath==2.0.0\nrequests>=2.0\n"

# ── Go ─────────────────────────────────────────────────────────────────────
put("/go/github.com/acme/util/@v/v1.2.0.info", '{"Version":"v1.2.0","Time":"2026-01-01T00:00:00Z"}', "application/json")
put("/go/github.com/acme/util/@v/v1.2.0.mod", "module github.com/acme/util\n\ngo 1.22\n\nrequire golang.org/x/text v0.14.0\n", "text/plain")
put("/go/github.com/acme/util/@v/v1.2.0.zip", b"PK\x03\x04 github.com/acme/util@v1.2.0" * 32, "application/zip")
put("/go/golang.org/x/text/@v/v0.14.0.mod", "module golang.org/x/text\n\ngo 1.18\n", "text/plain")
go_sum = ("github.com/acme/util v1.2.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"
          "github.com/acme/util v1.2.0/go.mod h1:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=\n"
          "golang.org/x/text v0.14.0/go.mod h1:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC=\n")

FILES.mkdir(parents=True, exist_ok=True)
(FILES / "pom.xml").write_text(project)
(FILES / "package-lock.json").write_text(json.dumps(lock, indent=2))
(FILES / "requirements.txt").write_text(requirements)
(FILES / "go.sum").write_text(go_sum)


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        found = served.get(self.path)
        time.sleep(DELAY)
        if not found:
            self.send_error(404)
            return
        media, content = found
        self.send_response(200)
        self.send_header("Content-Type", media)
        self.send_header("Content-Length", str(len(content)))
        self.end_headers()
        self.wfile.write(content)

    def log_message(self, *args):
        pass


http.server.ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
