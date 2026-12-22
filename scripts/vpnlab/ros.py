"""Drives a RouterOS terminal the way a person would.

  ros.py <target> login            log in, wait for the prompt
  ros.py <target> run  "<command>" run one command, print what the terminal showed
  ros.py <target> paste            paste stdin, print what the terminal showed

<target> is the unix socket of a serial console, or ssh:<address>.
Environment: ROS_TIMEOUT seconds (120). Logs in as admin without a password.
Exit code 1 when the prompt does not come back in time.
"""
import os
import pty
import re
import select
import socket
import subprocess
import sys
import time

TIMEOUT = float(os.environ.get("ROS_TIMEOUT", "120"))
# +ct200w: no colours, no terminal detection, 200 columns.
USER = "admin+ct200w"
PROMPT = re.compile(r"\[[^\[\]\n]*@[^\[\]\n]*\] (/?[\w /-]*)?> ?$")
SSH = [
    "ssh", "-tt", "-F", "/dev/null", "-o", "UserKnownHostsFile=/dev/null",
    "-o", "StrictHostKeyChecking=no", "-o", "HostKeyAlgorithms=+ssh-rsa",
    "-o", "PubkeyAuthentication=no", "-o", "LogLevel=ERROR", "-l", USER,
]


class Console:
    def __init__(self, target):
        self.deadline = time.monotonic() + TIMEOUT
        self.pending = b""
        if target.startswith("ssh:"):
            self.fd, child = pty.openpty()
            subprocess.Popen(SSH + [target[4:]], stdin=child, stdout=child, stderr=child, start_new_session=True)
            os.close(child)
        else:
            self.sock = socket.socket(socket.AF_UNIX)
            self.sock.connect(target)
            self.fd = self.sock.fileno()

    def send(self, text):
        self.pending += text.encode()

    def read(self, quiet):
        """Sends what is pending and returns what arrives until the terminal has
        been silent for `quiet` seconds. Both directions run together: the echo
        of a paste is far larger than the paste."""
        raw, last = b"", time.monotonic()
        while time.monotonic() < self.deadline and (self.pending or time.monotonic() - last < quiet):
            readable, writable, _ = select.select([self.fd], [self.fd] if self.pending else [], [], 0.1)
            if writable:
                self.pending = self.pending[os.write(self.fd, self.pending[:256]):]
                last = time.monotonic()
            if not readable:
                continue
            try:
                chunk = os.read(self.fd, 65536)
            except OSError:
                break
            if not chunk:
                break
            raw, last = raw + chunk, time.monotonic()
            if b"\x1b[6n" in chunk:  # "where is the cursor": answer like a terminal
                self.send("\x1b[24;200R")
        return clean(raw)

    def login(self):
        self.send("\x03\r")
        tail = ""
        while time.monotonic() < self.deadline:
            shown = self.read(0.7)
            tail = shown[-400:]
            if PROMPT.search(tail):
                return
            end = tail.rstrip(" ")
            if re.search(r"Login: ?$", end):
                self.send(USER + "\r")
            elif re.search(r"new password", end[-80:], re.I):
                self.send("\x03")  # v7 asks for a new password; Ctrl-C keeps the empty one
            elif re.search(r"password: ?$", end, re.I):
                self.send("\r")
            elif re.search(r"\[Y/n\]:? ?$", end):  # license
                self.send("n")
            elif "q to abort" in shown or len(shown) > 200:  # license text, page by page
                self.send("q")
            else:
                self.send("\r")
        sys.exit("ros.py: no prompt; last output: " + repr(tail))

    def until_prompt(self, quiet):
        out = ""
        while time.monotonic() < self.deadline:
            out += self.read(quiet)
            if PROMPT.search(out):
                return out
        print(out)
        sys.exit("ros.py: the prompt did not come back")


def clean(raw):
    # \r starts the line again (RouterOS redraws it for every typed character),
    # so only the last version of each line is kept.
    text = re.sub(r"\x1b\[[0-9;?]*[a-zA-Z]", "", raw.decode("latin1"))
    text = re.sub(r"\r+\n", "\n", text)
    return re.sub(r"(?m)^.*\r(?=.)", "", text).replace("\r", "")


def main():
    if len(sys.argv) < 3:
        sys.exit(__doc__)
    target, action = sys.argv[1], sys.argv[2]
    c = Console(target)
    c.login()
    c.read(0.3)
    if action == "run":
        c.send(sys.argv[3] + "\r")
        print(c.until_prompt(1.0))
    elif action == "paste":
        # Line by line with Enter after each, which is all a terminal paste is.
        for line in sys.stdin.read().splitlines():
            c.send(line + "\r")
        print(c.until_prompt(1.2))
    elif action != "login":
        sys.exit(__doc__)


main()
