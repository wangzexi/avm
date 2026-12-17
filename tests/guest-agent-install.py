"""Exercise installer staging and rollback without touching a real LaunchAgent."""

import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import tempfile


with tempfile.TemporaryDirectory(prefix="guest-agent-install-") as scratch:
    fixture = Path(scratch).resolve()
    home = fixture / "Guest User"
    shutil.copy("scripts/install-guest-agent.sh", fixture)
    source_agent = fixture / "avm-agent"
    source_agent.write_bytes(b"first agent")
    launchctl = fixture / "launchctl"
    launchctl.write_text("""#!/bin/bash
case "$1" in
    print) test -f "$HOME/loaded" ;;
    bootout) unlink "$HOME/loaded" ;;
    bootstrap)
        if test -f "$HOME/interrupt-once"; then
            unlink "$HOME/interrupt-once"
            kill -TERM "$PPID"
            exit 1
        fi
        if test -f "$HOME/reject-once"; then
            unlink "$HOME/reject-once"
            exit 1
        fi
        touch "$HOME/loaded"
        ;;
    *) exit 2 ;;
esac
""")
    launchctl.chmod(0o700)
    env = dict(os.environ, HOME=str(home), PATH=f"{fixture}:{os.environ['PATH']}")
    command = ["bash", fixture / "install-guest-agent.sh"]
    subprocess.run(command, env=env, check=True, capture_output=True)
    agent = home / "Library/Application Support/avm/avm-agent"
    plist = home / "Library/LaunchAgents/local.avm.guest.plist"
    previous = plist.read_bytes()
    assert plistlib.loads(previous)["ProgramArguments"] == [str(agent)]
    assert agent.read_bytes() == b"first agent"
    assert (home / "loaded").is_file()

    source_agent.write_bytes(b"second agent")
    (home / "reject-once").touch()
    failure = subprocess.run(command, env=env, capture_output=True)
    assert failure.returncode != 0
    assert agent.read_bytes() == b"first agent"
    assert plist.read_bytes() == previous
    assert (home / "loaded").is_file()
    assert not list(agent.parent.glob("install.*"))

    (home / "interrupt-once").touch()
    interrupted = subprocess.run(command, env=env, capture_output=True)
    assert interrupted.returncode == 143
    assert agent.read_bytes() == b"first agent"
    assert plist.read_bytes() == previous
    assert (home / "loaded").is_file()
    assert not list(agent.parent.glob("install.*"))

    subprocess.run(command, env=env, check=True, capture_output=True)
    assert agent.read_bytes() == b"second agent"
    assert (home / "loaded").is_file()

print("PASS: Guest Agent registration, rollback on rejection or TERM, and successful retry")
