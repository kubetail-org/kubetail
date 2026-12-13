"""Start a process that picks its own local port, and learn the port.

Each process binds port 0 and prints the port it got. A port picked here and
handed over could be taken by another process before it is bound.
"""

import queue
import re
import subprocess
import threading
import time
from contextlib import contextmanager

import requests

_SERVE_STARTED = re.compile(r"Started kubetail dashboard on http://[^/]+:(\d+)/")
_FORWARDING = re.compile(r"Forwarding from 127\.0\.0\.1:(\d+) ")


@contextmanager
def serve(cli, env, timeout=15):
    """Run `kubetail serve` on a port of its choosing and yield its base URL
    once /healthz answers 200."""
    with _reporting_port(
        [cli, "serve", "--port", "0", "--skip-open"],
        _SERVE_STARTED,
        timeout,
        env=env,
        stderr=subprocess.PIPE,
    ) as port:
        base_url = f"http://localhost:{port}"
        wait_healthy(base_url, "kubetail serve", timeout)
        yield base_url


def wait_healthy(base_url, what, timeout=15):
    """Wait until base_url's /healthz answers 200."""
    deadline = time.monotonic() + timeout
    while True:
        try:
            if requests.get(f"{base_url}/healthz", timeout=1).status_code == 200:
                return
        except requests.RequestException:
            pass
        if time.monotonic() > deadline:
            raise RuntimeError(f"{what} never became healthy")
        time.sleep(0.2)


@contextmanager
def port_forward(kubeconfig, namespace, target, remote_port, timeout=15):
    """Run `kubectl port-forward` to target on a local port of kubectl's
    choosing and yield that port once kubectl listens on it."""
    with _reporting_port(
        [
            "kubectl",
            f"--kubeconfig={kubeconfig}",
            "-n",
            namespace,
            "port-forward",
            target,
            f":{remote_port}",
        ],
        _FORWARDING,
        timeout,
        stdout=subprocess.PIPE,
    ) as port:
        yield port


@contextmanager
def _reporting_port(argv, pattern, timeout, **popen):
    """Start argv and yield the port from the first line of its piped stream
    that matches pattern. The stream is read to its end, so a process that
    keeps writing to it never blocks on a full pipe."""
    proc = subprocess.Popen(argv, text=True, **popen)
    stream = proc.stdout or proc.stderr
    found = queue.Queue()

    def read():
        for line in stream:
            m = pattern.search(line)
            if m:
                found.put(int(m.group(1)))
        found.put(None)

    reader = threading.Thread(target=read, daemon=True)
    reader.start()
    try:
        try:
            port = found.get(timeout=timeout)
        except queue.Empty:
            port = None
        if port is None:
            raise RuntimeError(f"{argv[0]} never reported its port")
        yield port
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        reader.join()
        stream.close()
