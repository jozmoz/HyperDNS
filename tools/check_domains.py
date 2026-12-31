"""Audit public, built-in rule names with two DNS-over-HTTPS resolvers.

No user configuration, query logs or subscriber data are read. A wildcard is
represented by its suffix. A missing address on a suffix does not rule out
working subdomains. Recheck ambiguous results before editing routing rules.
"""
import argparse
import concurrent.futures
import csv
from collections import Counter, defaultdict
from pathlib import Path
import re
import threading
import time
import requests

ROOT = Path(__file__).resolve().parents[1]
RESOLVERS = ("https://dns.google/resolve", "https://cloudflare-dns.com/dns-query")
thread = threading.local()


def inventory():
    names = defaultdict(set)
    for src in ("core/matcher/presets.go", "core/matcher/downloads.go",
                "core/matcher/realtime.go", "game/seeds.go"):
        group = Path(src).stem
        for line in (ROOT / "internal" / src).read_text(encoding="utf8").splitlines():
            line = line.partition("//")[0]
            preset = re.search(r"(Preset\w+)\s*=\s*\[\]string", line)
            if preset:
                group = preset[1]
            if src == "game/seeds.go" and "addDomain(" not in line and "KnownRootDomains:" not in line:
                continue
            for raw in re.findall(r'"((?:\*\.)?[a-zA-Z0-9_.*-]+\.[a-zA-Z]{2,})"', line):
                name = raw.lower().removeprefix("*.")
                if len(name) > 253 or any(not re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", label)
                                         for label in name.split(".")):
                    raise ValueError("Invalid rule " + raw)
                names[name].add(group + (" (*)" if raw.startswith("*.") else ""))
    for path, pattern, group in [
        ("internal/web/server.go", r'Target:\s*"([a-zA-Z0-9.-]+):\d+"', "diagnostics"),
        ("internal/game/seeds.go", r'Endpoint:\s*"([a-zA-Z0-9.-]+)"', "route"),
    ]:
        for host in re.findall(pattern, (ROOT / path).read_text(encoding="utf8")):
            if not host[-1].isdigit():
                names[host.lower()].add(group)
    for host in ("github.com", "api.github.com", "raw.githubusercontent.com",
                 "release-assets.githubusercontent.com", "api.ipify.org", "api.telegram.org",
                 "checkip.amazonaws.com", "icanhazip.com", "ifconfig.me", "get.acme.sh",
                 "objects.githubusercontent.com", "acme-v02.api.letsencrypt.org",
                 "dns.google", "cloudflare-dns.com"):
        names[host].add("service")
    return names


def lookup(endpoint, name, qtype):
    if not hasattr(thread, "client"):
        thread.client = requests.Session()
    for attempt in range(3):
        try:
            time.sleep(0.15)
            res = thread.client.get(endpoint, params={"name": name, "type": qtype},
                                    timeout=(4, 7), headers={"Accept": "application/dns-json",
                                    "User-Agent": "HyperDNS-rule-check/1.0"})
            res.raise_for_status()
            data = res.json()
            if data.get("Status") == 3:
                return "NXDOMAIN"
            if data.get("Status") == 0:
                types = {"A": 1, "AAAA": 28, "NS": 2}
                if any(item.get("type") == types[qtype] for item in data.get("Answer", [])):
                    return qtype
                return "NODATA"
            failure = "DNS_" + str(data.get("Status"))
        except (requests.RequestException, ValueError) as exc:
            failure = "ERROR_" + type(exc).__name__
        time.sleep(0.5 * (attempt + 1))
    return failure


def resolve(name):
    answers = []
    for resolver in RESOLVERS:
        result = lookup(resolver, name, "A")
        if result == "NODATA":
            result = lookup(resolver, name, "AAAA")
        if result == "NODATA" and lookup(resolver, name, "NS") == "NS":
            result = "ZONE"
        answers.append(result)
    ok = sum(r in {"A", "AAAA"} for r in answers)
    if ok:
        status = "ADDRESS" if ok == 2 else "PARTIAL"
    elif set(answers) == {"NXDOMAIN"}:
        status = "NXDOMAIN"
    elif set(answers) <= {"NODATA", "ZONE"}:
        status = "ZONE" if "ZONE" in answers else "NODATA"
    else:
        status = "RECHECK"
    return (name, status, *answers)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--workers", type=int, choices=range(1, 13), default=6)
    args = parser.parse_args()
    names = inventory()
    print(f"Checking {len(names)} unique public names", flush=True)
    counts = Counter()
    with args.out.open("w", encoding="utf8", newline="") as out, concurrent.futures.ThreadPoolExecutor(args.workers) as pool:
        rows = csv.writer(out, lineterminator="\n")
        rows.writerow(["domain", "status", "google", "cloudflare", "rules"])
        for i, result in enumerate(pool.map(resolve, sorted(names)), 1):
            rows.writerow([*result, "; ".join(sorted(names[result[0]]))])
            counts[result[1]] += 1
            out.flush()
            if i % 100 == 0:
                print(i, dict(counts), flush=True)
    print(dict(counts))


if __name__ == "__main__":
    main()
