"""A private repository ships through a private image and a small public shop window."""

import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).parents[1]
SPEC = importlib.util.spec_from_file_location("butik", ROOT / "scripts/butik.py")
butik = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(butik)
PUBLISH = (ROOT / ".github/workflows/publish.yaml").read_text()

CURL = """#!/bin/bash
case "$*" in
  *"/token?"*) [ "$TOKEN_STATUS" = 200 ] && echo '{"token":"t"}' > "$RUNNER_TEMP/token.json"
    printf '%s' "$TOKEN_STATUS" ;;
  *"/manifests/"*) printf '%s' "$MANIFEST_STATUS" ;;
esac
"""


class PrivateReleaseTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)

    def test_shop_window_is_the_same_add_on_with_the_private_image_and_nothing_else(self):
        butik.write(ROOT, self.folder)
        names = sorted(p.relative_to(self.folder).as_posix() for p in self.folder.rglob("*") if p.is_file())
        self.assertEqual(names, ["README.md", "podconnect/config.yaml", "repository.yaml"])
        shown = (self.folder / "podconnect/config.yaml").read_text()
        source = butik.without_comments((ROOT / "podconnect/config.yaml").read_text())
        self.assertNotIn("#", shown)
        kept = [line for line in source.splitlines()
                if not line.startswith(("image:", "description:", "url:"))]
        self.assertEqual([line for line in shown.splitlines() if line in kept], kept)
        self.assertEqual(sorted(set(shown.splitlines()) - set(kept)), [
            'description: "Privat tilføjelse"',
            'image: "ghcr.io/bixelventures/{arch}-podconnect-privat"',
        ])
        self.assertIn('slug: "podconnect"', kept)
        self.assertNotIn("@", (self.folder / "repository.yaml").read_text())

    def test_shop_window_never_goes_back_to_an_older_version(self):
        butik.write(ROOT, self.folder)
        config = self.folder / "podconnect/config.yaml"
        config.write_text(butik.VERSION.sub('version: "99.0.0"', config.read_text()))
        before = config.read_text()
        with self.assertRaises(SystemExit):
            butik.write(ROOT, self.folder)
        self.assertEqual(config.read_text(), before)

    def test_code_is_uploaded_only_after_strangers_are_refused(self):
        stubs = {"docker": "#!/bin/bash\ncat > /dev/null\n", "curl": CURL, "sleep": "#!/bin/bash\n"}
        for name, body in stubs.items():
            (self.folder / name).write_text(body)
            (self.folder / name).chmod(0o755)
        for token, manifest, code in (("403", "", 0), ("401", "", 0), ("200", "401", 0),
                                      ("200", "200", 1), ("200", "404", 1), ("000", "", 1)):
            with self.subTest(token=token, manifest=manifest):
                done = subprocess.run(
                    ["bash", str(ROOT / "scripts/privat_pakke.sh"), "ghcr.io/owner/app-privat"],
                    env={**os.environ, "PATH": f"{self.folder}{os.pathsep}{os.environ['PATH']}",
                         "TOKEN_STATUS": token, "MANIFEST_STATUS": manifest, "RUNNER_TEMP": str(self.folder)},
                    capture_output=True, check=False)
                self.assertEqual(done.returncode, code, done.stderr)

    def test_a_private_repository_never_uploads_to_the_public_package(self):
        self.assertIn("ADDON_IMAGE: ghcr.io/bixelventures/${{ matrix.arch }}-podconnect"
                      "${{ github.event.repository.private && '-privat' || '' }}", PUBLISH)
        self.assertEqual(PUBLISH.count("ghcr.io/bixelventures/"), 1)
        self.assertIn("tags: ${{ env.ADDON_IMAGE }}:", PUBLISH)
        self.assertIn("--image \"$ADDON_IMAGE\"", PUBLISH)
        self.assertLess(PUBLISH.index("scripts/privat_pakke.sh"), PUBLISH.index("push: true"))
        shop = PUBLISH.split("\n  butik:\n", 1)[1]
        self.assertIn("needs: [publish]", shop)
        self.assertIn("if: github.ref == 'refs/heads/main' && github.event.repository.private", shop)
        control = (ROOT / ".github/workflows/verify-ha-control.yaml").read_text()
        self.assertIn("if: ${{ !github.event.repository.private &&", control.split("  publish-control:\n")[1])

    def test_the_image_carries_and_starts_the_matching_integration(self):
        dockerfile = (ROOT / "podconnect/Dockerfile").read_text()
        self.assertIn("COPY --from=integration . /integration/podconnect/", dockerfile)
        self.assertIn("RUN podconnect-manager integration check", dockerfile)
        self.assertEqual(PUBLISH.count("build-contexts: integration=./custom_components/podconnect"), 2)
        start = (ROOT / "podconnect/rootfs/etc/s6-overlay/s6-rc.d/manager/run").read_text()
        self.assertLess(start.index("(podconnect-manager integration &)"), start.index("exec podconnect-manager"))
        config = (ROOT / "podconnect/config.yaml").read_text()
        self.assertIn("  - type: homeassistant_config\n    read_only: false\n", config)
        self.assertIn("\nhomeassistant_api: true", config)
        promotion = (ROOT / "scripts/native_image_promotion.py").read_text()
        # A changed integration is a changed image: the same version may not be reused for it.
        self.assertIn("HEAD:custom_components/podconnect", promotion)


if __name__ == "__main__":
    unittest.main()
