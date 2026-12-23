#!/usr/bin/env python3
"""Upgrade the gitness deployments to the version just delivered.

For each project of ci/app/upgrades/<branch>.json (the branch the pipeline runs on,
CI_COMMIT_BRANCH), after the delivery of the images:
  * clones the infrastructure repository;
  * sets the tags of the images in its yaml file: gitness_api_image_tag, gitness_ui_image_tag,
    gitness_runner_image_tag and gitness_doc_image_tag (or the project's "api_key", "ui_key",
    "runner_key" and "doc_key", empty for an image which this project doesn't deploy).
    Only the images which exist with this version: the ones whose sources haven't changed
    aren't delivered, and keep the tag they have;
  * adds the Flyway migrations it doesn't have yet in the project's "migration_path", if it
    has one (a released migration is never overwritten: Flyway checksums it, unlike the
    before*.sql files);
  * commits and pushes.

Environment:
  VERSION           the delivered version (ci/app/compute-env.sh)
  CI_REGISTRY       the registry of the images (ci/app/compute-env.sh)
  CI_COMMIT_BRANCH  picks ci/app/upgrades/<branch>.json (main when unset)
  UPGRADE_CONFIG    overrides it: a config name under ci/app/upgrades or a .json path
  <cred>            each project's credentials ("user:token"), named by its "cred"
  DRY_RUN           when set, nothing is pushed (the change is shown instead)
  WORK_DIR          where the repositories are cloned (default: /root/gitness)

Project fields: git (with $$CREDS), cred, name (clone directory, unique), yaml_path, and
optionally migration_path, api_key, ui_key, runner_key, doc_key. For example:

  [
    {
      "git": "https://$$CREDS@gitlab.example.com/infra/playbook.git",
      "cred": "GIT_INFRA_CREDENTIALS",
      "name": "playbook",
      "yaml_path": "roles/gitness/defaults/main.yml",
      "migration_path": "roles/gitness/files/migrations"
    }
  ]
"""

import json
import os
import re
import shutil
import subprocess
import sys

VERSION = os.getenv("VERSION", "").strip()
REGISTRY = os.getenv("CI_REGISTRY", "").strip()
CONFIG = os.getenv("UPGRADE_CONFIG") or os.getenv("CI_COMMIT_BRANCH") or "main"
DRY_RUN = os.getenv("DRY_RUN", "").lower() not in ("", "0", "false", "no")
WORK_DIR = os.getenv("WORK_DIR", "/root/gitness")

APPS = ("api", "ui", "runner", "doc")
MIGRATIONS = "./gitness-db/migrations"
# The migrations, the .conf which goes with one of them, and what runs before them.
FLYWAY_FILE = re.compile(r"^([VR]\d*(_\d+)*__.+\.sql(\.conf)?|before(Migrate|EachMigrate|Validate)\.sql)$")


def fail(msg):
    print(f"upgrade-version: {msg}", file=sys.stderr)
    sys.exit(1)


def redact(text, secret):
    return text.replace(secret, "***") if secret else text


def run(args, cwd=None, secret=None, check=True):
    print("+ " + redact(" ".join(args), secret))
    # Python 3.6 on the runner: no capture_output / text.
    res = subprocess.run(args, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, universal_newlines=True)
    out = redact((res.stdout or "") + (res.stderr or ""), secret).strip()
    if out:
        print(out)
    if check and res.returncode != 0:
        fail(f"command failed ({res.returncode}): {redact(' '.join(args), secret)}")
    return res


def delivered(app):
    """Whether the image exists with this version. Any other error stops everything."""
    image = f"{REGISTRY}/gitness-{app}:{VERSION}"
    res = subprocess.run(["docker", "buildx", "imagetools", "inspect", image], stdout=subprocess.PIPE, stderr=subprocess.PIPE, universal_newlines=True)
    if res.returncode == 0:
        return True
    if "not found" in res.stderr.lower():
        print(f"{app}: no image {VERSION}, its tag doesn't change")
        return False
    return fail(f"{image}: {res.stderr.strip()}")


def set_keys(file_path, tags):
    """Sets the key: "value" lines of a yaml file, added at the end when they are missing."""
    with open(file_path, "r") as f:
        lines = f.read().splitlines()
    found = set()
    for i, line in enumerate(lines):
        for key, value in tags.items():
            if re.match(rf"^{re.escape(key)}\s*:", line):
                comment = re.search(r"\s+#.*$", line)
                lines[i] = f'{key}: "{value}"{comment.group(0) if comment else ""}'
                found.add(key)
    lines += [f'{key}: "{value}"' for key, value in tags.items() if key not in found]
    with open(file_path, "w") as f:
        f.write("\n".join(lines) + "\n")


def add_missing_migrations(dest_dir):
    added = []
    os.makedirs(dest_dir, exist_ok=True)
    for name in sorted(os.listdir(MIGRATIONS)):
        dest = os.path.join(dest_dir, name)
        if FLYWAY_FILE.match(name) and (name.startswith("before") or not os.path.exists(dest)):
            shutil.copy2(os.path.join(MIGRATIONS, name), dest)
            added.append(name)
    return added


def upgrade(project, apps):
    name = project["name"]
    cred = os.getenv(project.get("cred", ""), "")
    if "$$CREDS" in project["git"] and not cred:
        fail(f"{name}: the {project.get('cred')} variable is not set")
    url = project["git"].replace("$$CREDS", cred)
    repo_dir = os.path.join(WORK_DIR, name)

    print(f"== {name} -> {VERSION}")
    shutil.rmtree(repo_dir, ignore_errors=True)
    os.makedirs(WORK_DIR, exist_ok=True)
    run(["git", "clone", "--depth", "1", url, repo_dir], secret=cred)

    keys = [project.get(f"{app}_key", f"gitness_{app}_image_tag") for app in apps]
    tags = {key: VERSION for key in keys if key}
    set_keys(os.path.join(repo_dir, project["yaml_path"]), tags)
    if project.get("migration_path"):
        added = add_missing_migrations(os.path.join(repo_dir, project["migration_path"]))
        if added:
            print(f"{name}: new migrations {', '.join(added)}")

    run(["git", "add", "-A"], cwd=repo_dir)
    if run(["git", "diff", "--cached", "--quiet"], cwd=repo_dir, check=False).returncode == 0:
        print(f"{name}: already up to date")
        return
    run(["git", "-c", "user.name=gitness-ci", "-c", "user.email=gitness-ci@noreply.cwcloud.tech", "-c", "commit.gpgsign=false",
         "commit", "-m", f"Update gitness {VERSION}"], cwd=repo_dir)
    if DRY_RUN:
        run(["git", "show", "--stat", "HEAD"], cwd=repo_dir)
        print(f"{name}: DRY_RUN, not pushed")
        return
    run(["git", "push", url, "HEAD"], cwd=repo_dir, secret=cred)


def main():
    if not re.match(r"^\d+(\.\d+)*$", VERSION):
        fail(f"VERSION must be a version number, got {VERSION!r}")
    path = CONFIG if CONFIG.endswith(".json") else f"./ci/app/upgrades/{CONFIG}.json"
    if not os.path.isfile(path):
        print(f"upgrade-version: no {path}, nothing to upgrade for this branch")
        return
    with open(path, "r") as f:
        projects = json.load(f)
    if not projects:
        print(f"upgrade-version: no project in {path}, nothing to upgrade")
        return
    names = [p["name"] for p in projects]
    if len(names) != len(set(names)):
        fail("each project needs a unique name (it is its clone directory)")
    apps = [app for app in APPS if delivered(app)]
    if not apps:
        print(f"upgrade-version: no image has been delivered with the version {VERSION}")
        return
    for project in projects:
        upgrade(project, apps)


if __name__ == "__main__":
    main()
