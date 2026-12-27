"""Prepare a reviewable grid update from the repository root. Never publish it."""

import json
import os
from pathlib import Path
import re
import subprocess

COMPOSE = Path("grid/buildbarn/compose.yaml")
PROVIDERS = {
    "bb-storage": ("bb-storage",),
    "bb-remote-execution": ("bb-scheduler", "bb-worker"),
    "bb-remote-asset": ("bb-remote-asset",),
}
TAG = r"[0-9]{8}T[0-9]{6}Z-[0-9a-f]{7,40}"
IMAGE = re.compile(r"(?m)^(\s*image: ghcr.io/buildbarn/)([\w-]+):([^\s]+)$")


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def latest(repo):
    refs = run("git", "ls-remote", "--tags", "--refs", "https://github.com/buildbarn/" + repo + ".git")
    releases = []
    for line in refs.splitlines():
        commit, tag = line.split("\trefs/tags/")
        if re.fullmatch(TAG, tag):
            if not commit.startswith(tag.split("-")[1]):
                raise ValueError(f"{repo}: tag {tag} disagrees with {commit}")
            releases.append(tag)
    return max(releases)


def check_images(text):
    pins = {}
    for _, name, pin in IMAGE.findall(text):
        if not re.fullmatch(TAG + r"@sha256:[a-f0-9]{64}", pin):
            raise ValueError(f"unlocked {name}: {pin}")
        if pins.setdefault(name, pin) != pin:
            raise ValueError(f"conflicting references to {name}")
    if set(pins) != {image for group in PROVIDERS.values() for image in group}:
        raise ValueError("unexpected Buildbarn image set")
    module = Path("build/grid/go.mod").read_text()
    for repo, names in PROVIDERS.items():
        tags = {pins[name].split("@")[0] for name in names}
        if len(tags) != 1:
            raise ValueError(f"inconsistent releases for {repo}")
        if repo != "bb-remote-asset":
            stamp, commit = tags.pop().split("-")
            version = stamp.replace("T", "").replace("Z", "") + "-" + commit
            if f"github.com/buildbarn/{repo} v0.0.0-{version}" not in module:
                raise ValueError(f"library and images differ for {repo}")


def images(tags):
    pins = {}
    for repo, names in PROVIDERS.items():
        for name in names:
            ref = f"ghcr.io/buildbarn/{name}:{tags[repo]}"
            digest = run("docker", "buildx", "imagetools", "inspect", "--format", "{{.Manifest.Digest}}", ref)
            if not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
                raise ValueError(f"no manifest digest for {ref}")
            pins[name] = tags[repo] + "@" + digest
    text = IMAGE.sub(lambda m: m[1] + m[2] + ":" + pins[m[2]], COMPOSE.read_text())
    return text


def edit(directory, *args):
    run("go", "-C", str(directory), "mod", "edit", *args)


def sync(versions):
    # go work sync calculates each module's graph independently. Give
    # those reads the same unpublished siblings as the workspace.
    work = Path("go.work")
    dirs = [Path(item["DiskPath"]) for item in json.loads(run("go", "work", "edit", "-json"))["Use"]]
    modules = {d: (d / "go.mod").read_text().split()[1] for d in dirs}
    if any(re.search(r"(?m)^replace\b", (d / "go.mod").read_text()) for d in dirs):
        raise ValueError("unexpected module-local replacements")
    paths = [work, Path("go.work.sum")] + [d / f for d in dirs for f in ("go.mod", "go.sum")]
    original = {p: p.read_bytes() if p.exists() else None for p in paths}
    try:
        edit("build/grid", *[f"-require={mod}@{v}" for mod, v in versions.items()])
        for d in dirs:
            edit(d, *[f"-replace={name}={path.resolve()}" for path, name in modules.items() if path != d])
        run("go", "work", "sync")
        for d in dirs:
            # The repository also builds modules independently. Workspace
            # mode alone can leave their checksums only in go.work.sum.
            subprocess.run(["go", "-C", str(d), "mod", "download"],
                           env=dict(os.environ, GOWORK="off"), check=True)
            edit(d, *[f"-dropreplace={name}" for path, name in modules.items() if path != d])
        # The published SDK must also pass go mod tidy outside this workspace.
        subprocess.run(["go", "-C", "sdk/go", "mod", "tidy"],
                       env=dict(os.environ, GOWORK="off"), check=True)
        # Preserve the repository's module order. Go must never select
        # another compiler or change the workspace version for an update.
        work.write_bytes(original[work])
        run("go", "mod", "graph")
        sums = Path("specs/go.sum")
        locks = set(sums.read_text().splitlines())
        for p in paths:
            if p.suffix == ".sum" and p.exists():
                locks.update(line for line in p.read_text().splitlines() if "/go.mod " in line)
        sums.write_text("\n".join(sorted(locks)) + "\n")
    except BaseException:
        for path, data in original.items():
            if data is None:
                path.unlink(missing_ok=True)
            else:
                path.write_bytes(data)
        raise


def main():
    os.environ["GOTOOLCHAIN"] = "local"
    tags = {repo: latest(repo) for repo in PROVIDERS}
    versions = {}
    for repo in ("bb-storage", "bb-remote-execution"):
        mod = "github.com/buildbarn/" + repo
        release = mod + "@" + tags[repo]
        version = run("go", "list", "-m", "-f", "{{.Version}}", release)
        if not re.fullmatch(r"v0\.0\.0-[0-9]{14}-[0-9a-f]{12}", version):
            raise ValueError(f"unexpected Go version for {release}: {version}")
        versions[mod] = version
        print(release, version, flush=True)
    compose = images(tags)
    current = json.loads(run("go", "-C", "build/grid", "mod", "edit", "-json"))
    pins = {req["Path"]: req["Version"] for req in current["Require"]}
    if any(version < pins[name] for name, version in versions.items()):
        raise ValueError("refusing to downgrade a grid library")
    if any(version != pins[name] for name, version in versions.items()):
        sync(versions)
    check_images(compose)
    COMPOSE.write_text(compose)


if __name__ == "__main__":
    main()
