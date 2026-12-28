import subprocess
import tempfile
import unittest
from pathlib import Path

DEV_SYNC = Path(__file__).resolve().parents[1] / "dev-sync.sh"


def git(cwd, *args):
    return subprocess.run(
        ["git", "-c", "user.name=CI", "-c", "user.email=ci@example.org", *args],
        cwd=cwd,
        check=True,
        capture_output=True,
        text=True,
    )


def run_sync(cwd, *args, check=True):
    return subprocess.run(
        ["bash", str(DEV_SYNC), *args],
        cwd=cwd,
        check=check,
        capture_output=True,
        text=True,
    )


class DevSyncTest(unittest.TestCase):
    def _init_with_origin(self, root):
        origin = Path(root) / "origin.git"
        repo = Path(root) / "repo"
        origin.mkdir()
        repo.mkdir()
        git(origin, "init", "--bare", "-q", "-b", "main")
        git(repo, "init", "-q", "-b", "main")
        git(repo, "config", "user.name", "CI")
        git(repo, "config", "user.email", "ci@example.org")
        git(repo, "remote", "add", "origin", str(origin))
        (repo / "base.txt").write_text("base\n")
        git(repo, "add", "base.txt")
        git(repo, "commit", "-qm", "chore(repo): base")
        git(repo, "push", "-qu", "origin", "main")
        return repo, origin

    def test_bootstrap_list_rebase_graduate_drop_and_push_only_dev(self):
        with tempfile.TemporaryDirectory() as root:
            repo, origin = self._init_with_origin(root)

            git(repo, "checkout", "-qb", "feat/alpha", "origin/main")
            (repo / "alpha.txt").write_text("alpha-1\n")
            git(repo, "add", "alpha.txt")
            git(repo, "commit", "-qm", "feat(alpha): initial")

            git(repo, "checkout", "-qb", "feat/beta", "origin/main")
            (repo / "beta.txt").write_text("beta-1\n")
            git(repo, "add", "beta.txt")
            git(repo, "commit", "-qm", "feat(beta): initial")

            git(repo, "checkout", "-q", "main")
            res = run_sync(repo, "+feat/alpha", "+feat/beta")
            self.assertIn("2 topic(s)", res.stdout)
            self.assertEqual(git(repo, "branch", "--show-current").stdout.strip(), "main")

            listed = run_sync(repo, "--list").stdout.splitlines()
            self.assertEqual([line.split("\t")[0] for line in listed], ["feat/alpha", "feat/beta"])
            self.assertEqual(git(repo, "show", "dev:alpha.txt").stdout, "alpha-1\n")
            self.assertEqual(git(repo, "show", "dev:beta.txt").stdout, "beta-1\n")

            # Advance main and rebase feat/alpha onto it; zero-arg dev-sync --push pushes ONLY dev.
            (repo / "main2.txt").write_text("main-2\n")
            git(repo, "add", "main2.txt")
            git(repo, "commit", "-qm", "fix(main): advance")
            git(repo, "push", "-q", "origin", "main")

            git(repo, "checkout", "-q", "feat/alpha")
            git(repo, "rebase", "-q", "origin/main")
            (repo / "alpha.txt").write_text("alpha-2\n")
            git(repo, "add", "alpha.txt")
            git(repo, "commit", "-qm", "fix(alpha): update")
            git(repo, "checkout", "-q", "main")

            res2 = run_sync(repo, "--push")
            self.assertIn("2 topic(s)", res2.stdout)
            self.assertEqual(git(repo, "show", "dev:alpha.txt").stdout, "alpha-2\n")
            self.assertEqual(git(repo, "show", "dev:main2.txt").stdout, "main-2\n")
            remote_heads = git(origin, "for-each-ref", "--format=%(refname:short)", "refs/heads").stdout.splitlines()
            self.assertEqual(set(remote_heads), {"main", "dev"})

            # Squash-graduate feat/alpha into main; --list stdout stays pure (drop notice on stderr).
            (repo / "alpha.txt").write_text("alpha-2\n")
            git(repo, "add", "alpha.txt")
            git(repo, "commit", "-qm", "feat(alpha): graduate (#100)")
            git(repo, "push", "-q", "origin", "main")

            list_after = run_sync(repo, "--list")
            self.assertIn("drop feat/alpha (already in origin/main)", list_after.stderr)
            self.assertEqual([line.split("\t")[0] for line in list_after.stdout.splitlines()], ["feat/beta"])

            res3 = run_sync(repo)
            self.assertIn("drop feat/alpha (already in origin/main)", res3.stderr)
            self.assertIn("1 topic(s)", res3.stdout)

            # Dry-run with -feat/beta does not mutate dev or git config.
            dev_before = git(repo, "rev-parse", "dev").stdout.strip()
            dry = run_sync(repo, "--dry-run", "-feat/beta")
            self.assertIn("dry-run ok", dry.stdout)
            self.assertEqual(git(repo, "rev-parse", "dev").stdout.strip(), dev_before)
            rerere = subprocess.run(["git", "config", "--local", "rerere.enabled"], cwd=repo, capture_output=True)
            self.assertNotEqual(rerere.returncode, 0)

            run_sync(repo, "-feat/beta")
            self.assertEqual(git(repo, "rev-parse", "dev").stdout.strip(),
                             git(repo, "rev-parse", "origin/main").stdout.strip())

    def test_atomic_checked_out_dev_and_rejects_bad_flags(self):
        with tempfile.TemporaryDirectory() as root:
            repo, _ = self._init_with_origin(root)
            git(repo, "checkout", "-qb", "feat/one", "origin/main")
            (repo / "shared.txt").write_text("from-one\n")
            git(repo, "add", "shared.txt")
            git(repo, "commit", "-qm", "feat(one): write shared")

            git(repo, "checkout", "-qb", "feat/two", "origin/main")
            (repo / "shared.txt").write_text("from-two\n")
            git(repo, "add", "shared.txt")
            git(repo, "commit", "-qm", "feat(two): conflicting write")

            git(repo, "checkout", "-q", "main")
            run_sync(repo, "+feat/one")
            git(repo, "checkout", "-q", "dev")
            dev_before = git(repo, "rev-parse", "HEAD").stdout.strip()

            # Conflict while dev is checked out must leave dev HEAD intact.
            conflict = run_sync(repo, "+feat/two", check=False)
            self.assertNotEqual(conflict.returncode, 0)
            self.assertIn("conflict while merging 'feat/two'", conflict.stderr)
            self.assertEqual(git(repo, "rev-parse", "HEAD").stdout.strip(), dev_before)

            # Misspelled options and bare +/- fail with exit 2 instead of acting as removals.
            for bad in ("--dryrun", "-", "+"):
                with self.subTest(bad=bad):
                    r = run_sync(repo, bad, check=False)
                    self.assertEqual(r.returncode, 2)

            unknown = run_sync(repo, "+feat/does-not-exist", check=False)
            self.assertNotEqual(unknown.returncode, 0)
            self.assertIn("not found", unknown.stderr)


if __name__ == "__main__":
    unittest.main()
