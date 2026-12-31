#!/usr/bin/env python3
"""Branding guard for the public repository.

Cache Me Outside ships under its own name. This check fails when outside
logos, badges or links creep back into the files people read first (README,
docs, site, deploy, packaging, workflows). Source code under src/, deps/,
tests/ and utils/ is not scanned: it keeps its BSD-3-Clause copyright headers
and its upstream file and identifier names for compatibility.

It also keeps the image inventory closed. Only two kinds of image file may be
committed: the site placeholder favicon, and the official Cache Me Outside
brand kit files the web and desktop apps ship, listed one by one in BRAND_ASSETS
and DESKTOP_ASSETS. Any other
image (an outside logo, a badge, a screenshot) fails the check.
"""
import os
import re
import subprocess
import sys

# Official Cache Me Outside brand kit (favicons, mascot mark, 404 motif) served
# by the web app. Add a file here only when it comes from the brand kit.
BRAND_ASSETS = {
    "web/public/" + name for name in (
        "favicon.ico", "favicon.svg", "favicon-16x16.png", "favicon-32x32.png",
        "favicon-dark-16x16.png", "favicon-dark-32x32.png", "apple-touch-icon.png",
        "android-chrome-192x192.png", "android-chrome-512x512.png",
        "maskable-192x192.png", "maskable-512x512.png",
        "og-1200x630-dark.png", "og-1200x630-light.png",
        "brand/cmo-mark-light-mode.svg", "brand/cmo-mark-dark-mode.svg",
        "brand/cmo-mark-currentColor.svg", "brand/cmo-mark-dark-mode-512w.png",
        "brand/cmo-404-animated-light.svg", "brand/cmo-404-animated-dark.svg",
        "brand/cmo-404-animated-adaptive.svg",
        "brand/cmo-404-static-light-600w.png", "brand/cmo-404-static-dark-600w.png",
    )
}
# Official brand kit desktop icons packaged with the Electron app.
DESKTOP_ASSETS = {"desktop/build/" + name for name in ("icon.ico", "icon.icns", "icon.png")} | {
    "desktop/build/icons/%dx%d.png" % (n, n) for n in (16, 24, 32, 48, 64, 128, 256, 512, 1024)
} | {"desktop/src/renderer/public/logo.png"}
# Email signature banner (RSA-201) served at /email/ for mail clients.
EMAIL_SIGNATURE_ASSETS = {"web/public/email/admin-support-team.gif", "web/public/email/admin-support-team.png"}
IMAGE_ALLOWLIST = {"site/static/favicon.svg"} | BRAND_ASSETS | DESKTOP_ASSETS | EMAIL_SIGNATURE_ASSETS
IMAGE_EXT = (".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico", ".webp", ".bmp", ".avif")

SCAN_PREFIXES = (
    "README.md", "CONTRIBUTING.md", "SECURITY.md", "CODE_OF_CONDUCT.md", "AGENTS.md",
    "DEVELOPMENT_GUIDE.md", "00-RELEASENOTES", "Dockerfile", "valkey.conf", "sentinel.conf",
    "docs/", "design-docs/", "site/", "deploy/", "packaging/", "sdk/", "terraform/",
    ".github/", "cmake/", "web/", "desktop/",
)
# Files that explain this check or hold the rules themselves.
SKIP = {"deploy/ci/check-branding.py", "docs/PLAN-2026-12.md", "Dockerfile.modules"}
# Competitor research is allowed to name and link products it compares against.
SKIP_PREFIXES = ("docs/cache-me-outside/rea-feature-plan.md", "docs/research/", "web/package-lock.json", "desktop/package-lock.json")

FORBIDDEN = [
    (re.compile(r"shields\.io|img\.shields|badge\.svg|codecov\.io|coveralls\.io|scorecard\.dev|bestpractices\.(dev|coreinfrastructure)", re.I), "third-party badge"),
    (re.compile(r"valkey\.io|redis\.io|redis\.com|valkey-io/|github\.com/redis|linuxfoundation\.org|lfx\.", re.I), "outside project link"),
    (re.compile(r"!\[[^\]]*\]\(\s*https?://", re.I), "externally hosted markdown image"),
    (re.compile(r"<img\b[^>]*\bsrc=[\"']https?://", re.I), "externally hosted html image"),
    (re.compile(r"\bLinux Foundation\b|\bValkey (project|community|team|contributors?)\b", re.I), "outside project name used as branding"),
]


# User-facing web app, marketing shell, and public server-rendered copy must
# never leak external cache product names (Redis / Valkey). Protocol wire tests
# and internal compatibility helpers are excluded.
USER_FACING_PREFIXES = (
    "web/index.html",
    "web/src/",
    "internal/cmod/api/public.go",
    "internal/cmod/api/crawl.go",
)
USER_FACING_SKIP = {"web/src/app.test.tsx"}
USER_FACING_FORBIDDEN = re.compile(r"\b(redis|valkey)\b", re.I)

# Desktop renderer and legacy site pages: same rule, except that the connection
# URL scheme (redis:// and rediss://) and the program names (valkey-cli and the
# other binaries) are protocol and compatibility identifiers and stay.
APP_TEXT_PREFIXES = ("desktop/src/renderer/", "site/static/")
APP_TEXT_FORBIDDEN = re.compile(
    r"\b(redis|valkey)\b(?!s?://|-(cli|server|benchmark|sentinel|check-rdb|check-aof)\b)", re.I)

# Package metadata and installer text (for example the Debian description that
# `apt show` prints) must not name outside products. Lower-case program and
# config file names (valkey-server, valkey.conf) are compatibility names and stay.
PACKAGING_PREFIXES = ("packaging/",)
PACKAGING_FORBIDDEN = re.compile(r"\b(Redis|Valkey|REDIS|VALKEY)\b")


def tracked():
    out = subprocess.run(["git", "ls-files", "-z"], check=True, capture_output=True).stdout
    return [p for p in out.decode().split("\0") if p]


problems = []
files = tracked()

for path in files:
    if path.lower().endswith(IMAGE_EXT) and path not in IMAGE_ALLOWLIST:
        problems.append("%s: image file is not in the allowlist" % path)

for path in files:
    if path in SKIP or path.startswith(SKIP_PREFIXES) or not path.startswith(SCAN_PREFIXES):
        continue
    if path.lower().endswith(IMAGE_EXT) or not os.path.isfile(path):
        continue
    try:
        with open(path, encoding="utf-8") as fh:
            lines = fh.read().splitlines()
    except (UnicodeDecodeError, OSError):
        continue
    for n, line in enumerate(lines, 1):
        for rx, why in FORBIDDEN:
            if rx.search(line):
                problems.append("%s:%d: %s: %s" % (path, n, why, line.strip()[:100]))

for path in files:
    if path in USER_FACING_SKIP or not path.startswith(USER_FACING_PREFIXES):
        continue
    if path.lower().endswith(IMAGE_EXT) or not os.path.isfile(path):
        continue
    try:
        with open(path, encoding="utf-8") as fh:
            lines = fh.read().splitlines()
    except (UnicodeDecodeError, OSError):
        continue
    for n, line in enumerate(lines, 1):
        if USER_FACING_FORBIDDEN.search(line):
            problems.append("%s:%d: outside product name in user-facing surface: %s" % (path, n, line.strip()[:100]))

for prefixes, rx, why in (
    (APP_TEXT_PREFIXES, APP_TEXT_FORBIDDEN, "outside product name in app text"),
    (PACKAGING_PREFIXES, PACKAGING_FORBIDDEN, "outside product name in package text"),
):
    for path in files:
        if not path.startswith(prefixes) or path.lower().endswith(IMAGE_EXT) or not os.path.isfile(path):
            continue
        try:
            with open(path, encoding="utf-8") as fh:
                lines = fh.read().splitlines()
        except (UnicodeDecodeError, OSError):
            continue
        for n, line in enumerate(lines, 1):
            if rx.search(line):
                problems.append("%s:%d: %s: %s" % (path, n, why, line.strip()[:100]))

if problems:
    print("\n".join(problems))
    print("%d branding problem(s)" % len(problems))
    sys.exit(1)
print("branding ok: %d tracked files, images limited to the placeholder favicon and %d brand kit files" % (len(files), len(BRAND_ASSETS) + len(DESKTOP_ASSETS)))
