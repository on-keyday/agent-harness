#!/usr/bin/env python3
"""shape-proxy: a TCP hop with one-way delay and a rate limit, for measuring a
client (WebUI, TUI, CLI) on a slow link against a local harness.

usage: scripts/shape-proxy.py LISTEN_PORT TARGET_PORT DELAY_MS RATE_KBIT [LOG]

Listens on 127.0.0.1:LISTEN_PORT and forwards to 127.0.0.1:TARGET_PORT. Each
direction is shaped on its own: a chunk leaves at
max(arrival + DELAY_MS, previous departure + bytes*8/RATE_KBIT), so DELAY_MS is
ONE-WAY (100 = a 200 ms round trip). The queue in front of the rate limit is
unbounded: a deep buffer, as on a mobile link, never a drop, so this models
delay and bandwidth and NOT loss (scripts/netem-lab does loss, between the
server and a runner).

With LOG, every connection's bytes up/down (cumulative, and since the last
line) are appended every 2 s; a WebSocket is the long-lived connection there.

Point a browser at http://127.0.0.1:LISTEN_PORT/ (the page and its WebSocket
both cross the hop), or a client at ws:127.0.0.1:LISTEN_PORT-*.
Measured with it (2026-12-08, 1000 kbit, 100 ms): a Reattach to a session with
a full 1 MiB ring moved 1.07 MB in ~8.5 s; a task-list poll issued meanwhile
took 6.16 s instead of 1.14 s.
"""
import asyncio, sys, time

LP, TP, DELAY, RATE = int(sys.argv[1]), int(sys.argv[2]), float(sys.argv[3]) / 1000, float(sys.argv[4]) * 1000
LOG = open(sys.argv[5], "a", buffering=1) if len(sys.argv) > 5 else None
conn_no = 0


def log(*a):
    if LOG:
        LOG.write(f"{time.time():.3f} " + " ".join(str(x) for x in a) + "\n")


async def pump(r, w, name, stats):
    q = asyncio.Queue()
    next_free = [0.0]

    async def sender():
        while True:
            item = await q.get()
            if item is None:
                try:
                    w.close()
                except Exception:
                    pass
                return
            due, data = item
            now = time.monotonic()
            if due > now:
                await asyncio.sleep(due - now)
            try:
                w.write(data)
                await w.drain()
            except Exception:
                return
            stats[name] += len(data)

    t = asyncio.create_task(sender())
    try:
        while True:
            data = await r.read(1460)
            if not data:
                break
            now = time.monotonic()
            start = max(now + DELAY, next_free[0])
            next_free[0] = start + len(data) * 8 / RATE
            await q.put((next_free[0], data))
    except Exception:
        pass
    await q.put(None)
    await t


async def handle(cr, cw):
    global conn_no
    conn_no += 1
    n = conn_no
    try:
        sr, sw = await asyncio.open_connection("127.0.0.1", TP)
    except Exception as e:
        log(n, "dial failed", e)
        cw.close()
        return
    stats = {"up": 0, "down": 0}
    log(n, "open")

    async def reporter():
        last = dict(stats)
        while True:
            await asyncio.sleep(2)
            log(n, f"up={stats['up']} (+{stats['up']-last['up']}) down={stats['down']} (+{stats['down']-last['down']})")
            last = dict(stats)

    rep = asyncio.create_task(reporter())
    await asyncio.gather(pump(cr, sw, "up", stats), pump(sr, cw, "down", stats))
    rep.cancel()
    log(n, "close", stats)


async def main():
    srv = await asyncio.start_server(handle, "127.0.0.1", LP)
    log("listening", LP, "->", TP, "delay", DELAY, "rate", RATE)
    async with srv:
        await srv.serve_forever()


asyncio.run(main())
