"""Two exported caches for web-deps-base.cjs, as a proxy writes them: the first
goes into the base library, the second has a file of text and a jar that are
there with other content, lists of versions with one more, and new things.
Usage: python3 -I web-deps-archives.py <dir>  (writes first.tar and second.tar)"""
import hashlib, io, json, sys, tarfile

def archive(path, things, fetched):
    blobs, lines = {}, []
    for key, content, fixed, media in things:
        data = content.encode() if isinstance(content, str) else content
        digest = hashlib.sha256(data).hexdigest()
        blobs[digest] = data
        line = {"key": key, "sha256": digest, "size": len(data), "fixed": fixed, "fetched": fetched}
        if media:
            line["media"] = media
        lines.append(json.dumps(line, separators=(",", ":")))
    about = {"format": "pogo-web-deps-cache", "version": 1, "kinds": ["maven", "go", "pypi", "npm"],
             "blobs": len(blobs), "bytes": sum(len(b) for b in blobs.values()), "created": fetched}
    with tarfile.open(path, "w", format=tarfile.PAX_FORMAT) as out:
        def member(name, data):
            info = tarfile.TarInfo(name)
            info.size, info.mode = len(data), 0o600
            out.addfile(info, io.BytesIO(data))
        member("pogo-web-deps.json", json.dumps(about).encode())
        for digest, data in blobs.items():
            member("blobs/" + digest, data)
        member("entries.jsonl", ("\n".join(lines) + "\n").encode())

def pom(version, name):
    return f"""<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>org.example</groupId>
  <artifactId>lib</artifactId>
  <version>{version}</version>
  <name>{name}</name>
  <dependencies>
    <dependency>
      <groupId>org.slf4j</groupId>
      <artifactId>slf4j-api</artifactId>
      <version>2.0.13</version>
    </dependency>
  </dependencies>
</project>
"""

def npm(versions):
    doc = {"name": "left-pad", "dist-tags": {"latest": versions[-1]}, "versions": {}, "time": {"modified": "2026-11-20T00:00:00Z"}}
    for v in versions:
        doc["versions"][v] = {"name": "left-pad", "version": v, "dist": {"tarball": f"https://registry.npmjs.org/left-pad/-/left-pad-{v}.tgz", "integrity": "sha512-" + hashlib.sha512(f"left-pad-{v}".encode()).hexdigest()[:40]}}
        doc["time"][v] = "2026-01-01T00:00:00Z"
    return json.dumps(doc)

six = json.dumps({"versions": ["1.16.0"], "files": [{"name": "six-1.16.0-py2.py3-none-any.whl", "url": "https://files.pythonhosted.org/packages/six-1.16.0-py2.py3-none-any.whl", "hashes": {"sha256": hashlib.sha256(b"six wheel").hexdigest()}}]})

out = sys.argv[1]
archive(f"{out}/first.tar", [
    ("maven/org/example/lib/1.0/lib-1.0.pom", pom("1.0", "lib"), True, ""),
    ("maven/org/example/lib/1.0/lib-1.0.jar", b"PK\x03\x04 jar of lib 1.0, built on the first machine" * 40, True, ""),
    ("go/example.com/mod/@v/list", "v1.0.0\nv1.1.0\n", False, ""),
    ("go/example.com/mod/@v/v1.1.0.zip", b"PK\x03\x04 module zip v1.1.0" * 30, True, ""),
    ("go/example.com/mod/@v/v1.1.0.mod", "module example.com/mod\n\ngo 1.22\n", True, ""),
    ("npm/full/left-pad", npm(["1.3.0"]), False, "application/json"),
    ("npm/file/left-pad/left-pad-1.3.0.tgz", b"\x1f\x8b left-pad 1.3.0" * 20, True, ""),
    ("pypi/page/six", six, False, ""),
    ("pypi/file/six/six-1.16.0-py2.py3-none-any.whl", b"six wheel", True, ""),
], "2026-11-20T08:00:00Z")
archive(f"{out}/second.tar", [
    ("maven/org/example/lib/1.0/lib-1.0.pom", pom("1.0", "lib (rebuilt on the second machine)"), True, ""),
    ("maven/org/example/lib/1.0/lib-1.0.jar", b"PK\x03\x04 jar of lib 1.0, built on the second machine" * 41, True, ""),
    ("maven/org/example/lib/1.1/lib-1.1.pom", pom("1.1", "lib"), True, ""),
    ("maven/org/example/lib/1.1/lib-1.1.jar", b"PK\x03\x04 jar of lib 1.1" * 40, True, ""),
    ("go/example.com/mod/@v/list", "v1.1.0\nv1.2.0\n", False, ""),
    ("go/example.com/mod/@v/v1.2.0.zip", b"PK\x03\x04 module zip v1.2.0" * 30, True, ""),
    ("go/example.com/mod/@v/v1.2.0.mod", "module example.com/mod\n\ngo 1.23\n", True, ""),
    ("npm/full/left-pad", npm(["1.3.0", "1.3.1"]), False, "application/json"),
    ("npm/file/left-pad/left-pad-1.3.1.tgz", b"\x1f\x8b left-pad 1.3.1" * 20, True, ""),
    ("pypi/page/six", six, False, ""),
], "2026-11-25T08:00:00Z")
print("written")
