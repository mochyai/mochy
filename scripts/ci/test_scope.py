import csv
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from scope import WEB_FIXTURES, automatic, changes, defer, manual, scope

SCOPE_SCRIPT = Path(__file__).resolve().with_name("scope.py")
REPO_ROOT = Path(__file__).resolve().parents[2]


def parse_outputs(text):
    out = {}
    for line in text.splitlines():
        if not line.strip():
            continue
        k, v = line.split("=", 1)
        out[k] = v
    return out


def init_repo(repo):
    def git(*args):
        return subprocess.run(
            ["git", "-c", "user.name=CI", "-c", "user.email=ci@example.org", *args],
            cwd=repo,
            check=True,
            capture_output=True,
            text=True,
        )

    git("init", "-q")
    return git


class ScopeTest(unittest.TestCase):
    def test_combinations(self):
        catalog = "internal/model/domain/preset/models.json"
        cases = [
            (["web/src/a.ts"], {"web", "live"}),
            (["web/Dockerfile"], {"web", "live"}),
            (["web/scripts/guard/ratchet.sh"], {"web", "live"}),
            ([".github/workflows/web.yml"], {"web", "live"}),
            ([".github/workflows/frontend.yml"], {"web", "live"}),
            (["go.mod"], {"backend", "live"}),
            (["Dockerfile"], {"backend", "live"}),
            (["Dockerfile", "web/Dockerfile"], {"backend", "web", "live"}),
            ([".dockerignore"], {"backend", "live"}),
            ([".github/actions/setup-go-cache/action.yml"], {"backend", "live"}),
            ([".github/workflows/backend.yml"], {"backend", "live"}),
            ([".github/workflows/live.yml"], {"backend", "live"}),
            ([".github/workflows/publish.yml"], {"backend", "live"}),
            ([".github/workflows/sandbox-image.yml"], {"backend", "live"}),
            (["deploy/sandbox/Dockerfile"], {"backend", "live"}),
            (["scripts/guard/shape.sh"], {"backend", "live"}),
            (["scripts/guard/ratchet.conf"], {"backend", "live"}),
            (["scripts/guard/skips.txt"], {"backend", "live"}),
            (["scripts/guard/skipcheck/main.go"], {"backend", "live"}),
            (["scripts/guard/singleimpl/main.go"], {"backend", "live"}),
            (["internal/model/httpapi/testdata/web-provider.json"], {"backend", "web", "live"}),
            ([catalog], {"catalog"}),
            ([".github/workflows/model-catalog.yml"], {"catalog"}),
            ([catalog, "web/a"], {"web", "live", "catalog"}),
            ([catalog, "go.mod", "web/a"], {"backend", "web", "live", "catalog"}),
        ]
        for paths, expected in cases:
            with self.subTest(paths=paths):
                self.assertEqual({k for k, v in scope(paths).items() if v}, expected)

    def test_prose_keeps_commit_checks_without_selecting_an_image(self):
        plain_prose = ["README.md", "CLAUDE.md", "CONTRIBUTING.md", "SECURITY.md",
                       "docs/quickstart.md", "docs/architecture/00-overview.md",
                       "docs/ios-ui-spec/01-navigation-and-sidebar.md",
                       "docs/android-ui-spec/01-navigation-and-sidebar.md"]
        living_prose = ["AGENTS.md", "docs/principles.md", "docs/decisions.md",
                        "docs/knowledge/go-runtime.md"]
        for path in plain_prose:
            for deferred in (False, True):
                with self.subTest(path=path, deferred=deferred):
                    self.assertEqual(automatic({path}, deferred), dict(
                        backend=False, web=False, live=False, catalog=False,
                        docrefs=False, defer=deferred, root_commits=True, web_commits=False))
        for path in living_prose:
            for deferred in (False, True):
                with self.subTest(path=path, deferred=deferred):
                    self.assertEqual(automatic({path}, deferred), dict(
                        backend=False, web=False, live=False, catalog=False,
                        docrefs=True, defer=deferred, root_commits=True, web_commits=False))

    def test_living_docs_with_backend_change_do_not_duplicate_docrefs_job(self):
        result = automatic({"AGENTS.md", "go.mod"})
        self.assertTrue(result["backend"])
        self.assertFalse(result["docrefs"])

        mixed_web = automatic({"docs/principles.md", "web/src/a.ts"})
        self.assertFalse(mixed_web["backend"])
        self.assertTrue(mixed_web["web"])
        self.assertTrue(mixed_web["docrefs"])

    def test_mobile_paths_check_root_commits_without_running_backend_or_live(self):
        mobile_paths = [
            "ios/App/Main.swift",
            "ios/Packages/MochyCore/Sources/MochyCore/Foo.swift",
            "android/app/build.gradle.kts",
            ".github/workflows/ios.yml",
            ".github/workflows/android.yml",
        ]
        for path in mobile_paths:
            with self.subTest(path=path):
                self.assertEqual({k for k, v in scope([path]).items() if v}, set())
                self.assertEqual(automatic({path}), dict(
                    backend=False, web=False, live=False, catalog=False,
                    docrefs=False, defer=False, root_commits=True, web_commits=False))

        # Mixed mobile + backend still triggers backend and live.
        mixed = automatic({"ios/App/Main.swift", "internal/push/app/service.go"})
        self.assertTrue(mixed["backend"])
        self.assertTrue(mixed["live"])
        self.assertFalse(mixed["web"])
        self.assertFalse(mixed["root_commits"])

    def test_dev_push_scopes_against_origin_main_merge_base(self):
        with tempfile.TemporaryDirectory() as repo:
            git = init_repo(repo)
            Path(repo, "main.go").write_text("package main\n")
            git("add", "main.go")
            git("commit", "-qm", "base")
            main_sha = git("rev-parse", "HEAD").stdout.strip()
            git("update-ref", "refs/remotes/origin/main", main_sha)

            git("checkout", "-qb", "dev")
            Path(repo, "ios", "App").mkdir(parents=True)
            Path(repo, "ios", "App", "View.swift").write_text("// ios\n")
            git("add", "ios/App/View.swift")
            git("commit", "-qm", "feat(ios): mobile only")

            event_file = Path(repo, "event.json")
            event_file.write_text(json.dumps({"before": "0" * 40, "forced": True}))
            env = {
                **os.environ,
                "GITHUB_EVENT_NAME": "push",
                "GITHUB_REF": "refs/heads/dev",
                "GITHUB_EVENT_PATH": str(event_file),
            }
            proc = subprocess.run(
                [sys.executable, "-I", str(SCOPE_SCRIPT)],
                cwd=repo,
                env=env,
                check=True,
                capture_output=True,
                text=True,
            )
            out = parse_outputs(proc.stdout)
            self.assertEqual(out["backend"], "false")
            self.assertEqual(out["web"], "false")
            self.assertEqual(out["live"], "false")
            self.assertEqual(out["root_commits"], "true")
            self.assertEqual(out["base"], main_sha)

    def test_all_shared_web_fixtures_exist_and_trigger_both_suites(self):
        self.assertGreaterEqual(len(WEB_FIXTURES), 6)
        for fixture in sorted(WEB_FIXTURES):
            with self.subTest(fixture=fixture):
                self.assertTrue((REPO_ROOT / fixture).is_file(), f"missing shared fixture: {fixture}")
                self.assertEqual({k for k, v in scope([fixture]).items() if v}, {"backend", "web", "live"})
                auto = automatic({fixture})
                self.assertTrue(auto["backend"])
                self.assertTrue(auto["web"])
                self.assertTrue(auto["live"])
                self.assertFalse(auto["catalog"])
                self.assertFalse(auto["root_commits"])

    def test_mixed_changes_keep_the_affected_suites_and_check_commits_once(self):
        cases = [
            ("web/a", {"web", "live", "root_commits"}),
            ("web/Dockerfile", {"web", "live", "root_commits"}),
            ("web/scripts/guard/hygiene.sh", {"web", "live", "root_commits"}),
            ("web/docs/design-system.md", {"web", "live", "root_commits"}),
            ("internal/model/domain/preset/models.json", {"catalog", "root_commits"}),
            ("internal/resourceuri/testdata/cases.json", {"backend", "web", "live"}),
        ]
        for path in ["docs/verification.md", "docs/legacy-tests.tsv", "docs/compose.yaml",
                     "docs/architecture/plan.json", "docs/testdata/case.md", "internal/resourceuri/attachment.go",
                     "internal/run/domain/loop/compaction_prompt.md", "internal/run/agui/testdata/spec/UPSTREAM.md",
                     "Dockerfile", ".github/actions/setup-go-cache/action.yml",
                     "scripts/guard/hygiene-allow.txt", "scripts/guard/shape.sh", "scripts/guard/skips.txt",
                     "scripts/ci/scope.py", "scripts/ci/prepare-runner.sh", ".github/workflows/ci.yml"]:
            cases.append((path, {"backend", "live"}))
        for path, expected in cases:
            with self.subTest(path=path):
                result = automatic({"README.md", path})
                self.assertEqual({k for k, v in result.items() if v}, expected)
        for path in ["web/a", "go.mod", "internal/resourceuri/testdata/cases.json"]:
            result = automatic({"README.md", path}, deferred=True)
            self.assertTrue(result["root_commits"])
            self.assertEqual(result["web_commits"], result["web"])

    def test_legacy_decision_references_still_run_the_ledger_check(self):
        ledger = Path(__file__).resolve().parents[2] / "docs/legacy-tests.tsv"
        with ledger.open() as f:
            for row in csv.reader(f, delimiter="\t"):
                if row and not row[0].startswith("#") and row[2] == "-":
                    path = os.path.normpath(row[3].split("#")[0])
                    self.assertTrue(automatic({path})["backend"], path)

    def test_moving_code_to_docs_still_supersedes_the_image(self):
        with tempfile.TemporaryDirectory() as repo:
            def git(*args):
                subprocess.run(["git", "-c", "user.name=CI", "-c", "user.email=ci@example.org", *args],
                               cwd=repo, check=True)

            git("init", "-q")
            Path(repo, "main.go").write_text("package main")
            git("add", "main.go")
            git("commit", "-qm", "original")
            git("mv", "main.go", "README.md")
            git("commit", "-qm", "rename")
            git("rm", "-q", "README.md")
            git("commit", "-qm", "remove")
            with patch.dict(os.environ, GIT_DIR=str(Path(repo, ".git"))):
                self.assertTrue(automatic(changes("HEAD~2...HEAD^"))["backend"])
                self.assertTrue(automatic(changes("HEAD~2..HEAD", history=True))["backend"])
                deleted = automatic(changes("HEAD^..HEAD", history=True))
                self.assertFalse(deleted["live"])
                self.assertTrue(deleted["root_commits"])

    def test_renames_across_boundaries_cover_both_sides(self):
        with tempfile.TemporaryDirectory() as repo:
            git = init_repo(repo)
            Path(repo, "web", "src").mkdir(parents=True)
            Path(repo, "internal", "model", "domain", "preset").mkdir(parents=True)
            Path(repo, "docs").mkdir()

            Path(repo, "web", "src", "app.ts").write_text("export const x = 1\n")
            Path(repo, "internal", "svc.go").write_text("package internal\n")
            Path(repo, "internal", "model", "domain", "preset", "models.json").write_text("{}\n")
            git("add", ".")
            git("commit", "-qm", "base")

            # web -> prose still selects web + live.
            git("mv", "web/src/app.ts", "README.md")
            git("commit", "-qm", "rename web to docs")
            # backend -> web selects both backend and web via --no-renames.
            git("mv", "internal/svc.go", "web/src/svc.ts")
            git("commit", "-qm", "rename backend to web")
            # catalog -> prose still selects catalog.
            git("mv", "internal/model/domain/preset/models.json", "docs/models.md")
            git("commit", "-qm", "rename catalog to docs")

            with patch.dict(os.environ, GIT_DIR=str(Path(repo, ".git"))):
                web_to_docs = automatic(changes("HEAD~3...HEAD~2"))
                self.assertFalse(web_to_docs["backend"])
                self.assertTrue(web_to_docs["web"])
                self.assertTrue(web_to_docs["live"])
                self.assertTrue(web_to_docs["root_commits"])

                cross = automatic(changes("HEAD~2...HEAD^"))
                self.assertTrue(cross["backend"])
                self.assertTrue(cross["web"])
                self.assertTrue(cross["live"])

                cat_to_docs = automatic(changes("HEAD^...HEAD"))
                self.assertFalse(cat_to_docs["backend"])
                self.assertFalse(cat_to_docs["web"])
                self.assertFalse(cat_to_docs["live"])
                self.assertTrue(cat_to_docs["catalog"])
                self.assertTrue(cat_to_docs["root_commits"])

    def test_revert_still_supersedes_the_previous_image(self):
        with tempfile.TemporaryDirectory() as repo:
            def git(*args):
                subprocess.run(["git", *args], cwd=repo, check=True)

            git("init", "-q")
            file = Path(repo, "web", "index.html")
            file.parent.mkdir()
            for value in ("original", "changed", "original"):
                file.write_text(value)
                git("add", "web")
                git("-c", "user.name=CI", "-c", "user.email=ci@example.org", "commit", "-qm", value)
            with patch.dict(os.environ, GIT_DIR=str(Path(repo, ".git"))):
                self.assertEqual(changes("HEAD~2..HEAD"), set())
                self.assertEqual(changes("HEAD~2..HEAD", history=True), {"web/index.html"})

    def test_manual_release_checks_the_revision_and_requested_image(self):
        with patch("scope.changes", return_value={"web/a", "internal/model/domain/preset/models.json"}) as diff:
            self.assertEqual(manual("backend", False), dict(backend=True, web=False, live=False, catalog=False))
            diff.assert_not_called()
            self.assertEqual(manual("backend", True), dict(backend=True, web=True, live=True, catalog=True))
            diff.assert_called_once_with("HEAD^..HEAD")
            self.assertFalse(manual("web", True)["backend"])
        with patch("scope.changes", return_value={"go.mod"}):
            self.assertEqual(manual("web", True), dict(backend=True, web=True, live=True, catalog=False))

    def test_cli_manual_dispatch_modes(self):
        with tempfile.TemporaryDirectory() as repo:
            git = init_repo(repo)
            Path(repo, "web").mkdir()
            Path(repo, "Dockerfile").write_text("FROM scratch\n")
            Path(repo, "web", "Dockerfile").write_text("FROM scratch\n")
            git("add", ".")
            git("commit", "-qm", "initial")

            Path(repo, "web", "Dockerfile").write_text("FROM nginx:1.27-alpine\n")
            git("add", "web/Dockerfile")
            git("commit", "-qm", "touch web dockerfile")

            event_path = Path(repo, "event.json")
            event_path.write_text(json.dumps({}))

            def run_cli(ref, target, flake):
                env = {
                    **os.environ,
                    "GITHUB_EVENT_PATH": str(event_path),
                    "GITHUB_EVENT_NAME": "workflow_dispatch",
                    "GITHUB_REF": ref,
                    "TARGET": target,
                    "FLAKE": flake,
                }
                proc = subprocess.run(
                    [sys.executable, "-I", str(SCOPE_SCRIPT)],
                    cwd=repo,
                    env=env,
                    check=True,
                    capture_output=True,
                    text=True,
                )
                return parse_outputs(proc.stdout)

            # Main release for backend still rechecks HEAD^..HEAD's web change + live.
            self.assertEqual(
                run_cli("refs/heads/main", "backend", "false"),
                {"backend": "true", "web": "true", "live": "true", "catalog": "false"},
            )
            # Main release for web does not pull in backend when HEAD^..HEAD only touched web.
            self.assertEqual(
                run_cli("refs/heads/main", "web", "false"),
                {"backend": "false", "web": "true", "live": "true", "catalog": "false"},
            )
            # Flake dispatch on main runs only backend (no web, no live, no publish).
            self.assertEqual(
                run_cli("refs/heads/main", "backend", "true"),
                {"backend": "true", "web": "false", "live": "false", "catalog": "false"},
            )
            # Non-main branch dispatch runs only the requested target without live.
            self.assertEqual(
                run_cli("refs/heads/feature-x", "backend", "false"),
                {"backend": "true", "web": "false", "live": "false", "catalog": "false"},
            )

    def test_cli_newer_supersedes_per_image_and_fails_closed_on_divergence(self):
        with tempfile.TemporaryDirectory() as repo:
            git = init_repo(repo)
            Path(repo, "web").mkdir()
            Path(repo, ".github", "actions", "setup-go-cache").mkdir(parents=True)
            Path(repo, "Dockerfile").write_text("FROM scratch\n")
            Path(repo, "web", "Dockerfile").write_text("FROM scratch\n")
            Path(repo, "README.md").write_text("v0\n")
            git("add", ".")
            git("commit", "-qm", "base")
            base = git("rev-parse", "HEAD").stdout.strip()

            def run_newer(fetch_ref, *, expect_ok=True):
                git("fetch", "-q", ".", fetch_ref)
                proc = subprocess.run(
                    [sys.executable, "-I", str(SCOPE_SCRIPT), "--newer"],
                    cwd=repo,
                    capture_output=True,
                    text=True,
                )
                if expect_ok:
                    self.assertEqual(proc.returncode, 0, proc.stderr)
                    return parse_outputs(proc.stdout)
                self.assertNotEqual(proc.returncode, 0)
                return proc

            # Identical revision: nothing supersedes either image.
            same = run_newer(base)
            self.assertEqual(same["backend"], "false")
            self.assertEqual(same["web"], "false")
            self.assertEqual(same["live"], "false")

            # Prose-only newer commit must not block promoting an earlier image.
            Path(repo, "README.md").write_text("v1\n")
            git("add", "README.md")
            git("commit", "-qm", "docs update")
            docs_tip = git("rev-parse", "HEAD").stdout.strip()

            git("checkout", "-q", base)
            docs_newer = run_newer(docs_tip)
            self.assertEqual(docs_newer["backend"], "false")
            self.assertEqual(docs_newer["web"], "false")
            self.assertEqual(docs_newer["root_commits"], "true")

            # Web-only newer commit supersedes web but leaves backend eligible to promote.
            git("checkout", "-q", docs_tip)
            Path(repo, "web", "Dockerfile").write_text("FROM nginx:1.27-alpine\n")
            git("add", "web/Dockerfile")
            git("commit", "-qm", "web dockerfile")
            web_tip = git("rev-parse", "HEAD").stdout.strip()

            git("checkout", "-q", base)
            web_newer = run_newer(web_tip)
            self.assertEqual(web_newer["backend"], "false")
            self.assertEqual(web_newer["web"], "true")

            # Backend-only newer commit (and revert back to base content) supersedes backend
            # even when net tree diff is empty, without superseding web.
            git("checkout", "-q", docs_tip)
            Path(repo, ".github", "actions", "setup-go-cache", "action.yml").write_text("name: test\n")
            git("add", ".github/actions/setup-go-cache/action.yml")
            git("commit", "-qm", "add action")
            git("rm", "-q", ".github/actions/setup-go-cache/action.yml")
            git("commit", "-qm", "revert action")
            reverted_backend_tip = git("rev-parse", "HEAD").stdout.strip()

            git("checkout", "-q", base)
            backend_newer = run_newer(reverted_backend_tip)
            self.assertEqual(backend_newer["backend"], "true")
            self.assertEqual(backend_newer["web"], "false")

            # Diverged history (HEAD is not an ancestor of FETCH_HEAD) fails closed.
            git("checkout", "-q", web_tip)
            run_newer(reverted_backend_tip, expect_ok=False)

    def test_only_configured_same_repo_author_and_sender(self):
        user = {"type": "User", "id": 42}
        pr = {"head": {"repo": {"id": 7}}, "base": {"ref": "main"}, "user": user}
        event = {"action": "synchronize", "repository": {"id": 7}, "sender": user, "pull_request": pr}
        paths = {"go.mod"}
        self.assertTrue(defer(event, "42", paths))
        for protected in [".github/workflows/ci.yml", ".github/actions/setup-go-cache/action.yml",
                          "scripts/ci/scope.py", "scripts/ci/start-services.sh"]:
            with self.subTest(protected=protected):
                self.assertFalse(defer(event, "42", paths | {protected}))
        for config in [None, "", "0042", "42.0", "43"]:
            self.assertFalse(defer(event, config, paths))
        other = {"type": "User", "id": 43}
        for change in [{"user": other}, {"user": None}, {"base": {"ref": "dev"}},
                       {"head": {"repo": {"id": 8}}}, {"head": {"repo": None}}]:
            self.assertFalse(defer(dict(event, pull_request={**pr, **change}), "42", paths))
        for sender in [None, other, {"type": "Bot", "id": 42}]:
            self.assertFalse(defer(dict(event, sender=sender), "42", paths))


class CpuCoresAndAdaptiveMakeTest(unittest.TestCase):
    CPU_CORES_SCRIPT = Path(__file__).resolve().with_name("cpu-cores.sh")

    def run_cores(self, env_overrides):
        env = {k: v for k, v in os.environ.items() if k not in {"GOMAXPROCS", "CGROUP_ROOT"}}
        env.update(env_overrides)
        proc = subprocess.run(
            ["sh", str(self.CPU_CORES_SCRIPT)],
            cwd=REPO_ROOT,
            env=env,
            check=True,
            capture_output=True,
            text=True,
        )
        return int(proc.stdout.strip())

    def test_gomaxprocs_override(self):
        self.assertEqual(self.run_cores({"GOMAXPROCS": "6"}), 6)

    def test_cgroup_v2_and_v1_quotas_clamp_host_cores(self):
        host = self.run_cores({"CGROUP_ROOT": "/nonexistent-cgroup-dir"})
        self.assertGreaterEqual(host, 1)

        with tempfile.TemporaryDirectory() as cg:
            # cgroup v2 quota smaller than host clamps down; ceiling rounds partial core up.
            Path(cg, "cpu.max").write_text("150000 100000\n")
            self.assertEqual(self.run_cores({"CGROUP_ROOT": cg}), min(host, 2))

            Path(cg, "cpu.max").write_text("max 100000\n")
            self.assertEqual(self.run_cores({"CGROUP_ROOT": cg}), host)

        with tempfile.TemporaryDirectory() as cg:
            # cgroup v1 quota/period.
            v1 = Path(cg, "cpu")
            v1.mkdir()
            (v1 / "cpu.cfs_quota_us").write_text("100000\n")
            (v1 / "cpu.cfs_period_us").write_text("100000\n")
            self.assertEqual(self.run_cores({"CGROUP_ROOT": cg}), 1)

            (v1 / "cpu.cfs_quota_us").write_text("-1\n")
            self.assertEqual(self.run_cores({"CGROUP_ROOT": cg}), host)

    def test_makefile_adaptive_concurrency_defaults_and_overrides(self):
        cases = [
            ("2", ["-p 2 -parallel 1", "-p 2 -parallel 2 -tags e2e"]),
            ("4", ["-p 4 -parallel 1", "-p 4 -parallel 3 -tags e2e"]),
            ("8", ["-p 4 -parallel 2", "-p 4 -parallel 5 -tags e2e"]),
            ("10", ["-p 5 -parallel 2", "-p 5 -parallel 5 -tags e2e"]),
            ("16", ["-p 4 -parallel 4", "-p 4 -parallel 5 -tags e2e"]),
            ("32", ["-p 8 -parallel 4", "-p 8 -parallel 5 -tags e2e"]),
        ]
        for cores, expected_fragments in cases:
            with self.subTest(cores=cores):
                proc = subprocess.run(
                    ["make", "-n", f"CORES={cores}", "verify-unit", "verify-e2e"],
                    cwd=REPO_ROOT,
                    check=True,
                    capture_output=True,
                    text=True,
                )
                for frag in expected_fragments:
                    self.assertIn(frag, proc.stdout)

        # Explicit P override must be respected alongside adaptive UNIT_PARALLEL.
        override = subprocess.run(
            ["make", "-n", "CORES=8", "P=1", "verify-unit"],
            cwd=REPO_ROOT,
            check=True,
            capture_output=True,
            text=True,
        )
        self.assertIn("-p 1 -parallel 2", override.stdout)
