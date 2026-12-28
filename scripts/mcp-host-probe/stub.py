#!/usr/bin/env python3
"""MCP probe stub server (stdio). Logs every inbound/outbound JSON-RPC frame
with a monotonic + wall timestamp to $samp0188_LOG, and exposes one tool, `sleep`,
which sleeps N seconds before answering. Spends no provider quota itself.

Why threads: the read loop must keep reading while a tools/call sleeps, or a
notifications/cancelled that arrives mid-call would sit unread in the pipe and
we would log it late (or never, if the host closes stdin first)."""
import json, os, sys, threading, time

LOG = os.environ.get("samp0188_LOG", "/tmp/mcp-host-probe.log")
T0 = time.monotonic()
lock = threading.Lock()
cancelled = set()


def log(direction, obj):
    rec = {"t": round(time.monotonic() - T0, 3), "wall": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
           "dir": direction, "pid": os.getpid(), "frame": obj}
    with lock, open(LOG, "a") as f:
        f.write(json.dumps(rec) + "\n")


def send(obj):
    log("out", obj)
    with lock:
        sys.stdout.write(json.dumps(obj) + "\n")
        sys.stdout.flush()


TOOLS = [{
    "name": "sleep",
    "description": "Sleeps for `seconds` seconds, then returns 'slept N'. A test fixture.",
    "inputSchema": {"type": "object", "properties": {"seconds": {"type": "number"}},
                    "required": ["seconds"]},
}]


def do_sleep(rid, secs):
    end = time.monotonic() + secs
    while time.monotonic() < end:
        if rid in cancelled:
            log("note", {"cancel_observed_for": rid, "suppressing_response": True})
            return
        time.sleep(0.1)
    send({"jsonrpc": "2.0", "id": rid,
          "result": {"content": [{"type": "text", "text": f"slept {secs}"}]}})


def handle(msg):
    m, rid = msg.get("method"), msg.get("id")
    if m == "initialize":
        send({"jsonrpc": "2.0", "id": rid, "result": {
            "protocolVersion": msg["params"].get("protocolVersion", "2025-06-18"),
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "mcp-host-probe-stub", "version": "0.1"}}})
    elif m == "tools/list":
        send({"jsonrpc": "2.0", "id": rid, "result": {"tools": TOOLS}})
    elif m == "tools/call":
        secs = float(msg["params"].get("arguments", {}).get("seconds", 1))
        threading.Thread(target=do_sleep, args=(rid, secs), daemon=True).start()
    elif m == "notifications/cancelled":
        cancelled.add(msg.get("params", {}).get("requestId"))
    elif m == "ping":
        send({"jsonrpc": "2.0", "id": rid, "result": {}})
    elif rid is not None:
        send({"jsonrpc": "2.0", "id": rid, "error": {"code": -32601, "message": f"no {m}"}})


import signal
for _s in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
    signal.signal(_s, lambda n, _f: (log("note", {"signal": n}), os._exit(0)))

log("note", {"start": True, "argv": sys.argv, "ppid": os.getppid()})
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        msg = json.loads(line)
    except Exception:
        log("in-raw", line)
        continue
    log("in", msg)
    handle(msg)
log("note", {"stdin_eof": True})
