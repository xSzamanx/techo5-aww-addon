"""Writes catalog-entry.json for a release: this add-on's catalog entry, its files pinned.

Usage: python -I tools/entry.py VERSION DIST_DIR BASE_URL > catalog-entry.json
DIST_DIR holds addon.json and techo5-aww-arm, techo5-aww-arm64, as the release publishes them.
"""
import hashlib
import json
import os
import sys

version, dist, base = sys.argv[1], sys.argv[2], sys.argv[3].rstrip("/")


def pin(name):
    path = os.path.join(dist, name)
    data = open(path, "rb").read()
    return {"url": f"{base}/{name}", "sha256": hashlib.sha256(data).hexdigest(), "size": len(data)}


man = json.load(open(os.path.join(dist, "addon.json"), encoding="utf-8"))
entry = {
    "id": man["id"],
    "name": "Amazon wake words",
    "author": "xSzamanx",
    "summary": "Adds Amazon's own wake words (Alexa, Echo, Computer, Amazon), heard by the Echo's own engine, to the wake word selects.",
    "repo": "https://github.com/xSzamanx/techo5-aww-addon",
    "page": "https://github.com/xSzamanx/techo5-aww-addon#readme",
    "versions": [{
        "version": version,
        "min_techo5": {"show": "v1.6.73", "dot": "v1.0.100"},
        "binaries": {"arm": pin("techo5-aww-arm"), "arm64": pin("techo5-aww-arm64")},
        "ports": man["ports"],
        "root": man["root"],
        "memory_mb": man["memory_mb"],
        "disk_mb": 8,
        "manifest": pin("addon.json"),
        "requires": ["api1", "mic1", "wake1"],
        "api": man["api"],
        "capabilities": man["capabilities"],
    }],
}
json.dump(entry, sys.stdout, indent=2)
print()
