"""Run the README benchmark in Linux. All builds use temporary Go modules."""
import argparse
import csv
import json
import os
from pathlib import Path
import random
import socket
import subprocess as sp
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]
DRIVERS = ROOT / "benchmark/testdata"
UPSTREAM = "121eb691f5bb4dbee1631ca966d0ed72926c34d2"
BASELINE = "b4ab6abb0cefb50ada0aa842206d14f75194b81a"
NBIO_2023 = "0c8d5c48abaf79c2036ebf362a9b795f79402d72"
CASES = {
    "LittleRpc": ("littlerpc",),
    "LittleRpc-nbio": ("baseline",),
    "gRPC": ("grpc",),
    "arpc": ("arpc",),
    "rpcx": ("rpcx",),
    "Kitex": ("kitex",),
    "net/rpc": ("go_stdrpc",),
    "LittleRpc-sync": ("littlerpc", "-mode=sync"),
    "LittleRpc-async": ("littlerpc", "-mode=async"),
    "arpc-async": ("arpc", "-a"),
}
SHARED_CASES = {
    "LittleRpc-shared": CASES["LittleRpc"],
    "LittleRpc-nbio-shared": CASES["LittleRpc-nbio"],
}
LOCAL_CASES = {"LittleRpc-ddio-local": ("ddio-local",)}
NATIVE_CASES = {"LittleRpc-nbio-2023": ("nbio2023",)}
POOL_CASES = {
    "LittleRpc-pool": CASES["LittleRpc"],
    "LittleRpc-nbio-shared": SHARED_CASES["LittleRpc-nbio-shared"],
    "gRPC": CASES["gRPC"],
}
ALL_CASES = {**CASES, **SHARED_CASES, **LOCAL_CASES, **NATIVE_CASES, **POOL_CASES}
CONNECTION_CASES = {
    "LittleRpc-shared": SHARED_CASES["LittleRpc-shared"],
    "LittleRpc": CASES["LittleRpc"],
    "LittleRpc-nbio": CASES["LittleRpc-nbio"],
    "gRPC": CASES["gRPC"],
}
LEVELS = (100, 500, 2000, 5000)
FIELDS = ("case", "concurrency", "round", "ok", "elapsed_ns", "sum_ns",
          "p50_ns", "p99_ns", "p999_ns", "max_ns")


def archive(repo, revision, dest):
    dest.mkdir()
    data = sp.check_output(["git", "-C", repo, "archive", revision])
    sp.run(["tar", "-x", "-C", dest], input=data, check=True)


def build(work, checkout, cases=CASES, ddio_source=None):
    # A clean snapshot keeps local changes and old binaries out of the test.
    source = work / "rpcx-benchmark"
    archive(checkout, UPSTREAM, source)
    for name in dict.fromkeys(case[0] for case in cases.values()):
        module = source / name

        def go(*cmd):
            sp.run(["go", *cmd], cwd=module, check=True)

        server = ["./server"]
        client = [DRIVERS / "client.go", DRIVERS / (name + ".go")]
        if name in ("baseline", "littlerpc", "nbio2023", "ddio-local"):
            lrpc = ROOT
            if name in ("baseline", "nbio2023"):
                lrpc = work / (name + "-src")
                archive(ROOT, NBIO_2023 if name == "nbio2023" else BASELINE, lrpc)
            module.mkdir()
            go("mod", "init", "benchmark.local/" + name)
            go("mod", "edit", "-require=github.com/gogo/protobuf@v1.3.2",
               "-require=github.com/nyan233/littlerpc@v0.0.0",
               f"-replace=github.com/nyan233/littlerpc={lrpc}")
            if name == "ddio-local":
                go("mod", "edit", f"-replace=github.com/nyan233/ddio={ddio_source.resolve()}")
            server_file = "nbio2023_server.go" if name == "nbio2023" else "server.go"
            client_file = "nbio2023.go" if name == "nbio2023" else "littlerpc.go"
            server = [DRIVERS / server_file, DRIVERS / "codec.go"]
            client = [DRIVERS / f for f in ("client.go", client_file, "codec.go")]
            if name != "nbio2023":
                client.append(DRIVERS / ("dial_nbio.go" if name == "baseline" else "dial_ddio.go"))

        go("mod", "edit", "-require=github.com/rpcxio/rpcx-benchmark/proto@v0.0.0",
           "-replace=github.com/rpcxio/rpcx-benchmark/proto=../proto")
        go("build", "-mod=mod", "-o", work / (name + "-server"), *server)
        go("build", "-mod=mod", "-o", work / (name + "-client"), *client)


def wait_ready(proc):
    deadline = time.monotonic() + 10
    while proc.poll() is None and time.monotonic() < deadline:
        try:
            with socket.create_connection(("127.0.0.1", 8972), timeout=0.2):
                return
        except OSError:
            time.sleep(0.02)
    raise RuntimeError("server did not start")


def run_one(work, case, concurrency, requests, cpus, connections=None):
    name, *options = ALL_CASES[case]
    client_args = ["-c", str(concurrency), "-n", str(requests), "-verify-connections"]
    if connections is not None:
        client_args.extend(["-connections", str(connections)])
    # The main chart and the --pool sweep use one real node and one Client.
    # Keep the earlier multiple-client and dial-adapter controls reproducible.
    if case == "LittleRpc-pool" or (connections is None and name == "littlerpc"):
        client_args.append("-builtin-pool")
    elif case in SHARED_CASES or case in LOCAL_CASES:
        client_args.append("-single-client")
    half = len(cpus) // 2
    env = dict(os.environ, GOMAXPROCS=str(half))

    def command(role, cores):
        return ["taskset", "-c", ",".join(map(str, cores)), work / f"{name}-{role}"]

    with tempfile.TemporaryFile() as log:
        server = sp.Popen([*command("server", cpus[:half]), "-delay=10us", *options],
                          stdout=log, stderr=sp.STDOUT, env=env)
        try:
            wait_ready(server)
            output = sp.check_output([*command("client", cpus[half:]), *client_args], env=env, timeout=180)
            result = json.loads(output.splitlines()[-1])
            if result["ok"] != requests or server.poll() is not None:
                raise RuntimeError(f"incomplete run for {case}")
            return result
        except Exception:
            log.seek(0)
            print(log.read().decode(errors="replace")[-2000:])
            raise
        finally:
            server.terminate()
            try:
                server.wait(timeout=3)
            except sp.TimeoutExpired:
                server.kill()
                server.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--upstream", type=Path, default=ROOT.parent / "rpcx-benchmark")
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--requests", type=int, default=1_000_000)
    parser.add_argument("--rounds", type=int, default=3)
    parser.add_argument("--connections", type=int, nargs="+",
                        help="compare LittleRpc and gRPC with these TCP connection counts")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--pool", action="store_true",
                      help="compare the built-in LittleRpc pool with pre-migration nbio and gRPC")
    mode.add_argument("--shared-only", action="store_true",
                      help="compare nbio and ddio with one client and engine per run")
    parser.add_argument("--ddio-source", type=Path,
                        help="add a local ddio checkout to the --shared-only comparison")
    mode.add_argument("--nbio-2023", action="store_true",
                      help="use the 2023 nbio client's native connection pool")
    parser.add_argument("--concurrency", type=int, choices=LEVELS, help="run one concurrency level")
    args = parser.parse_args()
    if args.requests <= 0 or args.requests % 10000 or args.rounds <= 0:
        parser.error("use a positive multiple of 10000 requests and at least one round")
    if args.connections and (len(set(args.connections)) != len(args.connections) or
                             not all(1 <= n <= 10000 for n in args.connections)):
        parser.error("use distinct connection counts between 1 and the 10000 warmup calls")
    if (args.pool or args.shared_only or args.nbio_2023 or args.concurrency) and not args.connections:
        parser.error("--pool, --shared-only, --nbio-2023 and --concurrency require --connections")
    cases = CONNECTION_CASES if args.connections else CASES
    if args.ddio_source and (not args.shared_only or not (args.ddio_source / "go.mod").is_file()):
        parser.error("--ddio-source requires --shared-only and a ddio module directory")
    if args.pool:
        cases = POOL_CASES
    elif args.shared_only:
        cases = {**SHARED_CASES, **LOCAL_CASES} if args.ddio_source else SHARED_CASES
    elif args.nbio_2023:
        cases = NATIVE_CASES
    levels = [args.concurrency] if args.concurrency else LEVELS
    fields = FIELDS + ("connections",) if args.connections else FIELDS
    cpus = sorted(os.sched_getaffinity(0))[:16]
    if len(cpus) < 2:
        parser.error("at least two CPUs are required")
    cpus = cpus[:len(cpus) // 2 * 2]
    os.environ["GOWORK"] = "off"
    sp.run(["go", "version"], check=True)
    print("Server CPUs", cpus[:len(cpus)//2], "client CPUs", cpus[len(cpus)//2:], flush=True)
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        build(work, args.upstream, cases, args.ddio_source)
        rng = random.Random(20261224)
        with args.out.open("x", newline="") as out:
            writer = csv.DictWriter(out, fields, lineterminator="\n")
            writer.writeheader()
            for rep in range(1, args.rounds + 1):
                tests = [(name, c, n) for name in cases for c in levels for n in args.connections or [None]]
                rng.shuffle(tests)
                for case, c, n in tests:
                    result = run_one(work, case, c, args.requests, cpus, n)
                    if n is not None:
                        result["connections"] = n
                    writer.writerow(dict(result, case=case, concurrency=c, round=rep))
                    out.flush()
                    tps = args.requests * 1e9 / result["elapsed_ns"]
                    label = f" tcp={n:2}" if n is not None else ""
                    print(f'{rep} {case:16} c={c:4}{label} {tps:9,.0f} RPC/s  P99 {result["p99_ns"]/1e6:8.3f} ms',
                          flush=True)


if __name__ == "__main__":
    main()
