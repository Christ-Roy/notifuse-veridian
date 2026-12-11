"""Tests du patch de phase 2 (fiche 108) : appliqué à une COPIE de notifuse_common.py, jamais au fichier partagé."""
import importlib.util
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
PATCH = os.path.join(HERE, "patch_retrait_admin.py")
SOURCE = os.environ.get("NOTIFUSE_CLI_SRC", os.path.expanduser("~/.claude/skills/notifuse-cli/bin/notifuse_common.py"))


def load(path):
    spec = importlib.util.spec_from_file_location("nc_phase2", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class Phase2Tests(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.copy = os.path.join(self.dir, "notifuse_common.py")
        shutil.copy(SOURCE, self.copy)
        r = subprocess.run([sys.executable, PATCH, self.copy], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.nc = load(self.copy)

    def test_plus_d_emprunt_ni_de_route(self):
        with open(self.copy, encoding="utf-8") as f:
            code = f.read()
        self.assertFalse(hasattr(self.nc, "owner_login_url"))
        self.assertNotIn('"/api/sso/issue-magic-link"', code)
        self.assertNotIn('"sso:issue-magic-link"', code)

    def test_magic_link_refuse(self):
        class A:
            env = "prod"
            email = "x@test"
        with self.assertRaises(SystemExit):
            self.nc.cmd_magic_link(A())

    def test_call_hmac_bearer_sans_signature(self):
        captured = {}
        self.nc.hub_app_jwt = lambda env=None: "jwt-app"
        self.nc.hub_secret_for_env = lambda env: (_ for _ in ()).throw(AssertionError("super-clé lue"))

        def fake_request(url, method, headers, body):
            captured["headers"] = headers
            return 200, {}
        self.nc._request = fake_request
        self.nc.call_hmac("prod", "GET", "/api/tenants/x/status")
        self.assertEqual(captured["headers"]["Authorization"], "Bearer jwt-app")
        self.assertNotIn("X-Veridian-Hub-Signature", captured["headers"])

    def test_owner_jwt_sans_emprunt(self):
        self.nc.hub_app_jwt = lambda env=None: "jwt-app"
        self.assertEqual(self.nc._owner_jwt_impl("prod", "ws1"), "jwt-app")


if __name__ == "__main__":
    unittest.main()
