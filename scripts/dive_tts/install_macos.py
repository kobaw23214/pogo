"""Install the optional speech worker for the logged-in Apple Silicon user."""
import hashlib
import os
from pathlib import Path
import platform
import plistlib
import secrets
import shutil
import subprocess
import time

NAME = "local.pogo.dive-speech"
HOME = Path.home() / "Library/Application Support/Pogo/DiveSpeech"
FILES = {
    "model.safetensors": "45a5b5ccd3cc473b9d3890ea922937036b56b948e8bd8c678e725329abdd1d00",
    "speech_tokenizer/model.safetensors": "836b7b357f5ea43e889936a3709af68dfe3751881acefe4ecf0dbd30ba571258",
}


def install():
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        raise SystemExit("This worker requires Apple Silicon")
    os.umask(0o077)
    model = HOME / "model"
    python = HOME / "venv/bin/python"
    if not python.exists():
        raise SystemExit("Install the speech venv and weights first (see README.md)")
    for relative, digest in FILES.items():
        with (model / relative).open("rb") as f:
            if hashlib.file_digest(f, "sha256").hexdigest() != digest:
                raise SystemExit("Model checksum mismatch")
    HOME.chmod(0o700)
    key = HOME / "key"
    if not key.exists():
        with key.open("x") as f:
            f.write(secrets.token_hex(32) + "\n")
    if len(key.read_bytes().strip()) != 64 or key.stat().st_mode & 0o077:
        raise SystemExit("Check the speech key and its permissions")
    script = HOME / "service.py"
    plist = Path.home() / "Library/LaunchAgents" / (NAME + ".plist")
    plist.parent.mkdir(parents=True, exist_ok=True)
    spec = dict(Label=NAME, WorkingDirectory=str(HOME), RunAtLoad=True, KeepAlive=True,
                ProgramArguments=[str(python), "-Bu", str(script), "--model", str(model),
                                  "--key-file", str(key)],
                EnvironmentVariables=dict(HF_HUB_OFFLINE="1", TRANSFORMERS_OFFLINE="1",
                                          TOKENIZERS_PARALLELISM="false"),
                ThrottleInterval=10, ProcessType="Interactive",
                StandardOutPath=str(HOME / "stdout.log"), StandardErrorPath=str(HOME / "stderr.log"))
    domain = "gui/" + str(os.getuid())
    target = domain + "/" + NAME
    if plist.exists() and plistlib.loads(plist.read_bytes()).get("WorkingDirectory") != str(HOME):
        raise SystemExit("LaunchAgent label is already in use")
    running = not subprocess.run(["launchctl", "print", target], capture_output=True).returncode
    source = Path(__file__).with_name("service.py")
    if running and plist.is_file() and plistlib.loads(plist.read_bytes()) == spec:
        if script.is_file() and script.read_bytes() == source.read_bytes():
            return
        shutil.copyfile(source, script)
        subprocess.run(["launchctl", "kickstart", "-k", target], check=True)
        return
    if running:
        subprocess.run(["launchctl", "bootout", target], check=True)
    shutil.copyfile(source, script)
    plist.write_bytes(plistlib.dumps(spec))
    # bootout may return while the old label is still being removed.
    for delay in [0, .25, .5, 1, 2]:
        time.sleep(delay)
        result = subprocess.run(["launchctl", "bootstrap", domain, str(plist)], capture_output=True)
        if result.returncode == 0:
            return
    result.check_returncode()


if __name__ == "__main__":
    install()
