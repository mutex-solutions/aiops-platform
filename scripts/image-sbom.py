# SPDX-License-Identifier: Apache-2.0
"""List what is installed in an image of a public registry, as SPDX 2.3 (08-profiles-roadmap-adrs.md L21).

    python3 -I scripts/image-sbom.py docker.io/robustadev/holmes 0.46.0 sha256:<digest of one platform>

It fetches each layer, checks its digest, and reads the database of apk and the metadata of the Python
distributions from the file system that the layers make. It runs nothing of the image. A binary that no
package manager installed is not listed.
"""

import hashlib
import json
import re
import sys
import tarfile
import tempfile
import urllib.request
from email.parser import HeaderParser

SAYS = re.compile(r".*/[^/]+\.(dist-info/METADATA|egg-info/PKG-INFO)$|(usr/)?lib/apk/db/installed$")
MANIFEST = "application/vnd.oci.image.manifest.v1+json"


def fetch(repo, path, accept=""):
    # A token lasts for minutes, and a layer may take as long.
    scope = f"https://auth.docker.io/token?service=registry.docker.io&scope=repository:{repo}:pull"
    token = json.load(urllib.request.urlopen(scope))["token"]
    headers = {"Authorization": "Bearer " + token, **({"Accept": accept} if accept else {})}
    return urllib.request.urlopen(urllib.request.Request(f"https://registry-1.docker.io/v2/{repo}/{path}", headers=headers))


def digest(h):
    return "sha256:" + h.hexdigest()


def installed(repo, image):
    """Return the files of the image that say what is installed, by their path."""
    raw = fetch(repo, "manifests/" + image, MANIFEST).read()
    if digest(hashlib.sha256(raw)) != image:
        raise SystemExit("the manifest has another digest")
    found = {}
    for layer in json.loads(raw)["layers"]:
        h, blob = hashlib.sha256(), tempfile.TemporaryFile()
        with fetch(repo, "blobs/" + layer["digest"]) as r:
            while part := r.read(1 << 20):
                h.update(part)
                blob.write(part)
        if digest(h) != layer["digest"]:
            raise SystemExit("a layer has another digest")
        blob.seek(0)
        with tarfile.open(fileobj=blob, mode="r|gz") as tar:
            for m in tar:
                name = m.name.removeprefix("./")
                at, _, base = name.rpartition("/")
                if base.startswith(".wh."):  # the layer takes a file away, or all below a directory
                    gone = at if base == ".wh..wh..opq" else f"{at}/{base[4:]}".lstrip("/")
                    found = {k: v for k, v in found.items() if k != gone and not k.startswith(gone + "/")}
                elif m.isfile() and SAYS.match(name):
                    found[name] = tar.extractfile(m).read().decode("utf-8", "replace")
    return found


def packages(found):
    """Return the sorted (manager, name, version, licence as the package states it)."""
    out = set()
    for path, text in found.items():
        if path.endswith("installed"):
            for record in text.split("\n\n"):
                f = {line[0]: line[2:] for line in record.splitlines() if line[1:2] == ":"}
                if "P" in f:
                    out.add(("apk", f["P"], f["V"], f.get("L", "")))
            continue
        h = HeaderParser().parsestr(text)
        said = (h.get("License-Expression") or h.get("License") or "").splitlines()
        classes = [c.split(" :: ")[-1] for c in h.get_all("Classifier", []) if c.startswith("License")]
        out.add(("pypi", h["Name"], h["Version"], said[0][:80] if said else "; ".join(classes)))
    return sorted(out)


def document(name, version, image, found):
    list_ = [{"SPDXID": "SPDXRef-Image", "name": name, "versionInfo": f"{version}@{image}", "downloadLocation": "NOASSERTION", "filesAnalyzed": False}]
    for i, (manager, package, release, licence) in enumerate(packages(found)):
        list_.append({"SPDXID": f"SPDXRef-{i}", "name": package, "versionInfo": release, "downloadLocation": "NOASSERTION", "filesAnalyzed": False,
                      **({"licenseComments": licence} if licence else {}),
                      "externalRefs": [{"referenceCategory": "PACKAGE-MANAGER", "referenceType": "purl", "referenceLocator": f"pkg:{manager}/{package}@{release}"}]})
    head = {"spdxVersion": "SPDX-2.3", "dataLicense": "CC0-1.0", "SPDXID": "SPDXRef-DOCUMENT", "name": f"{name}@{image}",
            "documentNamespace": f"https://{name}@{image}", "creationInfo": {"created": "1970-01-01T00:00:00Z", "creators": ["Tool: scripts/image-sbom.py"]}}
    lines = ",\n".join(json.dumps(p, sort_keys=True) for p in list_)
    return json.dumps(head, indent=1)[:-2] + ',\n "packages": [\n' + lines + "\n ]\n}\n"


if __name__ == "__main__":
    image, tag, of = sys.argv[1:]
    sys.stdout.write(document(image, tag, of, installed(image.removeprefix("docker.io/"), of)))
