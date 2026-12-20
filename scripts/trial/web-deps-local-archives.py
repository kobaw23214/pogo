"""Local repositories for web-deps-local.cjs, packed as people pack them: a
Maven repository below the folders it was packed with, a Go download cache and
a folder of Python packages in one gzipped archive, a folder of Python packages
again (one of them with other content), npm's cache, and a repository with a
link in it.
The same Maven repository again with a pom and a jar of other content, which
are compared one by one; and a lock file of npm to fill in from.
Usage: python3 -I web-deps-local-archives.py <dir>
       (writes m2.tar.gz, m2-changed.tar.gz, go-and-py.tar.gz, py-again.tar,
       npm-cache.tar, with-link.tar, package-lock.json)"""
import gzip, io, sys, tarfile

WHEN = 1788249600  # 2026-09-01

def pack(path, files, gzipped=False, links=()):
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.PAX_FORMAT) as out:
        for name, content in files:
            if name.endswith("/"):
                info = tarfile.TarInfo(name.rstrip("/"))
                info.type, info.mode, info.mtime = tarfile.DIRTYPE, 0o755, WHEN
                out.addfile(info)
                continue
            data = content.encode() if isinstance(content, str) else content
            info = tarfile.TarInfo(name)
            info.size, info.mode, info.mtime = len(data), 0o644, WHEN
            out.addfile(info, io.BytesIO(data))
        for name, target in links:
            info = tarfile.TarInfo(name)
            info.type, info.linkname, info.mtime = tarfile.SYMTYPE, target, WHEN
            out.addfile(info)
    data = raw.getvalue()
    if gzipped:
        data = gzip.compress(data, mtime=0)
    with open(path, "wb") as f:
        f.write(data)

def pom(group, artifact, version, parent=None, slf4j="2.0.13", tag=None):
    head = f"  <parent>\n    <groupId>{parent}</groupId>\n    <artifactId>parent</artifactId>\n    <version>7</version>\n  </parent>" if parent else f"  <groupId>{group}</groupId>"
    lines = [
        "<project>", "  <modelVersion>4.0.0</modelVersion>", head, f"  <artifactId>{artifact}</artifactId>", f"  <version>{version}</version>",
        "  <dependencies>", "    <dependency>", "      <groupId>org.slf4j</groupId>", "      <artifactId>slf4j-api</artifactId>", f"      <version>{slf4j}</version>", "    </dependency>",
        "    <dependency>", "      <groupId>com.fasterxml.jackson.core</groupId>", "      <artifactId>jackson-databind</artifactId>", "      <version>2.17.2</version>", "    </dependency>",
        "  </dependencies>", "  <scm>", f"    <tag>{tag or 'v' + version}</tag>", "  </scm>", "</project>",
    ]
    return "\n".join(lines) + "\n"

out = sys.argv[1]
m2 = "home/me/.m2/repository/"
pack(f"{out}/m2.tar.gz", [
    (m2, None),
    (m2 + "org/example/lib/1.0/lib-1.0.pom", pom("org.example", "lib", "1.0")),
    (m2 + "org/example/lib/1.0/lib-1.0.pom.sha1", "9b2f7e1c0b6f1c3d4e5f6a7b8c9d0e1f2a3b4c5d"),
    (m2 + "org/example/lib/1.0/lib-1.0.jar", b"PK\x03\x04 jar of lib 1.0" * 64),
    (m2 + "org/example/lib/1.0/lib-1.0.jar.sha1", "0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d"),
    (m2 + "org/example/lib/1.0/lib-1.0-sources.jar", b"PK\x03\x04 sources of lib 1.0" * 32),
    (m2 + "org/example/lib/1.0/_remote.repositories", "lib-1.0.jar>central=\nlib-1.0.pom>central=\n"),
    (m2 + "org/example/lib/1.0/._lib-1.0.jar", b"\x00\x05\x16\x07 resource fork"),
    (m2 + "org/example/lib/maven-metadata-central.xml", "<metadata><versioning><versions><version>1.0</version><version>1.1</version></versions></versioning></metadata>"),
    (m2 + "org/example/lib/resolver-status.properties", "maven-metadata-central.xml.lastUpdated=1788249600000\n"),
    (m2 + "org/example/lib/2.0-SNAPSHOT/lib-2.0-SNAPSHOT.jar", b"PK\x03\x04 snapshot"),
    (m2 + "org/example/lib/2.0-SNAPSHOT/lib-2.0-SNAPSHOT.pom", pom("org.example", "lib", "2.0-SNAPSHOT")),
    (m2 + "org/example/app/3.1/app-3.1.pom", pom("", "app", "3.1", parent="org.example")),
    (m2 + "org/example/app/3.1/app-3.1.jar", b"PK\x03\x04 jar of app 3.1" * 48),
    (m2 + "org/example/gone/1.0/gone-1.0.jar.lastUpdated", "#NOTE: This is a Maven Resolver internal implementation file\n"),
    (m2 + ".DS_Store", b"\x00\x00\x00\x01Bud1"),
    ("home/me/.m2/notes/README.md", "what is in this repository\n"),
], gzipped=True)

# The same repository, with the pom of lib 1.0 and its jar published again.
pack(f"{out}/m2-changed.tar.gz", [
    (m2 + "org/example/lib/1.0/lib-1.0.pom", pom("org.example", "lib", "1.0", slf4j="2.0.16", tag="v1.0-r2")),
    (m2 + "org/example/lib/1.0/lib-1.0.jar", b"PK\x03\x04 jar of lib 1.0, built again" * 64),
    (m2 + "org/example/lib/1.0/lib-1.0-sources.jar", b"PK\x03\x04 sources of lib 1.0" * 32),
    (m2 + "org/example/util/2.4/util-2.4.pom", pom("org.example", "util", "2.4")),
    (m2 + "org/example/util/2.4/util-2.4.jar", b"PK\x03\x04 jar of util 2.4" * 48),
], gzipped=True)

go = "go/pkg/mod/cache/download/"
pack(f"{out}/go-and-py.tar.gz", [
    (go + "golang.org/x/text/@v/list", "v0.14.0\n"),
    (go + "golang.org/x/text/@v/v0.14.0.info", '{"Version":"v0.14.0","Time":"2023-10-11T00:00:00Z"}'),
    (go + "golang.org/x/text/@v/v0.14.0.mod", "module golang.org/x/text\n\ngo 1.18\n"),
    (go + "golang.org/x/text/@v/v0.14.0.zip", b"PK\x03\x04 zip of golang.org/x/text" * 64),
    (go + "golang.org/x/text/@v/v0.14.0.ziphash", "h1:ScX5w1eTa3QqT8oi6+ziP7dTV1S2+ALU0bI+0zXKWiQ=\n"),
    (go + "golang.org/x/text/@v/v0.14.0.lock", ""),
    (go + "github.com/!burnt!sushi/toml/@v/list", "v1.3.2\n"),
    (go + "github.com/!burnt!sushi/toml/@v/v1.3.2.info", '{"Version":"v1.3.2","Time":"2023-06-09T00:00:00Z"}'),
    (go + "github.com/!burnt!sushi/toml/@v/v1.3.2.mod", "module github.com/BurntSushi/toml\n\ngo 1.16\n"),
    (go + "github.com/!burnt!sushi/toml/@v/v1.3.2.zip", b"PK\x03\x04 zip of toml" * 64),
    (go + "sumdb/sum.golang.org/lookup/golang.org/x/text@v0.14.0", "1234\ngolang.org/x/text v0.14.0 h1:...\n"),
    ("wheels/requests-2.32.3-py3-none-any.whl", b"PK\x03\x04 requests wheel" * 40),
    ("wheels/python_dateutil-2.9.0.post0-py2.py3-none-any.whl", b"PK\x03\x04 dateutil wheel" * 40),
    ("wheels/six-1.16.0.tar.gz", b"\x1f\x8b six sdist" * 30),
], gzipped=True)

pack(f"{out}/py-again.tar", [
    ("pkgs/six-1.16.0.tar.gz", b"\x1f\x8b six sdist, built again" * 30),
    ("pkgs/idna-3.7-py3-none-any.whl", b"PK\x03\x04 idna wheel" * 40),
])

pack(f"{out}/npm-cache.tar", [
    (".npm/_cacache/index-v5/3a/7f/0c1d2e3f", '{"key":"make-fetch-happen:request-cache:https://registry.npmjs.org/left-pad"}'),
    (".npm/_cacache/content-v2/sha512/aa/bb/ccddeeff", b"\x1f\x8b left-pad"),
])

pack(f"{out}/with-link.tar", [
    ("repository/org/example/lib/1.0/lib-1.0.pom", pom("org.example", "lib", "1.0")),
    ("repository/org/example/lib/1.0/lib-1.0.jar", b"PK\x03\x04 jar"),
], links=[("repository/org/example/lib/latest", "1.0")])
# A lock file of npm: two packages from the registry, one for another platform,
# one from git.
with open(f"{out}/package-lock.json", "w") as f:
    f.write("""{"name":"app","lockfileVersion":3,"packages":{
  "":{"name":"app","version":"1.0.0"},
  "node_modules/left-pad":{"version":"1.3.0","resolved":"https://registry.npmjs.org/left-pad/-/left-pad-1.3.0.tgz"},
  "node_modules/@esbuild/linux-x64":{"version":"0.21.5","resolved":"https://registry.npmjs.org/@esbuild/linux-x64/-/linux-x64-0.21.5.tgz","optional":true,"os":["linux"],"cpu":["x64"]},
  "node_modules/@esbuild/win32-x64":{"version":"0.21.5","resolved":"https://registry.npmjs.org/@esbuild/win32-x64/-/win32-x64-0.21.5.tgz","optional":true,"os":["win32"],"cpu":["x64"]},
  "node_modules/gitdep":{"version":"1.0.0","resolved":"git+ssh://git@example.com/gitdep.git#abc"}
}}
""")
print("written")
