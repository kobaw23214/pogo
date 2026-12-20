"""Write the in-container supervisor exactly as the runner ships it, plus a copy without the outbound filter."""
import pathlib, re

HERE = pathlib.Path(__file__).resolve().parent
SRC = HERE.parents[2] / "webservice"
guard = re.search(r"const pythonNetworkGuard = `(.*?)`", (SRC / "docker_runner_network.go").read_text(), re.S).group(1)
sup = re.search(r"const pythonSupervisor = pythonNetworkGuard \+ `(.*?)`", (SRC / "docker_runner.go").read_text(), re.S).group(1)
(HERE / "supervisor_current.py").write_text(guard + sup)
relaxed = (guard + sup).replace("    os.setuid(1000)\n    _deny_outbound()\n", "    os.setuid(1000)\n")
assert relaxed != guard + sup, "the supervisor no longer calls _deny_outbound() where this script expects it"
(HERE / "supervisor_relaxed.py").write_text(relaxed)
print("wrote supervisor_current.py and supervisor_relaxed.py")
