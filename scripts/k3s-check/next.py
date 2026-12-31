#!/usr/bin/env python3
"""Which k3s releases are to be tried, and adding one that passed.

    next.py find             the releases to try, as JSON: [{"from", "to"}]
    next.py entry <release>  its entry for deploy/k3s/versions.json
    next.py add              adds the entry given on standard input to it
    next.py test
"""
import json, re, sys, urllib.parse, urllib.request
from pathlib import Path

LIST = Path(__file__).resolve().parents[2] / "deploy/k3s/versions.json"


def number(release):
    return tuple(int(n) for n in re.fullmatch(r"v(\d+)\.(\d+)\.(\d+)\+k3s(\d+)", release).groups())


def get(url):
    return urllib.request.urlopen(url, timeout=30).read().decode()


def find(listed, channels):
    """Each minor from the oldest validated one to k3s's stable, when it has a
    release newer than the validated ones and one of those leads to it: the
    newest before it, on the same minor or the one below."""
    out, stable = [], number(channels["stable"])
    for name, release in channels.items():
        n = number(release)
        if name == "stable" or n[:2] > stable[:2] or release in listed:
            continue
        before = [v for v in listed if number(v) < n and number(v)[0] == n[0] and n[1] - number(v)[1] <= 1]
        if before and n[:2] >= min(number(v) for v in listed)[:2]:
            out.append({"from": max(before, key=number), "to": release})
    return out


def entry(release, min_meshploy):
    sums, url = {}, "https://github.com/k3s-io/k3s/releases/download/" + urllib.parse.quote(release)
    for arch, binary in (("amd64", "k3s"), ("arm64", "k3s-arm64")):
        lines = dict(reversed(line.split()) for line in get(f"{url}/sha256sum-{arch}.txt").splitlines() if line.strip())
        sums[arch] = lines[binary]
    return {"k3s": release, "min_meshploy": min_meshploy, "sha256": sums}


def test():
    listed = ["v1.37.4+k3s1", "v1.37.3+k3s1"]
    assert find(listed, {"stable": "v1.37.4+k3s1", "v1.37": "v1.37.4+k3s1", "v1.36": "v1.36.8+k3s1"}) == []
    assert find(listed, {"stable": "v1.37.10+k3s1", "v1.37": "v1.37.10+k3s1"}) == [{"from": "v1.37.4+k3s1", "to": "v1.37.10+k3s1"}]
    # An older minor is followed too once it is validated.
    assert find(listed + ["v1.36.8+k3s1"], {"stable": "v1.37.4+k3s1", "v1.37": "v1.37.4+k3s1", "v1.36": "v1.36.9+k3s1"}) == [{"from": "v1.36.8+k3s1", "to": "v1.36.9+k3s1"}]
    # A newer minor waits until k3s calls it stable, and no minor is skipped.
    assert find(listed, {"stable": "v1.37.4+k3s1", "v1.38": "v1.38.1+k3s1"}) == []
    assert find(listed, {"stable": "v1.39.1+k3s1", "v1.38": "v1.38.2+k3s1", "v1.39": "v1.39.1+k3s1"}) == [{"from": "v1.37.4+k3s1", "to": "v1.38.2+k3s1"}]


def main():
    listed = json.loads(LIST.read_text())
    newest = max(listed, key=lambda r: number(r["k3s"]))
    match sys.argv[1:]:
        case ["find"]:
            channels = {c["name"]: c["latest"] for c in json.loads(get("https://update.k3s.io/v1-release/channels"))["data"]
                        if re.fullmatch(r"stable|v\d+\.\d+", c["name"]) and c.get("latest")}
            print(json.dumps(find([r["k3s"] for r in listed], channels)))
        case ["entry", release]:
            print(json.dumps(entry(release, newest["min_meshploy"])))
        case ["add"]:
            listed.append(json.load(sys.stdin))
            listed.sort(key=lambda r: number(r["k3s"]), reverse=True)
            LIST.write_text(json.dumps(listed, indent=2) + "\n")
        case ["test"]:
            test()
        case _:
            sys.exit(__doc__)


if __name__ == "__main__":
    main()
