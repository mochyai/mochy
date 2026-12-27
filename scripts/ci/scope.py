"""Select checks from the complete Git diff, including both sides of renames."""

import json
import os
import subprocess
import sys

WEB_WORKFLOWS = {".github/workflows/web.yml", ".github/workflows/frontend.yml"}
WEB_FIXTURES = {
    "internal/agent/domain/testdata/run-overrides.json",
    "internal/run/httpapi/testdata/web-messages.json",
    "internal/files/domain/testdata/chat-image-types.json",
    "internal/resourceuri/testdata/cases.json",
    "internal/activity/httpapi/testdata/web-list.json",
    "internal/model/httpapi/testdata/web-provider.json",
}
CATALOG = {"internal/model/domain/preset/models.json", ".github/workflows/model-catalog.yml"}


LIVING_BACKEND_DOCS = {
    "AGENTS.md",
    "docs/principles.md",
    "docs/decisions.md",
}


def living_doc(path):
    # Evergreen backend living docs checked by TestActiveDocsRefsExist when the
    # full backend suite is skipped (docs/verification.md already triggers backend).
    if path in LIVING_BACKEND_DOCS:
        return True
    parent, _, name = path.rpartition("/")
    return parent == "docs/knowledge" and name.endswith(".md")


def prose(path):
    # The verification guide is checked by TestVerificationDocTestsExist.
    # Markdown elsewhere can be an embedded prompt or a protocol fixture.
    if path in {
        "README.md",
        "README.zh-CN.md",
        "CONTRIBUTING.md",
        "CONTRIBUTING.zh-CN.md",
        "SECURITY.md",
        "SECURITY.zh-CN.md",
        "AGENTS.md",
        "CLAUDE.md",
    }:
        return True
    parent, _, name = path.rpartition("/")
    return (parent in {"docs", "docs/architecture", "docs/knowledge"}
            and name.endswith(".md") and path != "docs/verification.md")


def scope(paths):
    regular = set(paths) - CATALOG
    web = {p for p in regular if p.startswith("web/") or p in WEB_WORKFLOWS}
    return {
        "backend": bool(regular - web),
        "web": bool(web or regular & WEB_FIXTURES),
        "live": bool(regular),
        "catalog": bool(CATALOG.intersection(paths)),
    }


def automatic(paths, deferred=False):
    docs = {p for p in paths if prose(p)}
    result = scope(set(paths) - docs)
    # Each suite checks its own commits. Cover the same ranges here when
    # a suite is deferred or root docs accompany only web/catalog changes.
    result["docrefs"] = (not result["backend"]) and any(living_doc(p) for p in docs)
    result["root_commits"] = deferred if result["backend"] else bool(docs)
    result["web_commits"] = deferred and result["web"]
    result["defer"] = deferred
    return result


def defer(event, user_id, paths):
    pr = event.get("pull_request") or {}
    head = pr.get("head") or {}
    repo_id = (event.get("repository") or {}).get("id")
    author = pr.get("user") or {}
    sender = event.get("sender") or {}
    return (
        event.get("action") in ("opened", "reopened", "synchronize")
        and (pr.get("base") or {}).get("ref") == "main"
        and bool(repo_id) and (head.get("repo") or {}).get("id") == repo_id
        and author.get("type") == sender.get("type") == "User"
        and isinstance(author.get("id"), int) and author["id"] > 0
        and author["id"] == sender.get("id")
        and str(author["id"]) == user_id
        and not any(p.startswith((".github/", "scripts/ci/")) for p in paths)
    )


def manual(target, release):
    if target == "all":
        return dict(backend=True, web=True, live=True, catalog=True)
    # main receives one squash commit per PR. Recheck its whole scope before
    # republishing the requested image, even if its original run failed.
    result = scope(changes("HEAD^..HEAD") if release else set())
    result[target] = True
    result["live"] = release
    return result


def changes(revisions, *, history=False):
    # A revert restores the files but still releases a new revision. Select and
    # supersede the same components at every step along main's first parents.
    cmd = ["log", "--first-parent", "--diff-merges=first-parent", "--format="] if history else ["diff"]
    names = subprocess.check_output(["git", *cmd, "--no-renames", "--name-only", "-z", revisions])
    return set(os.fsdecode(names).split("\0")) - {""}


if __name__ == "__main__":
    if sys.argv[1:] == ["--newer"]:
        # Under the publish lock, check which images a newer push supersedes.
        subprocess.run(["git", "merge-base", "--is-ancestor", "HEAD", "FETCH_HEAD"], check=True)
        result = automatic(changes("HEAD..FETCH_HEAD", history=True))
    else:
        with open(os.environ["GITHUB_EVENT_PATH"]) as f:
            event = json.load(f)
        if os.getenv("TARGET") == "all":
            result = dict(backend=True, web=True, live=True, catalog=True)
        elif os.environ["GITHUB_EVENT_NAME"] == "pull_request":
            pr = event["pull_request"]
            paths = changes(pr["base"]["sha"] + "..." + pr["head"]["sha"])
            result = automatic(paths, defer(event, os.getenv("CI_MAIN_ONLY_USER_ID"), paths))
        elif os.environ["GITHUB_EVENT_NAME"] == "workflow_dispatch":
            release = os.environ["GITHUB_REF"] == "refs/heads/main" and os.environ["FLAKE"] != "true"
            result = manual(os.environ["TARGET"], release)
        else:
            before = event["before"]
            if subprocess.run(["git", "cat-file", "-e", before + "^{commit}"]).returncode:
                # Branch creation or a force push whose old tip is unreachable.
                result = dict(backend=True, web=True, live=True, catalog=True)
            else:
                result = automatic(changes(before + "..HEAD", history=not event.get("forced")))
    for key, value in result.items():
        print(f"{key}={str(value).lower()}")
