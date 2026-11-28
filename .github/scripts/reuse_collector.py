"""Stage verified Collector binaries from the nearest published ancestor release."""

import hashlib
import json
import os
import re
import subprocess
from pathlib import Path

import yaml


WORKFLOW = ".github/workflows/release.yml"
BUILD_INPUTS = ("collector", ".cargo", "Cargo.toml", "Cargo.lock", "rust-toolchain", "rust-toolchain.toml")
TAG = r"v?[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]+)?"


def output(*args):
    return subprocess.check_output(args, text=True)


def recipe(ref):
    # Compare scalar text without YAML 1.1 coercing build settings (e.g. "on" to True).
    workflow = yaml.load(output("git", "show", f"{ref}:{WORKFLOW}"), Loader=yaml.BaseLoader)
    job = workflow["jobs"]["collector"].copy()
    # Scheduling the matrix differently does not change what the matrix builds.
    for key in ("if", "needs"):
        job.pop(key, None)
    return {"env": workflow.get("env"), "defaults": workflow.get("defaults"), "job": job}


def prepare(current_tag, dest):
    pages = json.loads(output("gh", "api", "--paginate", "--slurp", "repos/{owner}/{repo}/releases?per_page=100"))
    published = {
        r["tag_name"]: r.get("body") or ""
        for page in pages for r in page
        if not r["draft"] and r["tag_name"] != current_tag and re.fullmatch(TAG, r["tag_name"])
    }
    if not published:
        return
    # git describe ignores tags not reachable from HEAD (e.g. other release branches).
    matches = [arg for tag in published for arg in ("--match", tag)]
    source = output("git", "describe", "--tags", "--abbrev=0", *matches, "HEAD").strip()
    ref = f"refs/tags/{source}"
    if subprocess.run(["git", "diff", "--quiet", ref, "HEAD", "--", *BUILD_INPUTS]).returncode:
        print(f"Collector build inputs differ from {source}.")
        return
    current_recipe = recipe("HEAD")
    if recipe(ref) != current_recipe:
        print(f"Collector build configuration differs from {source}.")
        return

    platforms = current_recipe["job"]["strategy"]["matrix"]["include"]
    names = [f"yukideck-collector-{p['name']}{p['bin_ext']}" for p in platforms]
    dest.mkdir(parents=True, exist_ok=True)
    patterns = [arg for name in [*names, "SHA256SUMS.txt"] for arg in ("--pattern", name)]
    subprocess.run(["gh", "release", "download", source, "--dir", dest, *patterns], check=True)

    # Compare the complete manifest: a valid checksum for just one platform is not enough.
    sums = []
    for name in names:
        path = dest / name
        if path.stat().st_size == 0:
            raise ValueError(f"empty binary: {name}")
        with path.open("rb") as binary:
            sums.append(f"{hashlib.file_digest(binary, 'sha256').hexdigest()}  {name}")
    if sorted(sums) != sorted((dest / "SHA256SUMS.txt").read_text().splitlines()):
        raise ValueError("Collector checksum manifest does not match all platform binaries")

    # Before reuse was introduced, every release built its own Collector.
    origin = re.search(rf"^- \*\*Collector build tag\*\*: `({TAG})`\r?$", published[source], re.M)
    return source, origin[1] if origin else source


if __name__ == "__main__":
    try:
        result = prepare(os.environ["GITHUB_REF_NAME"], Path(os.environ["RUNNER_TEMP"]) / "verified-collector")
    except (OSError, subprocess.CalledProcessError, ValueError, KeyError, yaml.YAMLError) as err:
        print(f"::notice::Cannot reuse Collector: {err}")
        result = None
    if result:
        source, build = result
        with open(os.environ["GITHUB_OUTPUT"], "a") as outputs:
            print(f"source={source}\nbuild_tag={build}", file=outputs)
        print(f"Reusing Collector from {source} (built for {build})")
    else:
        print("No reusable Collector; running the build matrix.")
