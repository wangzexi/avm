#!/usr/bin/env python3
"""用真实网关和子电脑替身验证开发包的代理应用与回滚。"""
import argparse
import hashlib
import json
import os
import plistlib
import socket
import subprocess
import tempfile
import threading
import time
from pathlib import Path

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("bundle", type=Path, help="本次构建的开发版 .app 路径")
bundle = parser.parse_args().bundle.resolve()
contents = bundle / "Contents"
app = contents / "MacOS"
try:
    with (contents / "Info.plist").open("rb") as plist:
        identifier = plistlib.load(plist).get("CFBundleIdentifier")
except (OSError, plistlib.InvalidFileException) as error:
    parser.error(str(error))
if identifier != "local.avm.go.dev":
    parser.error("需要开发版应用包（local.avm.go.dev）")
for binary in (app / "avm", app / "avm-gateway"):
    if not binary.is_file() or not os.access(binary, os.X_OK):
        parser.error(f"缺少可执行文件：{binary}")

scratch = Path(__file__).resolve().parents[1] / ".build-state"
scratch.mkdir(exist_ok=True)
with tempfile.TemporaryDirectory(prefix="ai-cli-", dir=scratch) as temp:
    profile = Path(temp)
    os.chmod(profile, 0o700)
    initial = b'{"outbounds":[],"route":{"final":"avm-block"}}'
    good = b'{"outbounds":[{"type":"block","tag":"a"}],"route":{"final":"a"}}'
    fail = b'{"outbounds":[{"type":"block","tag":"b"}],"route":{"final":"b"}}'
    active = profile / "singbox.json"
    active.write_bytes(initial)
    os.chmod(active, 0o600)
    (profile / "good.json").write_bytes(good)
    (profile / "fail.json").write_bytes(fail)
    server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    server.bind(str(profile / "exec.sock"))
    server.listen(5)
    server.settimeout(0.25)
    stopped = threading.Event()
    probes = []
    status_file = profile / "gateway-status.json"

    def serve():
        while not stopped.is_set():
            try:
                peer, _ = server.accept()
            except socket.timeout:
                continue
            except OSError:
                break
            with peer:
                try:
                    with peer.makefile("rb") as stream:
                        args = json.loads(stream.readline(65536))["argv"]
                        status, output = 0, b""
                        if args[0] == "/usr/bin/curl":
                            probes.append(json.loads(status_file.read_text())["applied_hash"])
                            if active.read_bytes() == good:
                                output = b"ip=192.0.2.1\nloc=BE\n"
                            else:
                                status = 28
                        peer.sendall(b"o" + len(output).to_bytes(4, "big") + output + b"x" + (4).to_bytes(4, "big") + status.to_bytes(4, "big"))
                except (OSError, ValueError, IndexError):
                    pass

    worker = threading.Thread(target=serve, daemon=True)
    worker.start()

    def cli(*args):
        return subprocess.run([str(app / "avm"), "-root", str(profile), "network", "proxy", *args],
                              capture_output=True, text=True, timeout=55)

    proc = None
    left, right = socket.socketpair(socket.AF_UNIX, socket.SOCK_DGRAM)
    try:
        proc = subprocess.Popen([str(app / "avm-gateway"), str(active), "02:00:00:00:00:01"],
                                stdin=left, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        left.close()
        deadline = time.monotonic() + 15
        while not status_file.exists():
            if proc.poll() is not None or time.monotonic() > deadline:
                raise RuntimeError("gateway failed to publish status")
            time.sleep(0.1)
        r = cli("apply", str(profile / "good.json"))
        assert r.returncode == 0 and "192.0.2.1" in r.stdout, (r.returncode, r.stdout, r.stderr)
        assert active.read_bytes() == good
        status = cli("status")
        assert status.returncode == 0 and json.loads(status.stdout)["saved_config_applied"] is True
        r = cli("apply", str(profile / "fail.json"))
        assert r.returncode != 0 and "已恢复并确认" in r.stderr, (r.returncode, r.stdout, r.stderr)
        assert probes == [hashlib.sha256(config).hexdigest() for config in (good, fail)], probes
        assert active.read_bytes() == good
        assert json.loads(status_file.read_text())["applied_hash"] == probes[0]
        print("PASS: packaged AI CLI, real gateway status, guest probe, failed apply and confirmed rollback")
    finally:
        stopped.set()
        server.close()
        if proc is not None and proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
        left.close()
        right.close()
        worker.join(timeout=2)
