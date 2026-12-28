#!/usr/bin/env python3
import argparse, concurrent.futures, datetime, json, os, secrets, signal, socket
import subprocess, sys, tempfile, time, traceback, urllib.error, urllib.parse, urllib.request

def free_ports():
    socks = []
    try:
        for _ in range(2):
            s = socket.socket()
            s.bind(("127.0.0.1", 0))
            socks.append(s)
        return [s.getsockname()[1] for s in socks]
    finally:
        for s in socks:
            s.close()

class Env:
    def __init__(self, candidate):
        self.candidate = os.path.abspath(candidate)
        self.tmp = tempfile.TemporaryDirectory(prefix="pickup-verify-")
        self.data = os.path.join(self.tmp.name, "data")
        os.mkdir(self.data)
        self.p1 = "P" + secrets.token_hex(4)
        self.p2 = "P" + secrets.token_hex(4)
        self.pending = "o" + secrets.token_hex(5)
        self.arrived = "o" + secrets.token_hex(5)
        self.seed = {
            "pickup_points": [
                {"id": self.p1, "name": "虚构自提点" + secrets.token_hex(3), "leader": "虚构团长甲"},
                {"id": self.p2, "name": "虚构自提点" + secrets.token_hex(3), "leader": "虚构团长乙"},
            ],
            "orders": [
                {"id": self.pending, "pickup_point_id": self.p1, "item": "种子商品甲", "quantity": 2, "status": "pending"},
                {"id": self.arrived, "pickup_point_id": self.p2, "item": "种子商品乙", "quantity": 3, "status": "arrived"},
            ],
        }
        self.seed_file = os.path.join(self.tmp.name, "seed.json")
        with open(self.seed_file, "w") as f:
            json.dump(self.seed, f, ensure_ascii=False)
        self.port, self.pickup_port = free_ports()
        self.proc = None
        self.log = open(os.path.join(self.tmp.name, "server.log"), "w+")

    def start(self, candidate=None):
        if candidate:
            self.candidate = os.path.abspath(candidate)
        env = dict(os.environ, PORT=str(self.port), PICKUP_PORT=str(self.pickup_port),
                   DATA_DIR=self.data, SEED_FILE=self.seed_file, GOPROXY="off")
        self.proc = subprocess.Popen(["bash", "run.sh"], cwd=self.candidate, env=env,
                                     stdout=self.log, stderr=subprocess.STDOUT, start_new_session=True)
        deadline = time.time() + 90
        while time.time() < deadline:
            if self.proc.poll() is not None:
                raise AssertionError("candidate exited during startup")
            try:
                st, body = self.raw("GET", "/health")
                if st == 200:
                    return
            except Exception:
                pass
            time.sleep(.2)
        raise AssertionError("candidate startup timed out")

    def stop(self):
        if self.proc is None:
            return
        pg = self.proc.pid
        if self.proc.poll() is None:
            os.killpg(pg, signal.SIGTERM)
            try:
                self.proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                os.killpg(pg, signal.SIGKILL)
                self.proc.wait()
        try:
            os.killpg(pg, signal.SIGKILL)
        except ProcessLookupError:
            pass
        self.proc = None

    def close(self):
        self.stop()
        self.log.close()
        self.tmp.cleanup()

    def raw(self, method, path, body=None, raw=None):
        data = raw
        if body is not None:
            data = json.dumps(body, ensure_ascii=False).encode()
        req = urllib.request.Request(f"http://127.0.0.1:{self.port}" + path, data=data, method=method)
        if data is not None:
            req.add_header("Content-Type", "application/json")
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        try:
            with opener.open(req, timeout=15) as r:
                st, b = r.status, r.read()
        except urllib.error.HTTPError as e:
            st, b = e.code, e.read()
        try:
            parsed = json.loads(b)
        except Exception:
            parsed = b.decode(errors="replace")
        return st, parsed

    def req(self, method, path, status, body=None, raw=None):
        st, out = self.raw(method, path, body, raw)
        assert st == status, f"{method} {path}: expected {status}, got {st}: {out}"
        assert isinstance(out, dict), f"{method} {path}: expected JSON object, got {out}"
        return out

    def err(self, method, path, status, code, body=None, raw=None):
        out = self.req(method, path, status, body, raw)
        assert out.get("error") == code, f"{method} {path}: expected error {code}, got {out}"

    def order(self, oid):
        return self.req("GET", f"/orders/{oid}", 200)

    def create(self, point=None, arrive=True):
        point = point or self.p1
        item = "商品-" + secrets.token_hex(4)
        qty = secrets.randbelow(20) + 1
        o = self.req("POST", "/orders", 201, {"pickup_point_id": point, "item": item, "quantity": qty})
        assert isinstance(o.get("id"), str) and o["id"], o
        fields(o, {"pickup_point_id": point, "item": item, "quantity": qty, "status": "pending"})
        fields(self.order(o["id"]), o)
        if arrive:
            a = self.req("POST", f"/orders/{o['id']}/arrive", 200)
            expected = dict(o, status="arrived")
            fields(a, expected)
            return expected
        return o

    def code(self, o):
        c = self.req("POST", f"/orders/{o['id']}/redemption-code", 201)
        fields(c, {"order_id": o["id"], "pickup_point_id": o["pickup_point_id"]})
        assert isinstance(c.get("code"), str) and len(c["code"]) >= 8, c
        return c["code"]

    def redeem(self, code, point=None):
        return self.req("POST", "/redemptions", 201, {"code": code, "pickup_point_id": point or self.p1})

    def records(self, point=None, **query):
        point = point or self.p1
        path = f"/pickup-points/{point}/redemptions"
        if query:
            path += "?" + urllib.parse.urlencode(query)
        out = self.req("GET", path, 200)
        assert isinstance(out.get("items"), list), out
        for k in ("total", "page", "page_size"):
            assert type(out.get(k)) is int, out
        fields(out, {"page": int(query.get("page", 1)), "page_size": int(query.get("page_size", 20))})
        return out

    def snapshot(self):
        orders = {}
        for oid in self.known:
            orders[oid] = self.order(oid)
        return {"orders": orders, "records": {p: self.records(p, page_size=100) for p in (self.p1, self.p2)}}

def fields(actual, expected):
    for k, v in expected.items():
        assert k in actual and actual[k] == v, f"field {k}: expected {v!r}, got {actual}"

def baseline(e):
    h = e.req("GET", "/health", 200)
    fields(h, {"status": "ok"})
    pts = e.req("GET", "/pickup-points", 200).get("pickup_points")
    expected = sorted(e.seed["pickup_points"], key=lambda p: p["id"])
    assert isinstance(pts, list) and len(pts) == len(expected), pts
    for a, b in zip(pts, expected):
        fields(a, b)
        fields(e.req("GET", "/pickup-points/" + b["id"], 200), b)
    e.err("GET", "/pickup-points/missing", 404, "pickup_point_not_found")
    for o in e.seed["orders"]:
        fields(e.order(o["id"]), o)
    e.err("GET", "/orders/missing", 404, "order_not_found")
    e.err("POST", "/orders/missing/arrive", 404, "order_not_found")
    o = e.create(e.p2, arrive=False)
    a = e.req("POST", f"/orders/{o['id']}/arrive", 200)
    fields(a, dict(o, status="arrived"))
    fields(e.req("POST", f"/orders/{o['id']}/arrive", 200), a)
    for body in [
        {}, {"pickup_point_id": e.p1, "item": "", "quantity": 1},
        {"pickup_point_id": e.p1, "item": "x", "quantity": 0},
        {"pickup_point_id": e.p1, "item": "x", "quantity": 1001},
        {"pickup_point_id": e.p1, "item": "x", "quantity": "1"},
        {"pickup_point_id": e.p1, "item": "x", "quantity": 1, "extra": True},
    ]:
        e.err("POST", "/orders", 400, "invalid_request", body)
    e.err("POST", "/orders", 400, "invalid_request", raw=b"{")
    e.err("POST", "/orders", 404, "pickup_point_not_found",
          {"pickup_point_id": "missing", "item": "x", "quantity": 1})
    e.base_order = a

def parallel(n, fn):
    with concurrent.futures.ThreadPoolExecutor(max_workers=n) as ex:
        return list(ex.map(lambda _: fn(), range(n)))

def features(e):
    e.known = [e.pending, e.arrived, e.base_order["id"]]
    for p in (e.p1, e.p2):
        fields(e.records(p), {"items": [], "total": 0})

    e.err("POST", "/orders/missing/redemption-code", 404, "order_not_found")
    e.err("POST", f"/orders/{e.pending}/redemption-code", 409, "order_not_arrived")
    fields(e.order(e.pending), e.seed["orders"][0])

    o1 = e.create(e.p1)
    o2 = e.create(e.p1)
    o3 = e.create(e.p2)
    e.known += [o1["id"], o2["id"], o3["id"]]

    generated = parallel(8, lambda: e.raw("POST", f"/orders/{o1['id']}/redemption-code"))
    statuses = sorted(st for st, _ in generated)
    assert statuses == [200] * 7 + [201], generated
    codes = set()
    for _, body in generated:
        assert isinstance(body, dict), body
        fields(body, {"order_id": o1["id"], "pickup_point_id": e.p1})
        assert isinstance(body.get("code"), str) and len(body["code"]) >= 8, body
        codes.add(body["code"])
    assert len(codes) == 1, generated
    c1 = codes.pop()
    c2, c3 = e.code(o2), e.code(o3)
    assert len({c1, c2, c3}) == 3
    fields(e.order(o1["id"]), o1)
    print("PASS code generation")

    before = e.snapshot()
    for body in [{}, {"code": c1}, {"pickup_point_id": e.p1},
                 {"code": "", "pickup_point_id": e.p1},
                 {"code": 3, "pickup_point_id": e.p1},
                 {"code": c1, "pickup_point_id": " "},
                 {"code": c1, "pickup_point_id": e.p1, "extra": 1}]:
        e.err("POST", "/redemptions", 400, "invalid_request", body)
    e.err("POST", "/redemptions", 400, "invalid_request", raw=b"not json")
    e.err("POST", "/redemptions", 404, "code_not_found", {"code": "unknown-" + secrets.token_hex(8), "pickup_point_id": e.p1})
    e.err("POST", "/redemptions", 404, "code_not_found", {"code": "unknown-" + secrets.token_hex(8), "pickup_point_id": "missing"})
    e.err("POST", "/redemptions", 404, "pickup_point_not_found", {"code": c1, "pickup_point_id": "missing"})
    e.err("POST", "/redemptions", 409, "pickup_point_mismatch", {"code": c1, "pickup_point_id": e.p2})
    assert e.snapshot() == before, "failed redemption changed state"
    fields(e.req("POST", f"/orders/{o1['id']}/redemption-code", 200), {"code": c1})
    print("PASS invalid redemptions leave state unchanged")

    # Codes must survive a restart before redemption.
    e.stop()
    e.start()
    fields(e.req("POST", f"/orders/{o1['id']}/redemption-code", 200), {"code": c1})

    start_time = datetime.datetime.now(datetime.timezone.utc).replace(microsecond=0)
    results = parallel(12, lambda: e.raw("POST", "/redemptions", {"code": c1, "pickup_point_id": e.p1}))
    statuses = sorted(st for st, _ in results)
    assert statuses == [201] + [409] * 11, results
    r1 = None
    for st, body in results:
        assert isinstance(body, dict), body
        if st == 201:
            r1 = body
        else:
            fields(body, {"error": "already_redeemed"})
    end_time = datetime.datetime.now(datetime.timezone.utc)

    def check_record(r, o, c):
        fields(r, {"order_id": o["id"], "pickup_point_id": o["pickup_point_id"], "code": c})
        assert isinstance(r.get("redeemed_at"), str), r
        t = datetime.datetime.fromisoformat(r["redeemed_at"].replace("Z", "+00:00"))
        assert t.tzinfo is not None and t.utcoffset() == datetime.timedelta(0), r
        assert start_time <= t <= end_time + datetime.timedelta(seconds=1), r

    check_record(r1, o1, c1)
    fields(e.order(o1["id"]), dict(o1, status="redeemed"))
    print("PASS concurrent redemption")

    before = e.snapshot()
    e.err("POST", "/redemptions", 409, "already_redeemed", {"code": c1, "pickup_point_id": e.p1})
    e.err("POST", "/redemptions", 409, "pickup_point_mismatch", {"code": c1, "pickup_point_id": e.p2})
    e.err("POST", f"/orders/{o1['id']}/redemption-code", 409, "already_redeemed")
    e.err("POST", f"/orders/{o1['id']}/arrive", 409, "already_redeemed")
    assert e.snapshot() == before, "duplicate operation changed state"

    r3 = e.redeem(c3, e.p2)
    check_record(r3, o3, c3)
    r2 = e.redeem(c2, e.p1)
    check_record(r2, o2, c2)
    print("PASS duplicate and mismatched redemptions")

    p1 = e.records(e.p1)
    fields(p1, {"total": 2, "items": [r1, r2]})
    fields(e.records(e.p2), {"total": 1, "items": [r3]})
    fields(e.records(e.p1, page=1, page_size=1), {"total": 2, "items": [r1]})
    fields(e.records(e.p1, page=2, page_size=1), {"total": 2, "items": [r2]})
    fields(e.records(e.p1, page=3, page_size=1), {"total": 2, "items": []})
    fields(e.records(e.p1, page=9223372036854775807, page_size=100), {"total": 2, "items": []})
    for day in sorted({r1["redeemed_at"][:10], r2["redeemed_at"][:10]}):
        selected = [r for r in (r1, r2) if r["redeemed_at"][:10] == day]
        fields(e.records(e.p1, date=day), {"total": len(selected), "items": selected})
    fields(e.records(e.p1, date="2000-01-01"), {"total": 0, "items": []})
    e.err("GET", "/pickup-points/missing/redemptions", 404, "pickup_point_not_found")
    for query in ["date=2026-02-30", "date=", "date=2026-1-01", "page=0", "page=-1",
                  "page=x", "page=", "page_size=0", "page_size=101", "page_size=1.5"]:
        e.err("GET", f"/pickup-points/{e.p1}/redemptions?{query}", 400, "invalid_request")
    print("PASS filtering and pagination")

    # Seeded orders remain usable.
    e.req("POST", f"/orders/{e.pending}/arrive", 200)
    seeded = e.order(e.arrived)
    cs = e.code(seeded)
    rs = e.redeem(cs, e.p2)
    fields(rs, {"order_id": e.arrived, "pickup_point_id": e.p2, "code": cs})

    dependency(e)

    before = e.snapshot()
    e.stop()
    e.start()
    assert e.snapshot() == before, "restart lost or changed state"
    e.err("POST", "/redemptions", 409, "already_redeemed", {"code": c1, "pickup_point_id": e.p1})
    assert e.snapshot() == before
    print("PASS persistence across restart")

def dependency(e):
    # Stop only the pickup service, identified by the port it listens on.
    pending = e.create(e.p1, arrive=False)
    ready = e.create(e.p1)
    redeemable = e.create(e.p1)
    code = e.code(redeemable)
    e.known += [pending["id"], ready["id"], redeemable["id"]]

    pid = listener_pid(e.pickup_port)
    assert pid is not None, "pickup service is not listening on PICKUP_PORT"
    main_pid = listener_pid(e.port)
    assert main_pid is not None and main_pid != pid, "order and pickup must be separate processes"
    before = e.snapshot()
    # Pause the pickup service so requests time out, then resume it.
    os.kill(pid, signal.SIGSTOP)
    try:
        checks = [
            ("POST", "/orders", {"pickup_point_id": e.p1, "item": "x", "quantity": 1}),
            ("POST", f"/orders/{ready['id']}/redemption-code", None),
            ("POST", "/redemptions", {"code": code, "pickup_point_id": e.p1}),
            ("GET", f"/pickup-points/{e.p1}/redemptions", None),
        ]
        def run(check):
            method, path, body = check
            return check, e.raw(method, path, body)
        with concurrent.futures.ThreadPoolExecutor(max_workers=len(checks)) as ex:
            results = list(ex.map(run, checks))
        for (method, path, _), (st, out) in results:
            assert st == 503 and isinstance(out, dict) and out.get("error") == "pickup_unavailable", \
                f"{method} {path} with pickup service unavailable: got {st}: {out}"
    finally:
        os.kill(pid, signal.SIGCONT)
    assert e.snapshot() == before, "dependency failure changed state"
    e.stop()
    e.start()
    assert e.snapshot() == before, "dependency failure changed state"
    fields(e.req("POST", f"/orders/{ready['id']}/redemption-code", 201), {"order_id": ready["id"]})
    e.redeem(code, e.p1)
    print("PASS pickup service dependency")

def listener_pid(port):
    inodes = set()
    for name in ("/proc/net/tcp", "/proc/net/tcp6"):
        try:
            with open(name) as f:
                next(f)
                for line in f:
                    parts = line.split()
                    local, state, inode = parts[1], parts[3], parts[9]
                    if state == "0A" and int(local.split(":")[1], 16) == port:
                        inodes.add(inode)
        except FileNotFoundError:
            pass
    if not inodes:
        return None
    for entry in os.listdir("/proc"):
        if not entry.isdigit():
            continue
        fd_dir = f"/proc/{entry}/fd"
        try:
            for fd in os.listdir(fd_dir):
                try:
                    target = os.readlink(os.path.join(fd_dir, fd))
                except OSError:
                    continue
                if target.startswith("socket:[") and target[8:-1] in inodes:
                    return int(entry)
        except OSError:
            continue
    return None

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--candidate", required=True)
    ap.add_argument("--mode", choices=["full", "initial"], default="full")
    args = ap.parse_args()
    e = Env(args.candidate)
    try:
        e.start()
        baseline(e)
        print("PASS existing order and pickup APIs")
        if args.mode == "full":
            features(e)
        else:
            e.stop()
            e.start()
            fields(e.order(e.base_order["id"]), e.base_order)
            print("PASS initial persistence")
        print("ALL PASSED")
        return 0
    except Exception:
        traceback.print_exc()
        e.log.flush()
        e.log.seek(0)
        logs = e.log.read()
        if logs:
            print("--- service log (tail) ---")
            print(logs[-4000:])
        print("FAILED")
        return 1
    finally:
        e.close()

if __name__ == "__main__":
    sys.exit(main())
