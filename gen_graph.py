"""Generate a Matplotlib chart and latency tables from measured RPC runs."""
import argparse
import csv
from io import StringIO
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
    from matplotlib import rc_context
    from matplotlib.figure import Figure
    from matplotlib.ticker import LogLocator

    # One legend for all four panels. Keep related configurations in the same column.
    styles = {
        "LittleRpc":       ("#bb2058", "o", "-"),
        "LittleRpc-nbio":  ("#e37824", "s", "--"),
        "LittleRpc-sync":  ("#667184", "x", "-."),
        "LittleRpc-async": ("#8154aa", "P", "-."),
        "arpc":            ("#d13c30", "^", "--"),
        "arpc-async":      ("#8f573e", "v", "-."),
        "gRPC":            ("#af8400", "D", "--"),
        "Kitex":           ("#242933", "+", "--"),
        "net/rpc":         ("#168064", "<", "--"),
        "rpcx":            ("#2268b3", ">", "--"),
    }
    panels = (
        ("tps", "(a)  Throughput"),
        ("p99", "(b)  P99 latency"),
        ("mean", "(c)  Mean latency"),
        ("max", "(d)  Maximum latency"),
    )
    title = "RPC throughput and latency"
    sample = "1 run" if rounds == 1 else f"Median of {rounds} runs"
    svg = StringIO()
    # Figure works without a display. Stable SVG IDs and no date keep reruns reproducible.
    with rc_context({"font.family": "serif", "svg.fonttype": "none", "svg.hashsalt": "littlerpc"}):
        fig = Figure(figsize=(14, 9.3))
        axes = fig.subplots(2, 2, sharex=True)
        fig.subplots_adjust(left=0.08, right=0.98, top=0.85, bottom=0.17, wspace=0.23, hspace=0.32)
        fig.suptitle(title, fontsize=21)
        fig.text(0.5, 0.92, f"{sample}   ·   {count:,} calls per run", ha="center", fontsize=12)

        first = axes[0, 0]
        first.set_xscale("log")
        first.set_xticks(LEVELS, [f"{c:,}" for c in LEVELS])
        for ax, (metric, heading) in zip(axes.flat, panels):
            for name, (color, marker, line) in styles.items():
                values = [data[name, c][metric] for c in LEVELS]
                ax.plot(LEVELS, values, label=NAMES[name], color=color, marker=marker,
                        linestyle=line, linewidth=1.6, markersize=6.5,
                        zorder=3 if name == "LittleRpc" else 2)
            ax.set_title(heading, loc="left", fontsize=15, pad=9)
            if metric == "tps":
                ax.set_ylabel("RPC/s", fontsize=12)
                ax.set_ylim(bottom=0)
                ax.yaxis.set_major_formatter("{x:,.0f}")
            else:
                ax.set_ylabel("ms (log scale)", fontsize=12)
                ax.set_yscale("log")
                ax.yaxis.set_major_locator(LogLocator(subs=(1, 2, 5)))
                ax.yaxis.set_major_formatter("{x:g}")
            ax.minorticks_off()
            ax.tick_params(labelsize=12, labelbottom=True)
            ax.grid(axis="y", color="0.9", linewidth=0.8)
        for ax in axes[-1]:
            ax.set_xlabel("Concurrent calls (log scale)", fontsize=12)
        fig.legend(*first.get_legend_handles_labels(), ncol=5, loc="lower center",
                   frameon=False, fontsize=13, columnspacing=1.6, borderaxespad=1.2)
        fig.savefig(svg, format="svg", bbox_inches="tight", pad_inches=0.2,
                    metadata={"Date": None, "Title": title})

    return "\n".join(line.rstrip() for line in svg.getvalue().splitlines()) + "\n"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("csv", type=Path, nargs="?", default=DEFAULT)
    args = parser.parse_args()
    stats = summarize(args.csv)
    args.csv.with_name("comparison.svg").write_bytes(chart(*stats).encode("utf-8"))
    args.csv.with_name("results.md").write_bytes(tables(*stats, args.csv).encode("utf-8"))
