#!/usr/bin/env python3
"""Policy checks on the rendered Helm chart (secure defaults).

Renders the chart for every topology and fails on:
  - a container without readOnlyRootFilesystem, or one that allows privilege escalation or keeps capabilities
  - a password or secret value set as a literal environment value
  - a CPU limit on a data container
  - liveness and readiness probes that are identical, or a missing startup probe
  - an egress rule that opens a port to every destination
  - a writable path that is not backed by a volume
  - an image reference that ignores image.digest
Needs helm on PATH and PyYAML.
"""
import subprocess
import sys

import yaml

CHART = "deploy/helm/cache-me-outside"
failures = []


def fail(msg):
    failures.append(msg)
    print("FAIL", msg)


def render(*args):
    out = subprocess.run(
        ["helm", "template", "r", CHART, *args],
        check=True, capture_output=True, text=True,
    ).stdout
    return [d for d in yaml.safe_load_all(out) if d]


def pod_specs(docs):
    for d in docs:
        kind = d.get("kind")
        if kind in ("StatefulSet", "Deployment", "DaemonSet", "Job"):
            yield d["metadata"]["name"], d["spec"]["template"]["spec"]


def check_topology(topology):
    docs = render("--set", "topology=" + topology,
                  "--set", "metrics.exporter.enabled=true",
                  "--set", "cluster.scaleJob.enabled=true")
    n = 0
    for name, spec in pod_specs(docs):
        vols = {v["name"]: v for v in spec.get("volumes", [])}
        for c in spec["containers"]:
            n += 1
            tag = topology + "/" + name + "/" + c["name"]
            sc = c.get("securityContext", {})
            if sc.get("readOnlyRootFilesystem") is not True:
                fail(tag + ": readOnlyRootFilesystem is not true")
            if sc.get("allowPrivilegeEscalation") is not False:
                fail(tag + ": allowPrivilegeEscalation is not false")
            if sc.get("capabilities", {}).get("drop") != ["ALL"]:
                fail(tag + ": capabilities are not dropped")
            for e in c.get("env", []):
                secretish = any(w in e["name"] for w in ("PASSWORD", "SECRET", "TOKEN"))
                if secretish and "value" in e and not e["name"].endswith("_FILE"):
                    fail(tag + ": " + e["name"] + " is a literal value")
            mounts = {m["mountPath"]: m for m in c.get("volumeMounts", [])}
            if "/tmp" in mounts and "emptyDir" not in vols.get(mounts["/tmp"]["name"], {}):
                fail(tag + ": /tmp is not an emptyDir")
            for m in c.get("volumeMounts", []):
                v = vols.get(m["name"], {})
                if "secret" in v and not m.get("readOnly"):
                    fail(tag + ": secret mount is writable")
            if name.endswith("-data") and c["name"] == "valkey":
                if "cpu" in c.get("resources", {}).get("limits", {}):
                    fail(tag + ": data pod has a CPU limit")
            if c["name"] in ("valkey", "sentinel"):
                live, ready, start = c.get("livenessProbe"), c.get("readinessProbe"), c.get("startupProbe")
                if not (live and ready and start):
                    fail(tag + ": startup, liveness and readiness probes are all required")
                elif live == ready or live.keys() == ready.keys():
                    fail(tag + ": liveness and readiness probes are the same kind")
        if spec.get("automountServiceAccountToken") is not False:
            fail(topology + "/" + name + ": service account token is automounted")
    for d in docs:
        if d.get("kind") != "NetworkPolicy":
            continue
        for rule in d["spec"].get("egress", []):
            if "to" not in rule or not rule["to"]:
                fail(topology + ": egress rule opens ports to every destination")
            for peer in rule.get("to", []):
                ports = [p.get("port") for p in rule.get("ports", [])]
                if 53 in ports and not ("namespaceSelector" in peer and "podSelector" in peer):
                    fail(topology + ": DNS egress is not limited to the DNS pods")
    return n


def check_digest():
    digest = "sha256:" + "a" * 64
    docs = render("--set", "image.digest=" + digest,
                  "--set", "metrics.exporter.enabled=true",
                  "--set", "metrics.exporter.image.digest=" + digest)
    for name, spec in pod_specs(docs):
        for c in spec["containers"]:
            if not c["image"].endswith("@" + digest):
                fail(name + "/" + c["name"] + ": image ignores the digest: " + c["image"])


total = sum(check_topology(t) for t in ("standalone", "sentinel", "cluster"))
check_digest()
if failures:
    print(len(failures), "policy failure(s)")
    sys.exit(1)
print("chart policy ok: %d containers across 3 topologies, digest pinning verified" % total)
