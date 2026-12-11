"""Live AVM smoke check. Start the guest with network-lab.conf before running."""
import os
import socket
import subprocess
import sys
import uuid

root = os.path.expanduser("~/Library/Application Support/avm-dev")
binary = sys.argv[1] if len(sys.argv) > 1 else root + "/AVM-Go.app/Contents/MacOS/avm"
name = "avm-" + uuid.uuid4().hex[:12] + ".test"


def handshake(listener):
    conn, _ = listener.accept()
    conn.settimeout(4)
    wire = conn.makefile("rb")
    try:
        assert wire.read(3) == b"\x05\x01\x00"
        conn.sendall(b"\x05\x00")
        first = b"\x05\x01\x00\x03\x0bsecond.test\x04\x38"
        assert wire.read(len(first)) == first
        conn.sendall(b"\x05\x00\x00\x01" + bytes(6))
        assert wire.read(3) == b"\x05\x01\x00"
        conn.sendall(b"\x05\x00")
        assert wire.read(4) == b"\x05\x01\x00\x01"
        destination = wire.read(6)
    except BaseException:
        wire.close()
        conn.close()
        raise
    return conn, wire, destination


with socket.create_server(("127.0.0.1", 41089)) as listener:
    listener.settimeout(8)
    profile = ["-root", sys.argv[2]] if len(sys.argv) > 2 else []
    command = [binary, *profile, "exec", "--", "/usr/bin/curl", "-4", "--noproxy", "*",
               "-fsS", "--max-time", "10", f"http://{name}:8081/"]
    with subprocess.Popen(command, stdout=subprocess.PIPE) as proc:
        try:
            question = b"".join(bytes([len(label)]) + label.encode() for label in name.split("."))
            question += bytes.fromhex("0000010001")
            saw_dns = False
            # macOS may send background queries between the test DNS and HTTP requests.
            for _ in range(32):
                conn, wire, destination = handshake(listener)
                with conn, wire:
                    if destination == bytes.fromhex("010101010035"):
                        conn.sendall(b"\x05\x00\x00\x01" + bytes(6))
                        query = wire.read(int.from_bytes(wire.read(2), "big"))
                        if query[12:12 + len(question)] != question:
                            continue
                        saw_dns = True
                        answer = query[:2] + bytes.fromhex("81800001000100000000") + question
                        answer += bytes.fromhex("c00c000100010000003c0004c000027b")
                        conn.sendall(len(answer).to_bytes(2, "big") + answer)
                    elif destination == bytes.fromhex("c000027b1f91"):
                        assert saw_dns
                        conn.sendall(b"\x05\x00\x00\x01" + bytes(6))
                        assert wire.readline().startswith(b"GET / HTTP/")
                        while wire.readline() not in (b"\r\n", b""):
                            pass
                        conn.sendall(b"HTTP/1.1 200 OK\r\nContent-Length: 8\r\nConnection: close\r\n\r\navm-test")
                        break
                    else:
                        conn.sendall(b"\x05\x01\x00\x01" + bytes(6))
            else:
                raise AssertionError("Guest did not complete the DNS and HTTP test")
            out, _ = proc.communicate(timeout=12)
            assert proc.returncode == 0 and out == b"avm-test", (proc.returncode, out)
        finally:
            if proc.poll() is None:
                proc.kill()
print("PASS: guest system DNS and transparent TCP via both SOCKS hops")
