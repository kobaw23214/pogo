"""Build the Go probe the way a build container would: no network, not root, read-only root, capped."""
import io, pathlib, sys, tarfile, time
from harness import *

def run_out(*args):
    r = subprocess.run(list(args), capture_output=True)
    return (r.stdout + r.stderr).decode(errors="replace").strip()

def build(tmp_exec=False):
    vol = PREFIX + "gobuild"
    docker("volume", "rm", "-f", vol, check=False)
    docker("volume", "create", vol)
    docker("run", "--rm", "--network", "none", "--read-only", "--cap-drop", "ALL", "--cap-add", "CHOWN", "--user", "0:0", "-v", f"{vol}:/build",
           "--entrypoint", "/usr/bin/python3", PY_IMAGE, "-I", "-c", "import os; os.chown('/build', 1000, 1000)")
    helper = PREFIX + "gobuild-io"
    docker("rm", "-f", helper, check=False)
    docker("create", "--name", helper, "--network", "none", "-v", f"{vol}:/build", "--entrypoint", "/usr/bin/python3", PY_IMAGE, "-c", "pass")
    src = {"src/" + p.name: (p.read_bytes(), 0o644) for p in (HERE / "goprobe").iterdir()}
    docker("cp", "-", f"{helper}:/build", input_=tar_of(src))
    tmp = "/tmp:rw,nosuid,nodev,size=1g" + (",exec" if tmp_exec else "")
    start = time.time()
    r = run_out("docker", "run", "--rm", "--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
           "--user", "1000:1000", "--memory", "2g", "--cpus", "2", "--pids-limit", "512", "--tmpfs", tmp,
           "-e", "HOME=/tmp", "-e", "GOCACHE=/build/.cache", "-e", "GOPATH=/build/.gopath", "-e", "CGO_ENABLED=0", "-e", "GOFLAGS=-buildvcs=false",
           "-e", "GOTMPDIR=/build/.tmp", "-e", "GOTOOLCHAIN=local", "-e", "GOPROXY=off",
           "-v", f"{vol}:/build", "-w", "/build/src", "golang:1.26-bookworm",
           "sh", "-c", "mkdir -p /build/.tmp /build/out && go build -trimpath -o /build/out/app . && ls -l /build/out/app")
    took = time.time() - start
    raw = subprocess.run(["docker", "cp", f"{helper}:/build/out/app", "-"], capture_output=True)
    docker("rm", "-f", helper, check=False)
    binary = None
    if raw.returncode == 0:
        t = tarfile.open(fileobj=io.BytesIO(raw.stdout))
        m = t.getmembers()[0]
        binary = (t.extractfile(m).read(), m.mode)
    return took, r, binary

if __name__ == "__main__":
    took, out, binary = build()
    print(f"go build (cold cache, no network, 2 CPUs, 2 GB, uid 1000, read-only root): {took:.1f} s")
    print(out)
    if binary:
        (HERE / "goprobe.bin").write_bytes(binary[0])
        print("binary bytes:", len(binary[0]), "mode:", oct(binary[1]))
