"""Gera o relatório em PDF sobre o efeito do tamanho do pool de goroutines.

Uso:
    python report/report.py [--data report/data] [--out docs/ramdb-pool-size-report.pdf]

O diretório de dados precisa de:
    results.csv  e meta.env   gerados pelo sweep-pool.sh
    history.csv  vazão em pool = clientes de versões anteriores do código
    storm.csv    execuções com pool = clientes vs. mais clientes que o pool
    cpu.csv      uso de CPU do servidor e do cliente em pool = clientes
(veja report/README.md para como medir cada um).

Os números, tabelas e gráficos saem dos dados, mas parte do texto interpreta a
medição de 2026-12-01 (ex.: quais engines estão limitadas por CPU). Ao gerar o
relatório com dados novos, revise o texto antes de publicar.
"""

import argparse
import csv
import os
import shlex
import tempfile

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402
import matplotlib.ticker  # noqa: E402
from matplotlib.lines import Line2D  # noqa: E402
from reportlab.lib import colors  # noqa: E402
from reportlab.lib.fonts import addMapping  # noqa: E402
from reportlab.lib.pagesizes import A4  # noqa: E402
from reportlab.lib.styles import ParagraphStyle, getSampleStyleSheet  # noqa: E402
from reportlab.lib.units import cm  # noqa: E402
from reportlab.pdfbase import pdfmetrics  # noqa: E402
from reportlab.pdfbase.ttfonts import TTFont  # noqa: E402
from reportlab.platypus import (Image, KeepTogether, Paragraph,  # noqa: E402
                                SimpleDocTemplate, Spacer, Table, TableStyle)

HERE = os.path.dirname(os.path.abspath(__file__))
COL = {"pure": "#257de0", "lsm": "#f47230", "sqlite": "#00b894"}
EXTRA_COL = ["#ee7fac", "#6a4ce2", "#008a17"]  # para engines além das três conhecidas
HISTORY_COL = ["#bdbdbd", "#7a7a7a"]
INK, INK2, GRID = "#191919", "#666666", "#e6e6e6"


# ---------------- dados ----------------
def read_meta(path):
    meta = {}
    for line in open(path):
        line = line.strip()
        if line and not line.startswith("#") and "=" in line:
            key, value = line.split("=", 1)
            meta[key] = " ".join(shlex.split(value))
    return meta


def read_csv(path):
    return list(csv.DictReader(open(path)))


def load(data_dir):
    meta = read_meta(os.path.join(data_dir, "meta.env"))
    client, server = {}, {}
    for r in read_csv(os.path.join(data_dir, "results.csv")):
        key = (r["engine"], int(r["pool"]))
        sent = int(r["ok"]) + int(r["app_err"]) + int(r["full"]) + int(r["net_err"])
        client[key] = dict(ok=int(r["ok"]), app=int(r["app_err"]), full=int(r["full"]), net=int(r["net_err"]),
                           rt=int(r["client_rt_mean_us"]), ans=int(r["answered_per_s"]),
                           sent=int(r["sent_per_s"]), secs=sent / max(int(r["sent_per_s"]), 1))
        server[key] = dict(rps=float(r["server_per_s"]), mean=float(r["server_mean_us"]),
                           p50=int(r["server_p50_us"]), p99=int(r["server_p99_us"]))
    history = read_csv(os.path.join(data_dir, "history.csv"))
    storm = read_csv(os.path.join(data_dir, "storm.csv"))
    cpu = {r["engine"]: (int(r["server_cpu_pct"]), int(r["client_cpu_pct"]))
           for r in read_csv(os.path.join(data_dir, "cpu.csv"))}
    return meta, client, server, history, storm, cpu


# ---------------- gráficos ----------------
class Charts:
    def __init__(self, out_dir, engines, pools, clients):
        self.out_dir, self.engines, self.pools, self.clients = out_dir, engines, pools, clients
        extra = iter(EXTRA_COL)
        self.col = {e: COL.get(e) or next(extra) for e in engines}

    def axes_style(self, ax, ylabel, xlabel="goroutine pool size (MaxConnections)", pool_axis=True, mark_top=False):
        if pool_axis:
            ax.set_xscale("log", base=2)
            ax.set_xticks(self.pools, [str(p) for p in self.pools])
            ax.minorticks_off()
            ax.set_xlim(self.pools[0] * 0.8, self.pools[-1] * 1.75)
        ax.set_xlabel(xlabel, color=INK2)
        ax.set_ylabel(ylabel, color=INK2)
        ax.grid(axis="y" if pool_axis else "x", color=GRID, lw=0.8)
        ax.set_axisbelow(True)
        for s in ("top", "right"):
            ax.spines[s].set_visible(False)
        for s in ("left", "bottom"):
            ax.spines[s].set_color("#bbbbbb")
        ax.tick_params(colors=INK2, labelsize=8)
        if pool_axis:
            ax.axvline(self.clients, color="#999999", lw=1, ls="--")
            ax.text(self.clients, 0.98 if mark_top else 0.02, f" {self.clients} clients", color=INK2, fontsize=8,
                    va="top" if mark_top else "bottom", transform=ax.get_xaxis_transform())

    def end_labels(self, ax, ends, fontsize=9):
        """Rótulos no fim de cada linha, afastados quando as linhas terminam perto umas das outras."""
        fig = ax.figure
        fig.canvas.draw()
        to_pt = 72 / fig.dpi
        last = self.pools[-1]
        placed = []
        for y, label in sorted(ends):
            yp = ax.transData.transform((last, y))[1] * to_pt
            ty = max(yp, placed[-1] + 10) if placed else yp
            placed.append(ty)
            ax.annotate(label, (last, y), xytext=(6, ty - yp), textcoords="offset points",
                        va="center", fontsize=fontsize, color=INK)

    def save(self, fig, name):
        fig.tight_layout()
        path = os.path.join(self.out_dir, name)
        fig.savefig(path)
        plt.close(fig)
        return path

    def lines(self, name, ylabel, key, ylog=False, mark_top=False):
        fig, ax = plt.subplots(figsize=(7, 3.2), dpi=200)
        for e in self.engines:
            ax.plot(self.pools, [key(e, w) for w in self.pools], color=self.col[e], lw=2, marker="o", ms=4, label=e)
        if ylog:
            ax.set_yscale("log")
        if mark_top:
            lo, hi = ax.get_ylim()
            ax.set_ylim(lo, hi * 6 if ylog else hi * 1.15)
        self.axes_style(ax, ylabel, mark_top=mark_top)
        self.end_labels(ax, [(key(e, self.pools[-1]), e) for e in self.engines])
        ax.legend(frameon=False, fontsize=8, loc="lower left", bbox_to_anchor=(0, 1.0), ncol=len(self.engines))
        return self.save(fig, name)

    def latency(self, name, client, server):
        fig, ax = plt.subplots(figsize=(7, 3.6), dpi=200)
        ax.axvspan(self.pools[0] * 0.8, self.clients, color="#f2f2f2", lw=0, zorder=0)
        ax.text(0.9, 0.90, "pool < clients: rejected clients not included",
                transform=ax.get_xaxis_transform(), fontsize=7.5, color=INK2, va="top")
        ends = []
        for e in self.engines:
            cl = [client[(e, w)]["rt"] for w in self.pools]
            sv = [server[(e, w)]["mean"] for w in self.pools]
            ax.plot(self.pools, cl, color=self.col[e], lw=2, marker="o", ms=4)
            ax.plot(self.pools, sv, color=self.col[e], lw=2, ls=(0, (4, 2)), marker="s", ms=4)
            ends += [(cl[-1], f"{e} client"), (sv[-1], f"{e} server")]
        ax.set_yscale("log")
        lo, hi = ax.get_ylim()
        ax.set_ylim(lo, hi * 8)
        self.axes_style(ax, "mean latency (µs, log)", mark_top=True)
        self.end_labels(ax, ends, fontsize=8)
        handles = [Line2D([], [], color=self.col[e], lw=2, label=e) for e in self.engines] + [
            Line2D([], [], color=INK2, lw=2, marker="o", ms=4, label="client side (round trip)"),
            Line2D([], [], color=INK2, lw=2, ls=(0, (4, 2)), marker="s", ms=4, label="server side (handle + write)")]
        ax.legend(handles=handles, frameon=False, fontsize=8, loc="lower left", bbox_to_anchor=(0, 1.0),
                  ncol=len(handles), handlelength=2.2, columnspacing=1.2)
        return self.save(fig, name)

    def bars(self, name, rows, xlabel, series, height=2.6):
        """rows: [(categoria, {série: valor})]; barras horizontais agrupadas, com o valor no fim de cada barra."""
        fig, ax = plt.subplots(figsize=(7, height), dpi=200)
        n = len(series)
        bh = 0.8 / n
        for i, (label, color) in enumerate(series):
            ys = [len(rows) - 1 - j + ((n - 1) / 2 - i) * bh for j in range(len(rows))]
            vals = [r[1][label] for r in rows]
            ax.barh(ys, vals, height=bh * 0.9, color=color, label=label, edgecolor="white", linewidth=1)
            for y, v in zip(ys, vals):
                ax.text(v, y, f" {v / 1000:,.0f}k", va="center", fontsize=8, color=INK)
        ax.set_yticks(range(len(rows)), [r[0] for r in reversed(rows)])
        self.axes_style(ax, "", xlabel=xlabel, pool_axis=False)
        ax.set_xlim(0, max(max(r[1].values()) for r in rows) * 1.15)
        ax.xaxis.set_major_formatter(matplotlib.ticker.FuncFormatter(lambda v, _: f"{v / 1000:,.0f}k"))
        if n > 1:
            ax.legend(frameon=False, fontsize=8, loc="lower left", bbox_to_anchor=(0, 1.0), ncol=n)
        return self.save(fig, name)


# ---------------- documento ----------------
def register_fonts():
    # As fontes DejaVu vêm com o matplotlib e têm os glifos de µ, × e ·, que
    # as fontes padrão do PDF não renderizam em todo visualizador.
    fonts = os.path.join(os.path.dirname(matplotlib.__file__), "mpl-data", "fonts", "ttf")
    for name, f in [("DV", "DejaVuSans.ttf"), ("DV-B", "DejaVuSans-Bold.ttf"), ("DV-I", "DejaVuSans-Oblique.ttf"),
                    ("DV-BI", "DejaVuSans-BoldOblique.ttf"), ("DVM", "DejaVuSansMono.ttf")]:
        pdfmetrics.registerFont(TTFont(name, os.path.join(fonts, f)))
    addMapping("DV", 0, 0, "DV")
    addMapping("DV", 1, 0, "DV-B")
    addMapping("DV", 0, 1, "DV-I")
    addMapping("DV", 1, 1, "DV-BI")


def build(data_dir, out_path):
    meta, client, server, history, storm, cpu = load(data_dir)
    engines = meta["ENGINES"].split()
    pools = [int(p) for p in meta["POOLS"].split()]
    C = int(meta["CLIENTS"])
    commit = meta["COMMIT"]
    assert set(client) == {(e, w) for e in engines for w in pools}, "results.csv não bate com ENGINES/POOLS do meta.env"
    assert C in pools, "o relatório compara versões em pool = CLIENTS: inclua esse valor em POOLS"

    register_fonts()
    ss = getSampleStyleSheet()
    body = ParagraphStyle("b", parent=ss["BodyText"], fontName="DV", fontSize=9, leading=13,
                          textColor=colors.HexColor(INK))
    h1 = ParagraphStyle("h1", parent=ss["Title"], fontName="DV-B", fontSize=17, leading=21, alignment=0, spaceAfter=4)
    h2 = ParagraphStyle("h2", parent=ss["Heading2"], fontName="DV-B", fontSize=12, spaceBefore=10, spaceAfter=4)
    small = ParagraphStyle("s", parent=body, fontSize=8, textColor=colors.HexColor(INK2))
    bullet = ParagraphStyle("bl", parent=body, leftIndent=12, bulletIndent=2)

    def P(text, style=body):
        return Paragraph(text, style)

    def B(text):
        return Paragraph(text, bullet, bulletText="•")

    def M(text):
        return f"<font face='DVM'>{text}</font>"

    def table(rows, widths, left_cols=()):
        t = Table(rows, colWidths=widths, hAlign="LEFT")
        t.setStyle(TableStyle([
            ("FONT", (0, 0), (-1, -1), "DV", 8),
            ("FONT", (0, 0), (-1, 0), "DV-B", 8),
            ("LINEBELOW", (0, 0), (-1, 0), 0.8, colors.HexColor("#999999")),
            ("ROWBACKGROUNDS", (0, 1), (-1, -1), [colors.white, colors.HexColor("#f5f5f5")]),
            ("ALIGN", (1, 0), (-1, -1), "RIGHT"),
            ("TOPPADDING", (0, 0), (-1, -1), 2.5), ("BOTTOMPADDING", (0, 0), (-1, -1), 2.5),
        ] + [("ALIGN", (c, 0), (c, -1), "LEFT") for c in left_cols]))
        return t

    def img(path, h=3.2, w=17 * cm):
        return Image(path, width=w, height=w * h / 7)

    def k(v):
        return f"{v / 1000:,.1f}k"

    def times(a, b):
        return f"{a / b:.1f}×" if a / b < 10 else f"{a / b:.0f}×"

    ans = {e: client[(e, C)]["ans"] for e in engines}
    max_div = max(abs(server[key]["rps"] / client[key]["ans"] - 1) for key in client if client[key]["ans"])
    total_net_err = sum(c["net"] for c in client.values())

    # versões anteriores do código (history.csv), na ordem em que aparecem no arquivo
    versions = []
    for r in history:
        v = (r["version"], r["commit"])
        if v not in versions:
            versions.append(v)
    hist = {(r["engine"], r["version"]): float(r["answered_per_s"]) for r in history}
    vlabel = [f"{v} ({c})" for v, c in versions]

    st = {(int(r["pool"]), int(r["clients"])): r for r in storm}
    storm_rows = []
    for r in storm:
        p, c, f, a = int(r["pool"]), int(r["clients"]), int(r["full"]), int(r["answered_per_s"])
        rej = "" if p == c else f"\n({f / float(r['duration_s']) / 1000:,.0f}k rejected/s)"
        storm_rows.append((f"pool {p}, {c} clients{rej}", {"answered/s": a}))
    storm_engine = storm[0]["engine"]
    s_ok, s_bad = st.get((32, 32)), st.get((32, C))

    with tempfile.TemporaryDirectory() as tmp:
        ch = Charts(tmp, engines, pools, C)
        c_thr = ch.lines("answered.png", "answered requests / s (log)", lambda e, w: client[(e, w)]["ans"], ylog=True)
        c_storm = ch.bars("storm.png", storm_rows, f"answered requests / s ({storm_engine} engine)",
                          [("answered/s", ch.col.get(storm_engine, COL["pure"]))], height=2.4)
        c_lat = ch.latency("latency.png", client, server)
        c_p99 = ch.lines("p99.png", "server-side p99 latency (µs, log)", lambda e, w: server[(e, w)]["p99"],
                         ylog=True, mark_top=True)
        c_hist = ch.bars("history.png",
                         [(e, {**{lab: hist[(e, v)] for lab, (v, _) in zip(vlabel, versions)},
                               f"current ({commit})": ans[e]}) for e in engines],
                         f"answered requests / s at pool {C}, {C} clients",
                         list(zip(vlabel, HISTORY_COL)) + [(f"current ({commit})", COL["pure"])], height=3.0)

        story = [
            P("RamDB: effect of the request-handling goroutine pool size", h1),
            P(f"Benchmark report · {meta['DATE']} · commit {commit} · keep-alive client · "
              f"server on cores {meta['SRV_CPUS']}, {C} clients", small),
            Spacer(1, 8),
            P("Summary", h2),
            P("Once the goroutine pool has at least as many goroutines as there are concurrent clients, adding more "
              f"changes nothing: from {C} to {pools[-1]} every engine stays flat. Below that, the server rejects the "
              "extra connections, and the rejected clients reconnecting cost so much CPU that the server answers far "
              "fewer requests than the pool alone would allow."),
            Spacer(1, 4),
            B(f"<b>Plateau at pool = clients.</b> With {C} clients and a pool of {C} or more: "
              + ", ".join(f"{e} {k(ans[e])} req/s" for e in engines) + "."),
        ]
        if s_ok and s_bad:
            story.append(B(
                f"<b>An undersized pool costs more than its share.</b> With {storm_engine}, a pool of 32 serves "
                f"{k(int(s_ok['answered_per_s']))} req/s to 32 clients, but only {k(int(s_bad['answered_per_s']))} req/s "
                f"when {C} clients compete for it, because the server also has to reject about "
                f"{int(s_bad['full']) / float(s_bad['duration_s']) / 1000:,.0f}k connection attempts per second."))
        if "lsm" in engines and "pure" in engines and versions:
            before = hist[("lsm", versions[-1][0])]
            story.append(B(
                f"<b>The lsm engine rewrite removed its bottleneck.</b> At pool {C}, lsm went from {k(before)} to "
                f"{k(ans['lsm'])} req/s ({times(ans['lsm'], before)}) after commit 260968f, and is now close to pure. "
                f"Its remaining cost shows in latency: at pool {C} and above its server-side p99 is about "
                f"{server[('lsm', C)]['p99'] / 1000:.1f} ms, against {server[('pure', C)]['p99']} µs for pure."))
        story.append(B("<b>Bottlenecks now:</b> pure and lsm are close to the server's 2-core limit; sqlite uses only "
                       "about one core, which suggests its requests are serialized."))

        rej = [f"{e} rejected/s" for e in engines]
        story += [
            KeepTogether([
                P("Throughput vs pool size", h2),
                P("Requests answered per second (ok + application errors such as a GET of a missing key), as counted "
                  f"by ramdb-spam. The server's own log agrees to within {max(max_div * 100, 0.1):.1f}% for every run."),
                img(c_thr)]),
            table([["pool"] + engines + rej] +
                  [[str(w)] + [f"{client[(e, w)]['ans']:,}" for e in engines] +
                   [f"{client[(e, w)]['full'] / client[(e, w)]['secs']:,.0f}" for e in engines] for w in pools],
                  [1.4 * cm] + [2.1 * cm] * len(engines) + [2.8 * cm] * len(engines)),
            P("Rejected/s counts connection attempts answered with " + M("full") + ". "
              + ("No network errors occurred in any run." if total_net_err == 0
                 else f"{total_net_err:,} network errors occurred across all runs."), small),

            KeepTogether([
                P("What an undersized pool costs", h2),
                P("With keep-alive connections, each pool goroutine is tied to one client for as long as that client "
                  "stays connected. Clients that don't get a goroutine are told " + M("full") + ", reconnect at once "
                  "and are rejected again. Comparing runs where the number of clients equals the pool size with runs "
                  f"where {C} clients compete shows that this loop, not the pool size, is what halves throughput:"),
                img(c_storm, h=2.4)]),
            P(f"{storm_engine} engine, {storm[0]['duration_s']} s runs. Rejection rates are attempts per second.", small),

            KeepTogether([
                P("Client-side vs server-side latency", h2),
                P("Mean latency per answered request. The client measures the full round trip (send, wait, server "
                  "work, read). The server measures from a parsed request to a written response. With a closed-loop "
                  f"load generator the client figure follows from throughput: {C} clients ÷ {k(ans['pure'])} req/s ≈ "
                  f"{C / ans['pure'] * 1e6:.0f} µs, close to the {client[('pure', C)]['rt']} µs ramdb-spam reports "
                  "for pure. For pure and sqlite most of the gap between the two lines is time queued in the kernel "
                  "and the Go scheduler; for lsm, a good part of it is spent inside the engine."),
                img(c_lat, h=3.6),
                table([["pool"] + sum([[f"{e} client", f"{e} server"] for e in engines], [])] +
                      [[str(w)] + sum([[f"{client[(e, w)]['rt']:,}", f"{server[(e, w)]['mean']:,.1f}"]
                                       for e in engines], []) for w in pools],
                      [1.4 * cm] + [14.1 * cm / (2 * len(engines))] * (2 * len(engines)))]),
            P("All values in µs, means over answered requests only.", small),

            KeepTogether([
                P("Server-side tail latency", h2),
                P("99th percentile of the time the server spends on a request. pure stays at a few microseconds and "
                  "sqlite in the tens of microseconds at every pool size. lsm matches pure while the pool is below the "
                  f"number of clients, then jumps to about {server[('lsm', C)]['p99'] / 1000:.1f} ms once all {C} "
                  "clients are served at once: with more requests in flight, more of them wait on the engine's lock."),
                img(c_p99),
                table([["pool"] + sum([[f"{e} p50", f"{e} p99"] for e in engines], [])] +
                      [[str(w)] + sum([[f"{server[(e, w)]['p50']:,}", f"{server[(e, w)]['p99']:,}"]
                                       for e in engines], []) for w in pools],
                      [1.4 * cm] + [14.1 * cm / (2 * len(engines))] * (2 * len(engines)))]),
            P("All values in µs.", small),

            KeepTogether([
                P("How the numbers changed over time", h2),
                P(f"Answered requests per second at pool {C} with {C} clients, for the versions of the code measured "
                  "during this work. The first used a client that opened a new TCP connection for every request, "
                  "which capped every engine at about 23k req/s. The second reused one connection per client. The "
                  "current one adds the lsm engine rewrite from commit 260968f."),
                img(c_hist, h=3.0),
                table([["engine"] + [f"{v}\n({c})" for v, c in versions] + [f"current\n({commit})", "total\nspeed-up"]] +
                      [[e] + [f"{hist[(e, v)]:,.0f}" for v, _ in versions] + [f"{ans[e]:,}",
                                                                              times(ans[e], hist[(e, versions[0][0])])]
                       for e in engines],
                      [1.6 * cm] + [4.4 * cm, 3.6 * cm][:len(versions)] + [3.6 * cm, 2.6 * cm], )]),
            P("pure and sqlite differ by a few percent between the last two versions, which is within run-to-run "
              "noise; their code did not change.", small),

            KeepTogether([
                P("Where the bottleneck is now", h2),
                table([["engine", "server CPU", "client CPU", "reading"]] +
                      [[e, f"{cpu[e][0]}%", f"{cpu[e][1]}%", reading] for e, reading in [
                          ("pure", "server close to its 2-core limit (200%)"),
                          ("lsm", "server close to its 2-core limit; tail latency from lock waits"),
                          ("sqlite", "about one core: access looks serialized")] if e in cpu],
                      [1.8 * cm, 2.2 * cm, 2.2 * cm, 9 * cm], left_cols=(3,)),
                P(f"Sampled with {M('top')} during a pool {C} run; 100% = one core.", small)]),
            Spacer(1, 4),
            P("Once the pool reaches the number of clients, its size no longer limits any engine. For pure and lsm, "
              "the limit is server CPU; part of that is " + M("parseRequest") + " printing every request to stdout, "
              "a write system call per request that was not measured separately here. For sqlite the limit is inside "
              "the engine (" + M("db/in_disk_db.go") + ")."),

            P("Recommendations", h2),
            B("Set the pool to at least the peak number of simultaneously connected clients. With keep-alive clients "
              "a goroutine is held for the whole connection, so the pool limits connections, not requests in flight. "
              "The default of 100 fits up to 100 connected clients."),
            B("Make rejection cheap for the server: have the client back off after " + M("full") + ", or queue new "
              "connections briefly instead of rejecting them with the non-blocking " + M("select … default")
              + " in " + M("StartServing") + "."),
            B("Remove the per-request " + M("fmt.Printf") + " in " + M("parseRequest") + "; at 500k req/s it is a "
              "system call on the hot path."),
            B("For sqlite, check whether every request goes through a single connection or lock. For lsm, the p99 "
              "jump at high concurrency points to the engine lock as the next thing to look at."),
            B("Flush " + M("benchmark.log") + " on shutdown: the last second of records is lost when the server is "
              "killed."),

            P("Method", h2),
            B(f"Machine: {meta.get('CPUS', '?')} CPUs, {meta.get('KERNEL', 'Linux')}, {meta.get('GO', 'Go')}, "
              "loopback TCP."),
            B(f"Code: commit {commit}" + (" (with uncommitted changes)" if commit.endswith("-dirty") else "")
              + ". The pool size is set with the " + M("-workers") + " flag of " + M("cmd/ramdb")
              + ", which feeds " + M("MaxConnections") + "."),
            B(f"Sweep: {M('sweep-pool.sh')}. Server pinned to cores {meta['SRV_CPUS']} with {M('taskset')}, stdout "
              f"sent to /dev/null. Load: {M(f'ramdb-spam -c {C} -d {meta['DURATION']} -keys {meta['KEYS']}')} "
              f"(60/30/10 GET/SET/DEL) pinned to cores {meta['CLI_CPUS']}. Each run used a fresh server and data "
              f"directory, prefilled for 2 s with SETs over the same {int(meta['KEYS']):,} keys."),
            B("Server-side figures use only requests received between the start and end of the load phase; the server "
              "was left running 1.5 s after the load so the log could flush."),
            B(f"Pool sizes {', '.join(map(str, pools))} × engines {', '.join(engines)}; one {meta['DURATION']} run per "
              "point, so treat differences under ~5% as noise. The rejection-cost runs and the CPU samples were taken "
              "separately on the same build (see report/README.md)."),
        ]

        def footer(c, d):
            c.saveState()
            c.setFont("DV", 7.5)
            c.setFillColor(colors.HexColor(INK2))
            c.drawRightString(A4[0] - 2 * cm, 1.2 * cm, f"RamDB pool-size benchmark · page {d.page}")
            c.restoreState()

        doc = SimpleDocTemplate(out_path, pagesize=A4, leftMargin=2 * cm, rightMargin=2 * cm,
                                topMargin=1.8 * cm, bottomMargin=1.8 * cm, title="RamDB pool size benchmark")
        doc.build(story, onFirstPage=footer, onLaterPages=footer)


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("--data", default=os.path.join(HERE, "data"),
                        help="diretório com results.csv, meta.env, history.csv, storm.csv e cpu.csv")
    parser.add_argument("--out", default=os.path.join(HERE, "..", "docs", "ramdb-pool-size-report.pdf"),
                        help="arquivo PDF de saída")
    args = parser.parse_args()
    out = os.path.abspath(args.out)
    build(args.data, out)
    print(out)


if __name__ == "__main__":
    main()
