#!/usr/bin/env python3
"""Writes sbom.spdx.json and sbom.cyclonedx.json for a release.

usage: gen-sbom.py <version> <out-dir> <go-modules.txt> [<go-modules.txt> ...]

Each input is the `go version -m` output that scripts/release.sh keeps next to
a binary (dist/workbench-<os>-<arch>/go-modules.txt). The modules of all the
inputs are merged, so one SBOM covers every platform of the release. Only Go
modules linked into the binaries are listed; the renderer's npm packages are
not (docs/go-packaging.md).

SOURCE_DATE_EPOCH sets the timestamp (default: 0), so the same inputs give the
same files.
"""
import hashlib
import json
import os
import sys
from datetime import datetime, timezone

MAIN = "github.com/axonops/axonops-workbench/go"


def read_modules(paths):
    """Returns {(path, version): h1 hash or ''} for every dependency."""
    mods = {}
    for p in paths:
        last = None
        with open(p, encoding="utf-8") as f:
            for line in f:
                cols = line.rstrip("\n").split("\t")
                cols = [c for c in cols if c != ""] if cols and cols[0] == "" else cols
                if not cols:
                    continue
                kind = cols[0]
                if kind == "dep" and len(cols) >= 3:
                    last = (cols[1], cols[2])
                    mods[last] = cols[3] if len(cols) > 3 else ""
                elif kind == "=>" and len(cols) >= 3 and last:
                    # a replacement: the code that is linked is the new one
                    mods.pop(last, None)
                    last = (cols[1], cols[2])
                    mods[last] = cols[3] if len(cols) > 3 else ""
    return mods


def purl(path, version):
    return "pkg:golang/%s@%s" % (path, version)


def spdx_id(path, version):
    digest = hashlib.sha256(("%s@%s" % (path, version)).encode()).hexdigest()[:16]
    return "SPDXRef-go-" + digest


def main(argv):
    if len(argv) < 4:
        print(__doc__, file=sys.stderr)
        return 2
    version, out = argv[1].lstrip("v"), argv[2]
    mods = read_modules(argv[3:])
    if not mods:
        print("gen-sbom: no dependencies found in the inputs", file=sys.stderr)
        return 1
    stamp = datetime.fromtimestamp(int(os.environ.get("SOURCE_DATE_EPOCH", "0")), timezone.utc)
    stamp = stamp.strftime("%Y-%m-%dT%H:%M:%SZ")
    items = sorted(mods.items())
    os.makedirs(out, exist_ok=True)

    packages = [{
        "SPDXID": "SPDXRef-axonops-workbench",
        "name": "AxonOps Workbench",
        "versionInfo": version,
        "downloadLocation": "https://github.com/axonops/axonops-workbench",
        "filesAnalyzed": False,
        "licenseConcluded": "Apache-2.0",
        "licenseDeclared": "Apache-2.0",
        "copyrightText": "NOASSERTION",
    }]
    rels = [{"spdxElementId": "SPDXRef-DOCUMENT", "relationshipType": "DESCRIBES",
             "relatedSpdxElement": "SPDXRef-axonops-workbench"}]
    for (path, ver), _ in items:
        sid = spdx_id(path, ver)
        packages.append({
            "SPDXID": sid,
            "name": path,
            "versionInfo": ver,
            "downloadLocation": "NOASSERTION",
            "filesAnalyzed": False,
            "licenseConcluded": "NOASSERTION",
            "licenseDeclared": "NOASSERTION",
            "copyrightText": "NOASSERTION",
            "externalRefs": [{"referenceCategory": "PACKAGE-MANAGER",
                              "referenceType": "purl", "referenceLocator": purl(path, ver)}],
        })
        rels.append({"spdxElementId": "SPDXRef-axonops-workbench",
                     "relationshipType": "DEPENDS_ON", "relatedSpdxElement": sid})
    spdx = {
        "spdxVersion": "SPDX-2.3",
        "dataLicense": "CC0-1.0",
        "SPDXID": "SPDXRef-DOCUMENT",
        "name": "axonops-workbench-%s" % version,
        "documentNamespace": "https://github.com/axonops/axonops-workbench/releases/v%s/sbom-%s" % (
            version, hashlib.sha256(json.dumps(items).encode()).hexdigest()[:16]),
        "creationInfo": {"created": stamp, "creators": ["Tool: axonops-workbench-gen-sbom"]},
        "packages": packages,
        "relationships": rels,
    }

    components = []
    for (path, ver), h1 in items:
        comp = {"type": "library", "bom-ref": purl(path, ver), "name": path,
                "version": ver, "purl": purl(path, ver)}
        if h1:
            comp["properties"] = [{"name": "go:sum", "value": h1}]
        components.append(comp)
    cdx = {
        "bomFormat": "CycloneDX",
        "specVersion": "1.5",
        "version": 1,
        "serialNumber": "urn:uuid:" + str(__import__("uuid").uuid5(
            __import__("uuid").NAMESPACE_URL, "axonops-workbench/%s/%s" % (version, json.dumps(items)))),
        "metadata": {
            "timestamp": stamp,
            "component": {"type": "application", "bom-ref": "axonops-workbench",
                          "name": "AxonOps Workbench", "version": version,
                          "licenses": [{"license": {"id": "Apache-2.0"}}]},
        },
        "components": components,
        "dependencies": [{"ref": "axonops-workbench", "dependsOn": [c["bom-ref"] for c in components]}],
    }

    for name, doc in (("sbom.spdx.json", spdx), ("sbom.cyclonedx.json", cdx)):
        with open(os.path.join(out, name), "w", encoding="utf-8") as f:
            json.dump(doc, f, indent=2, sort_keys=True)
            f.write("\n")
    print("gen-sbom: %d modules -> %s" % (len(items), out))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
