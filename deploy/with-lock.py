#!/usr/bin/env python3
"""Runs a command holding an exclusive lock on a file, so two deploys from the
laptop never install hopper or run the box's install at the same time.
Usage: deploy/with-lock.py <lock file> <command> [args...]"""
import fcntl
import os
import subprocess
import sys
import time

WAIT = 15 * 60


def main() -> int:
    if len(sys.argv) < 3:
        print(__doc__, file=sys.stderr)
        return 2
    path, cmd = sys.argv[1], sys.argv[2:]
    os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
    with open(path, "a") as lock:
        deadline = time.monotonic() + WAIT
        waiting = False
        while True:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except BlockingIOError:
                if not waiting:
                    print(f"another deploy holds {path}; waiting for it", file=sys.stderr)
                    waiting = True
                if time.monotonic() > deadline:
                    print(f"DEPLOY FAILED: another deploy held {path} for 15 minutes", file=sys.stderr)
                    return 1
                time.sleep(1)
        # The command shares the lock, so it is held until the command exits
        # even if this wrapper is killed first.
        return subprocess.call(cmd, pass_fds=(lock.fileno(),))


if __name__ == "__main__":
    sys.exit(main())
