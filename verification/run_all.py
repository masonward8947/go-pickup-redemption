#!/usr/bin/env python3
import os, shutil, subprocess, sys, tempfile
from pathlib import Path

root = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(root / "04_verifier"))
from verify import Env, fields

def run(name, candidate, expected, mode="full"):
    p = subprocess.run([sys.executable, str(root / "04_verifier/verify.py"),
                        "--candidate", str(candidate), "--mode", mode],
                       text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=180)
    text = p.stdout.replace(str(root), "<package>")
    (root / "verification" / (name + ".log")).write_text(text)
    ok = (p.returncode == 0) == expected
    # Negative cases must fail an assertion, not merely fail to compile or start.
    if not expected and ("AssertionError" not in text or "candidate exited during startup" in text):
        ok = False
    print(f"{'OK' if ok else 'UNEXPECTED'} {name}: exit={p.returncode}, expected={'pass' if expected else 'fail'}", flush=True)
    return ok

def main():
    results = []
    results.append(run("initial_workspace", root / "02_workspace", True, "initial"))
    results.append(run("initial_full", root / "02_workspace", False))
    results.append(run("reference_solution", root / "03_reference_solution", True))
    results.append(run("alternative", root / "verification/alternative", True))
    for patch in sorted((root / "verification/negative-patches").glob("*.patch")):
        with tempfile.TemporaryDirectory(prefix="pickup-negative-") as tmp:
            candidate = Path(tmp) / "candidate"
            shutil.copytree(root / "03_reference_solution", candidate)
            subprocess.run(["patch", "-s", "-p1", "-i", str(patch)], cwd=candidate, check=True)
            results.append(run("negative_" + patch.stem, candidate, False))

    e = Env(root / "02_workspace")
    try:
        e.start()
        o = e.create(e.p1)
        e.stop()
        e.start(root / "03_reference_solution")
        fields(e.order(o["id"]), o)
        c = e.code(o)
        r = e.redeem(c, e.p1)
        fields(e.records(e.p1), {"total": 1, "items": [r]})
        print("OK upgrade from initial workspace", flush=True)
        (root / "verification/upgrade.log").write_text("PASS reference solution reads initial workspace data and redeems an existing order.\n")
        results.append(True)
    except Exception as ex:
        print("UNEXPECTED upgrade:", ex, flush=True)
        results.append(False)
    finally:
        e.close()
    return 0 if all(results) else 1

if __name__ == "__main__":
    sys.exit(main())
