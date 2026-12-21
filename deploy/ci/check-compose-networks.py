#!/usr/bin/env python3
"""Fail when a Compose network this repo creates is not pinned to an explicit subnet.

Every Compose file (and every generated topology) is resolved with
"docker compose config" and each non-external network must carry an ipam subnet that
does not overlap a reserved range: 192.168.0.0/16 (LANs) and 172.16.0.0/12 (Docker's
default pools) unless CMO_RESERVED_SUBNETS says otherwise.
Every Compose file tracked by git must be covered by a combination below.
"""
import ipaddress
import json
import os
import shutil
import subprocess
import sys
import tempfile

ROOT = os.path.normpath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
DEPLOY = os.path.join(ROOT, "deploy")
FORBIDDEN = [ipaddress.ip_network(n) for n in os.environ.get("CMO_RESERVED_SUBNETS", "192.168.0.0/16 172.16.0.0/12").split()]

COMBOS = [
    ["docker-compose.yml"],
    ["docker-compose.yml", "docker-compose.tenants.yml"],
    ["docker-compose.yml", "docker-compose.proxy-net.yml"],
    ["docker-compose.yml", "docker-compose.tenants.yml", "docker-compose.proxy-net.yml"],
    ["docker-compose.node.yml"],
    ["prod/docker-compose.yml"],
    ["prod/docker-compose.yml", "prod/docker-compose.edge.yml"],
    ["gitgoat/docker-compose.cmo-dropin.yml"],
]
ENV = "CMO_ADMIN_PASSWORD=x%s\nCMO_APP_PASSWORD=y%s\nCMO_ANNOUNCE_IP=127.0.0.1\nCMO_ADMIN_TOKEN=%s\n" % ("a" * 31, "b" * 31, "t" * 32)


def compose_cmd():
    if shutil.which("docker"):
        probe = subprocess.run(["docker", "compose", "version"], capture_output=True)
        if probe.returncode == 0:
            return ["docker", "compose"]
    if shutil.which("docker-compose"):
        return ["docker-compose"]
    sys.exit("neither 'docker compose' nor 'docker-compose' is available")


def resolve(cmd, files, env_file):
    args = list(cmd)
    for f in files:
        args += ["-f", f]
    args += ["--project-directory", DEPLOY, "--env-file", env_file, "config", "--format", "json"]
    out = subprocess.run(args, capture_output=True, text=True, cwd=DEPLOY)
    if out.returncode != 0:
        raise SystemExit("compose config failed for %s:\n%s" % (files, out.stderr.strip()))
    return json.loads(out.stdout)


def check(label, cfg, problems):
    nets = cfg.get("networks", {}) or {}
    if "default" in nets:
        problems.append("%s: implicit 'default' network (give every service an explicit pinned network or network_mode)" % label)
    for name, net in nets.items():
        if net.get("external"):
            continue
        subnets = [c.get("subnet") for c in ((net.get("ipam") or {}).get("config") or []) if c.get("subnet")]
        if not subnets:
            problems.append("%s: network '%s' has no pinned ipam subnet" % (label, name))
            continue
        for s in subnets:
            try:
                n = ipaddress.ip_network(s, strict=True)
            except ValueError as e:
                problems.append("%s: network '%s' subnet %r is invalid (%s)" % (label, name, s, e))
                continue
            if n.version != 4:
                continue
            for bad in FORBIDDEN:
                if n.overlaps(bad):
                    problems.append("%s: network '%s' subnet %s overlaps %s" % (label, name, s, bad))


def main():
    cmd = compose_cmd()
    problems = []
    with tempfile.TemporaryDirectory() as tmp:
        env_file = os.path.join(tmp, "env")
        with open(env_file, "w") as fh:
            fh.write(ENV)
        covered = set()
        for combo in COMBOS:
            covered.update(combo)
            check("+".join(combo), resolve(cmd, combo, env_file), problems)
        # Generated Sentinel and cluster topologies, rendered for two projects.
        for project in ("cache-me-outside", "cmo-ci"):
            for topology in ("sentinel", "cluster"):
                env = dict(os.environ, CMO_ENV_FILE=env_file, CMO_PROJECT=project, CMO_NETWORK=project,
                           CMO_NAME_PREFIX=project, CMO_CONFIG_ONLY="1")
                gen = os.path.join(DEPLOY, ".generated", project)
                shutil.rmtree(gen, ignore_errors=True)
                r = subprocess.run(["bash", "./render-topology.sh", topology], cwd=DEPLOY, env=env, capture_output=True, text=True)
                if r.returncode != 0:
                    problems.append("render-topology %s/%s failed: %s" % (project, topology, (r.stderr or r.stdout).strip()))
                    continue
                path = os.path.join(gen, "compose.yml")
                check("generated %s/%s" % (project, topology), resolve(cmd, [path], env_file), problems)
                shutil.rmtree(gen, ignore_errors=True)
    tracked = subprocess.run(["git", "ls-files"], cwd=ROOT, capture_output=True, text=True).stdout.split("\n")
    for path in tracked:
        base = os.path.basename(path)
        if base.startswith("docker-compose") and base.endswith((".yml", ".yaml")):
            rel = path[len("deploy/"):] if path.startswith("deploy/") else None
            if rel is None or rel not in covered:
                problems.append("compose file not covered by check-compose-networks.py: " + path)
    if problems:
        print("Compose network pin check FAILED:")
        for p in problems:
            print("  - " + p)
        return 1
    print("Compose network pin check passed: %d combinations plus generated topologies." % len(COMBOS))
    return 0


if __name__ == "__main__":
    sys.exit(main())
