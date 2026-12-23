"""Write the shop window: the few public files Home Assistant reads to offer an update.

The source repository is private. The Supervisor names an installed add-on after the address of its
repository, so that address must keep answering: a small public repository with the old name holds
only this. The code itself is in the private image, which needs the key saved in Home Assistant.

    python3 scripts/butik.py <folder with the public repository>
"""

import re
import sys
from pathlib import Path

ADDON = "podconnect"
IMAGE = "ghcr.io/bixelventures/{arch}-podconnect-privat"
REPOSITORY = """name: PodConnect
url: "https://github.com/BixelVentures/podconnect"
maintainer: "BixelVentures"
"""
README = "Privat tilføjelse til ét hjem. Den kan ikke hentes uden adgangsnøgle.\n"
VERSION = re.compile(r'^version: "(\d+)\.(\d+)\.(\d+)"$', re.MULTILINE)


def without_comments(text):
    lines = []
    for line in text.splitlines():
        quote = ""
        for index, sign in enumerate(line):
            if quote:
                quote = "" if sign == quote else quote
            elif sign in "\"'":
                quote = sign
            elif sign == "#" and (index == 0 or line[index - 1].isspace()):
                line = line[:index]
                break
        if line.strip():
            lines.append(line.rstrip())
    return "\n".join(lines) + "\n"


def version(text):
    match = VERSION.search(text)
    if not match:
        raise SystemExit("config.yaml har intet versionsnummer")
    return tuple(int(part) for part in match.groups())


def config(source):
    text = without_comments(source)
    text = re.sub(r"^url:.*\n", "", text, flags=re.MULTILINE)
    description = 'description: "Privat tilføjelse"'
    for line, value in (("image", f'image: "{IMAGE}"'), ("description", description)):
        text, count = re.subn(rf"^{line}:.*$", value, text, flags=re.MULTILINE)
        if count != 1:
            raise SystemExit(f"config.yaml skal have præcis én linje med {line}")
    return text


def write(root, folder):
    new = config((root / ADDON / "config.yaml").read_text())
    target = folder / ADDON / "config.yaml"
    if target.exists() and version(target.read_text()) > version(new):
        raise SystemExit("Butikken viser allerede en nyere version; intet er ændret")
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(new)
    (folder / "repository.yaml").write_text(REPOSITORY)
    (folder / "README.md").write_text(README)


if __name__ == "__main__":
    write(Path(__file__).parents[1], Path(sys.argv[1]))
