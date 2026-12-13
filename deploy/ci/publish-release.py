#!/usr/bin/env python3
"""Publish a GitGoat (Forgejo/Gitea API) release and upload its assets.

  publish-release.py --tag v1.2.3 --sha <commit> --dir dist [--notes FILE]

Reads the API base from CMO_RELEASE_BASE_URL (default https://gitgoat.io), the
repository from CMO_RELEASE_REPO (owner/name) and the token from
CMO_RELEASE_TOKEN. The token is sent only in the Authorization header and is
never printed. Re-running for the same tag reuses the release and replaces
assets with the same name, so a failed upload can simply be retried.
Versions with a pre-release suffix (v1.2.3-rc.1) are published as prereleases.
"""
import argparse
import json
import os
import re
import sys
import urllib.error
import urllib.request
import uuid

TAG = re.compile(r"^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$")


class API:
    def __init__(self, base, repo, token):
        if not base.startswith("https://") and not re.match(r"^http://(127\.0\.0\.1|localhost)(:\d+)?$", base.rstrip("/")):
            raise SystemExit("release base URL must use https")
        self.root = base.rstrip("/") + "/api/v1/repos/" + repo
        self.token = token

    def call(self, method, path, body=None, data=None, ctype=None):
        req = urllib.request.Request(self.root + path, method=method)
        req.add_header("Authorization", "token " + self.token)
        req.add_header("Accept", "application/json")
        if body is not None:
            data = json.dumps(body).encode()
            ctype = "application/json"
        if ctype:
            req.add_header("Content-Type", ctype)
        try:
            with urllib.request.urlopen(req, data=data, timeout=300) as resp:
                raw = resp.read()
                return resp.status, json.loads(raw) if raw else None
        except urllib.error.HTTPError as err:
            return err.code, None


def multipart(name, blob):
    boundary = uuid.uuid4().hex
    head = ('--%s\r\nContent-Disposition: form-data; name="attachment"; filename="%s"\r\n'
            'Content-Type: application/octet-stream\r\n\r\n' % (boundary, name)).encode()
    return head + blob + ("\r\n--%s--\r\n" % boundary).encode(), "multipart/form-data; boundary=" + boundary


def publish(api, tag, sha, folder, notes=""):
    if not TAG.match(tag):
        raise SystemExit("tag must look like v1.2.3 or v1.2.3-rc.1: %r" % tag)
    files = sorted(f for f in os.listdir(folder) if os.path.isfile(os.path.join(folder, f)))
    if "SHA256SUMS" not in files:
        raise SystemExit("SHA256SUMS is missing from " + folder)
    status, rel = api.call("GET", "/releases/tags/" + tag)
    if status == 404:
        status, rel = api.call("POST", "/releases", {
            "tag_name": tag, "target_commitish": sha, "name": "Cache Me Outside " + tag,
            "body": notes, "draft": False, "prerelease": "-" in tag,
        })
        if status not in (200, 201):
            raise SystemExit("creating the release failed: HTTP %s" % status)
    elif status != 200:
        raise SystemExit("looking up the release failed: HTTP %s" % status)
    existing = {a["name"]: a["id"] for a in rel.get("assets") or []}
    for name in files:
        if name in existing:
            api.call("DELETE", "/releases/%d/assets/%d" % (rel["id"], existing[name]))
        with open(os.path.join(folder, name), "rb") as fh:
            data, ctype = multipart(name, fh.read())
        status, _ = api.call("POST", "/releases/%d/assets?name=%s" % (rel["id"], urllib.request.quote(name)), data=data, ctype=ctype)
        if status not in (200, 201):
            raise SystemExit("uploading %s failed: HTTP %s" % (name, status))
        print("uploaded " + name)
    return rel["id"]


def main(argv=None):
    ap = argparse.ArgumentParser()
    ap.add_argument("--tag", required=True)
    ap.add_argument("--sha", required=True)
    ap.add_argument("--dir", required=True)
    ap.add_argument("--notes", default="")
    a = ap.parse_args(argv)
    token = os.environ.get("CMO_RELEASE_TOKEN", "")
    repo = os.environ.get("CMO_RELEASE_REPO", "")
    if not token or not re.match(r"^[\w.-]+/[\w.-]+$", repo):
        raise SystemExit("CMO_RELEASE_TOKEN and CMO_RELEASE_REPO (owner/name) are required")
    notes = open(a.notes).read() if a.notes else ""
    api = API(os.environ.get("CMO_RELEASE_BASE_URL") or "https://gitgoat.io", repo, token)
    rid = publish(api, a.tag, a.sha, a.dir, notes)
    print("release %s published (id %d)" % (a.tag, rid))
    return 0


if __name__ == "__main__":
    sys.exit(main())
