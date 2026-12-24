"""Generate a GitHub-friendly chart and latency tables from measured RPC runs."""
import argparse
import csv
from pathlib import Path
from statistics import median

DEFAULT = Path(__file__).resolve().parent / "benchmark/results.csv"
LEVELS = (100, 500, 2000, 5000)
NAMES = {
    "LittleRpc": "LittleRpc · ddio",
    "LittleRpc-nbio": "LittleRpc · nbio",
    "arpc": "arpc",
    "gRPC": "gRPC",
    "Kitex": "Kitex",
    "net/rpc": "net/rpc",
    "rpcx": "rpcx",
    "LittleRpc-sync": "LittleRpc · sync",
    "LittleRpc-async": "LittleRpc · async",
    "arpc-async": "arpc · async",
}


def summarize(path):
    groups = {(name, c): {} for name in NAMES for c in LEVELS}
    counts = set()
    with path.open(newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            name = row.pop("case")
            d = {k: int(v) for k, v in row.items()}
            n = d["ok"]
            group = groups[name, d["concurrency"]]
            if d["round"] in group or min(d.values()) <= 0:
                raise ValueError(f"Invalid or duplicate run: {name} {d}")
            if not d["p50_ns"] <= d["p99_ns"] <= d["p999_ns"] <= d["max_ns"]:
                raise ValueError(f"Invalid percentiles: {name} {d}")
            counts.add(n)
            group[d["round"]] = {
                "tps": n * 1e9 / d["elapsed_ns"],
                "mean": d["sum_ns"] / n / 1e6,
                **{k: d[k + "_ns"] / 1e6 for k in ("p50", "p99", "p999", "max")},
            }
    rounds = len(groups["LittleRpc", 100])
    if len(counts) != 1 or any(set(g) != set(range(1, rounds + 1)) for g in groups.values()):
        raise ValueError("All cases and concurrency levels must have the same complete rounds and call counts")
    data = {}
    for key, runs in groups.items():
        rates = [run["tps"] for run in runs.values()]
        data[key] = {k: median(run[k] for run in runs.values()) for k in runs[1]}
        data[key].update(low=min(rates), high=max(rates))
    return data, rounds, counts.pop()


def tables(data, rounds, count, source):
    links = [f"[逐轮数据](./{source.name})"]
    if source.with_name("README.md").is_file():
        links.insert(0, "[测试方法和版本](./README.md)")
    lines = ["# RPC 基准测试明细", "",
             f"每组 {rounds} 轮，每轮 {count:,} 次计时调用。吞吐量和各延迟指标分别取各轮中位数。"
             "吞吐量范围为各轮的最小值到最大值。延迟单位为毫秒。", "", " · ".join(links), ""]
    for c in LEVELS:
        lines.extend([f"## {c:,} 并发", "",
                      "| 配置 | RPC/s | RPC/s 范围 | 平均 | P50 | P99 | P99.9 | 最大 |",
                      "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |"])
        for name, label in NAMES.items():
            d = data[name, c]
            lines.append(f"| {label} | {d['tps']:,.0f} | {d['low']:,.0f}–{d['high']:,.0f} | "
                         f"{d['mean']:.3f} | {d['p50']:.3f} | {d['p99']:.3f} | "
                         f"{d['p999']:.3f} | {d['max']:.3f} |")
        lines.append("")
    return "\n".join(lines)


def chart(data, rounds, count):
    # A common zero and scale make bar lengths comparable across all four columns.
    ink, muted, teal = "#172f46", "#526981", "#006b60"
    svg = ['<svg xmlns="http://www.w3.org/2000/svg" width="1120" height="802" '
           'viewBox="0 0 1120 802" role="img" aria-labelledby="title desc">',
           '<title id="title">Go RPC benchmark: throughput and P99 latency</title>',
           '<desc id="desc">Median RPCs per second and P99 latency in milliseconds at '
           '100, 500, 2000 and 5000 concurrent workers. Longer bars mean higher throughput.</desc>',
           '<rect width="1120" height="802" fill="#ffffff" rx="12"/>',
           '<g font-family="DejaVu Sans, Arial, sans-serif" font-size="18">']

    def text(x, y, label, size=18, color=ink, weight=400, align="start"):
        svg.append(f'<text x="{x}" y="{y}" font-size="{size}" fill="{color}" '
                   f'font-weight="{weight}" text-anchor="{align}">{label}</text>')

    def bar(x, y, width, height, fill):
        svg.append(f'<rect x="{x}" y="{y}" width="{width:.2f}" height="{height}" '
                   f'rx="3" fill="{fill}"/>')

    text(28, 44, "RPC throughput and P99 latency", 29, ink, 700)
    text(1090, 43, "TCP loopback   /   Protobuf   /   10 µs delay", 17, muted, 400, "end")
    sample = "1 run" if rounds == 1 else f"Median of {rounds} runs"
    text(28, 78, f"{sample}   ·   {count:,} calls per run   ·   10 shared connections", 17, muted)
    bar(16, 99, 1088, 69, "#eff4f8")
    text(29, 128, "Framework", 19, ink, 700)
    text(29, 154, "Server mode", 16, muted)
    xs = [236 + 217 * i for i in range(4)]
    for x, c in zip(xs, LEVELS):
        text(x + 93, 128, f"{c:,} workers", 19, ink, 700, "middle")
        text(x + 88, 154, "RPC/s", 16, muted, 400, "end")
        text(x + 186, 154, "P99 ms", 16, muted, 400, "end")

    peak = max(d["tps"] for d in data.values())
    y = 174
    for name, label in NAMES.items():
        if name == "LittleRpc-sync":
            bar(16, y + 2, 1088, 36, "#eff4f8")
            text(29, y + 26, "Additional server modes", 17, muted, 700)
            y += 42
        current = name == "LittleRpc"
        if current:
            bar(16, y, 1088, 54, "#e4f6f0")
        text(29, y + 31, label, 19, teal if current else ink, 700 if current else 400)
        for x, c in zip(xs, LEVELS):
            d = data[name, c]
            text(x + 88, y + 25, f"{d['tps']:,.0f}", 18, teal if current else ink, 700, "end")
            text(x + 186, y + 25, f"{d['p99']:.2f}", 18, muted, 400, "end")
            bar(x, y + 36, 186, 6, "#e6edf4")
            bar(x, y + 36, 186 * d["tps"] / peak, 6, teal if current else "#6989ac")
        y += 54
    text(29, 783, "Bars show RPC/s on a shared scale. Higher throughput and lower P99 latency are better.", 16, muted)
    svg.extend(["</g>", "</svg>"])
    return "\n".join(svg) + "\n"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("csv", type=Path, nargs="?", default=DEFAULT)
    args = parser.parse_args()
    stats = summarize(args.csv)
    args.csv.with_name("comparison.svg").write_bytes(chart(*stats).encode("utf-8"))
    args.csv.with_name("results.md").write_bytes(tables(*stats, args.csv).encode("utf-8"))
