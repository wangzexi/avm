#!/usr/bin/env python3
"""Exercise the packaged AI CLI against a real local gateway and a fake guest."""
import hashlib
import json
import os
import socket
import subprocess
import tempfile
import threading
import time
from pathlib import Path

root = Path.home() / "Library/Application Support/avm-dev"
app = Path(os.environ.get("AVM_TEST_APP", root / "AVM-Design-T09-final.app")) / "Contents/MacOS"
with tempfile.TemporaryDirectory(prefix="ai-cli-test-", dir=root) as temp:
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
    left, right = socket.socketpair(socket.AF_UNIX, socket.SOCK_DGRAM)
    proc = subprocess.Popen([str(app / "avm-gateway"), str(active), "02:00:00:00:00:01"],
                            stdin=left, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    left.close()
    server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    server.bind(str(profile / "exec.sock"))
    server.listen(5)
    server.settimeout(0.25)
    stopped = threading.Event()
    mock = {"online": True}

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
                            if mock["online"]:
                                output = b"ip=192.0.2.1\nloc=BE\n"
                            else:
                                status = 28
                        peer.sendall(b"o" + len(output).to_bytes(4, "big") + output + b"x" + (4).to_bytes(4, "big") + status.to_bytes(4, "big"))
                except (OSError, ValueError, IndexError):
                    pass

    worker = threading.Thread(target=serve, daemon=True)
    worker.start()
    def cli(*args):
        return subprocess.run([str(app / "avm"), "-root", str(profile), "proxy", *args],
                              capture_output=True, text=True, timeout=55)
    try:
        deadline = time.monotonic() + 15
        while not (profile / "gateway-status.json").exists():
            if proc.poll() is not None or time.monotonic() > deadline:
                raise RuntimeError("gateway failed to publish status")
            time.sleep(0.1)
        r = cli("apply", str(profile / "good.json"))
        assert r.returncode == 0 and "192.0.2.1" in r.stdout, (r.returncode, r.stdout, r.stderr)
        assert active.read_bytes() == good
        status = cli("status")
        assert status.returncode == 0 and json.loads(status.stdout)["saved_config_applied"] is True
        mock["online"] = False
        r = cli("apply", str(profile / "fail.json"))
        assert r.returncode != 0 and "已恢复并确认" in r.stderr, (r.returncode, r.stdout, r.stderr)
        assert active.read_bytes() == good
        assert json.loads((profile / "gateway-status.json").read_text())["applied_hash"] == hashlib.sha256(good).hexdigest()
        print("PASS: packaged AI CLI, real gateway status, guest probe, failed apply and confirmed rollback")
    finally:
        stopped.set()
        server.close()
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        right.close()
        worker.join(timeout=2)
