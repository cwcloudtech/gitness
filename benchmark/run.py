#!/usr/bin/env python3
"""Compares GitLab CE and gitness on the same data: see README.md.

Fills a new GitLab, measures it, stops it, then gitness takes over its database and its files
and is measured in the same way. Everything runs in containers named bench-*."""
import json, os, statistics, subprocess, sys, time, urllib.parse

HERE = os.path.dirname(os.path.abspath(__file__))
GITLAB = os.environ.get("BENCH_GITLAB", "gitlab/gitlab-ce:19.7.0-ce.0")
API = os.environ.get("BENCH_API", "gitness-api:bench")
UI = os.environ.get("BENCH_UI", "gitness-ui:bench")
RUNNER = os.environ.get("BENCH_RUNNER", "gitlab/gitlab-runner:alpine-v18.6.0")
REPO = os.environ.get("BENCH_REPO", "https://github.com/gin-gonic/gin.git")
WORK = os.environ.get("BENCH_WORK", os.path.join(HERE, "work"))
SERVER, CLIENT = os.environ.get("BENCH_SERVER_CPUS", "0-3"), os.environ.get("BENCH_CLIENT_CPUS", "4-7")
PROJECTS, ISSUES, MERGE_REQUESTS, LOG_LINES = 50, 500, 30, 20000
ROUNDS = 3
URL = "http://forge"  # the same address for both: neither the runner nor the clones change
TOKEN = "glpat-benchmark-0123456789"  # of throwaway containers


def sh(*args, input=None, check=True):
    r = subprocess.run(args, input=input, capture_output=True, text=True)
    if check and r.returncode:
        sys.exit(f"{' '.join(args)[:300]}\n{r.stdout[-2000:]}{r.stderr[-2000:]}")
    return r.stdout.strip()


def docker(*args, **k):
    return sh("docker", *args, **k)


def client(*args, **k):
    return docker("exec", "-i", "bench-client", *args, **k)


def log(*args):
    print(time.strftime("%H:%M:%S"), *args, flush=True)


def call(method, path, body=None):
    out = client("curl", "-sS", "-g", "-X", method, "-H", f"Private-Token: {TOKEN}", "-H", "Content-Type: application/json", "-w", "\n%{http_code}",
                 f"{URL}/api/v4{path}", *(["-d", "@-"] if body is not None else []), input=json.dumps(body) if body is not None else None)
    text, _, code = out.rpartition("\n")
    if not code.startswith("2"):
        sys.exit(f"{method} {path}: {code} {text[:500]}")
    return json.loads(text) if text else None


def ready(path, limit=900):
    """Seconds until the address answers 200."""
    start = time.time()
    while time.time() - start < limit:
        if client("curl", "-s", "-m", "5", "-o", "/dev/null", "-w", "%{http_code}", URL + path, check=False) == "200":
            return round(time.time() - start, 1)
        time.sleep(0.1)
    sys.exit(f"{path} doesn't answer")


def memory(names):
    """MiB of the containers, without the page cache, as docker stats tells it."""
    total = 0
    for value in docker("stats", "--no-stream", "--format", "{{.MemUsage}}", *names).splitlines():
        value = value.split("/")[0].strip()
        for unit, factor in (("GiB", 1024), ("MiB", 1), ("KiB", 1 / 1024)):
            if value.endswith(unit):
                total += float(value[: -len(unit)]) * factor
    return round(total)


def clean():
    docker("rm", "-f", *[f"bench-{x}" for x in ("gitlab", "db", "api", "ui", "runner", "client")], check=False)
    docker("volume", "rm", "-f", *[f"bench-{x}" for x in ("config", "logs", "data", "db", "runner")], check=False)
    docker("network", "rm", "bench", check=False)


def prepare():
    os.makedirs(WORK, exist_ok=True)
    arch = docker("version", "--format", "{{.Server.Arch}}")
    subprocess.run(["go", "build", "-o", os.path.join(WORK, "load"), "."], cwd=os.path.join(HERE, "load"), check=True, env={**os.environ, "GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0"})
    if not os.path.isdir(os.path.join(WORK, "repo.git")):
        sh("git", "clone", "-q", "--bare", REPO, os.path.join(WORK, "repo.git"))
    docker("network", "create", "bench")
    docker("run", "-d", "--name", "bench-client", "--network", "bench", "--cpuset-cpus", CLIENT, "-v", f"{WORK}:/work", "--entrypoint", "sleep", RUNNER, "infinity")
    client("git", "config", "--global", "user.email", "bench@example.com")
    client("git", "config", "--global", "user.name", "bench")
    client("git", "config", "--global", "--add", "safe.directory", "*")


def start_gitlab():
    log("GitLab starts, with an empty database")
    docker("run", "-d", "--name", "bench-gitlab", "--network", "bench", "--network-alias", "forge", "--cpuset-cpus", SERVER, "--shm-size", "256m",
           "-e", f"GITLAB_OMNIBUS_CONFIG=external_url '{URL}'", "-v", "bench-config:/etc/gitlab", "-v", "bench-logs:/var/log/gitlab", "-v", "bench-data:/var/opt/gitlab", GITLAB)
    first = ready("/users/sign_in")
    # it answers before the end of its configuration, which restarts its web server
    while "gitlab Reconfigured!" not in sh("sh", "-c", "docker logs bench-gitlab 2>&1"):
        time.sleep(2)
    time.sleep(20)
    ready("/users/sign_in")
    log("first start:", first, "s")


CI = f"""stages: [build, test]
build:
  stage: build
  script:
    - for i in $(seq 1 {LOG_LINES}); do echo "line $i of the log of the job"; done
test:
  stage: test
  parallel: 3
  script: ["echo ok"]
"""


def fill():
    log("filling")
    docker("exec", "-i", "bench-gitlab", "gitlab-rails", "runner", "-", input=f"""
u = User.find_by_username('root')
t = u.personal_access_tokens.build(name: 'bench', scopes: %w[api write_repository], expires_at: 300.days.from_now)
t.set_token('{TOKEN}'); t.save!
""")
    call("PUT", "/application/settings", {"issues_create_limit": 0, "notes_create_limit": 0, "raw_blob_request_limit": 0, "projects_api_rate_limit_unauthenticated": 0, "auto_devops_enabled": False})
    group = call("POST", "/groups", {"name": "bench", "path": "bench", "visibility": "public"})
    for i in range(PROJECTS):
        call("POST", "/projects", {"name": f"project-{i:03}", "namespace_id": group["id"], "description": "A project", "initialize_with_readme": True})
    call("POST", "/projects", {"name": "main", "namespace_id": group["id"], "visibility": "public"})
    p = "/projects/bench%2Fmain"
    remote = f"http://root:{TOKEN}@forge/bench/main.git"
    client("sh", "-ec", f"""cd /tmp; rm -rf fill; git clone -q /work/repo.git fill; cd fill; B=$(git rev-parse --abbrev-ref HEAD); git checkout -q -B main
for f in .github .goreleaser.yaml; do git rm -rq $f 2>/dev/null || true; done; git commit -qm 'Without the files of GitHub'
git push -q {remote} main
for i in $(seq 1 {MERGE_REQUESTS}); do git checkout -q -B change-$i main; echo "change $i" >> README.md; git commit -qam "Change $i"; done
git push -q {remote} $(for i in $(seq 1 {MERGE_REQUESTS}); do echo change-$i; done)""")
    labels = [f"label-{i}" for i in range(10)]
    for i, name in enumerate(labels):
        call("POST", f"{p}/labels", {"name": name, "color": f"#{i * 111111:06d}"})
    for i in range(ISSUES):
        call("POST", f"{p}/issues", {"title": f"Issue {i}", "description": "Something **doesn't work** as it should.\n" * 5, "labels": ",".join(labels[i % 10:i % 10 + 2])})
    for i in range(1, MERGE_REQUESTS + 1):
        call("POST", f"{p}/merge_requests", {"title": f"Change {i}", "source_branch": f"change-{i}", "target_branch": "main"})
    token = call("POST", "/user/runners", {"runner_type": "instance_type", "run_untagged": True})["token"]
    docker("run", "-d", "--name", "bench-runner", "--network", "bench", "--cpuset-cpus", CLIENT, "-v", "bench-runner:/etc/gitlab-runner", "--entrypoint", "sh", RUNNER, "-c",
           f"[ -s /etc/gitlab-runner/config.toml ] || gitlab-runner register --non-interactive --url {URL} --token {token} --executor shell; exec gitlab-runner run --user gitlab-runner --working-directory /home/gitlab-runner")
    call("POST", f"{p}/repository/files/{urllib.parse.quote('.gitlab-ci.yml', safe='')}", {"branch": "main", "content": CI, "commit_message": "CI"})


def pipeline():
    """The runner, which nobody touches, runs a new pipeline: seconds until its end."""
    p = "/projects/bench%2Fmain"
    start = time.time()
    one = call("POST", f"{p}/pipeline", {"ref": "main"})
    while time.time() - start < 300:
        x = call("GET", f"{p}/pipelines/{one['id']}")
        if x["status"] in ("success", "failed", "canceled"):
            jobs = call("GET", f"{p}/pipelines/{one['id']}/jobs")
            return {"status": x["status"], "seconds": round(time.time() - start, 1), "job": next(j["id"] for j in jobs if j["name"] == "build")}
        time.sleep(1)
    sys.exit("the pipeline doesn't end")


def cases(job):
    p = "/api/v4/projects/bench%2Fmain"
    return {
        "projects": "/api/v4/projects?per_page=20",
        "project": p,
        "issues": f"{p}/issues?state=opened&per_page=20",
        "merge_requests": f"{p}/merge_requests?state=opened&per_page=20",
        "tree": f"{p}/repository/tree?per_page=100",
        "commits": f"{p}/repository/commits?per_page=20",
        "diff": f"{p}/merge_requests/1/diffs",
        "pipelines": f"{p}/pipelines?per_page=20",
        "trace": f"{p}/jobs/{job}/trace",
    }


def measure(names, job):
    """The median of the rounds: one client for the latency, ten for the requests per second."""
    out = {}
    paths = cases(job)
    for path in paths.values():  # the caches are warm in both
        client("/work/load", URL + path, TOKEN, "4", "2")
    rounds = {name: {"1": [], "10": []} for name in paths}
    for _ in range(ROUNDS):
        for name, path in paths.items():
            for clients in ("1", "10"):
                rounds[name][clients].append(json.loads(client("/work/load", URL + path, TOKEN, clients, "4")))
    for name, r in rounds.items():
        out[name] = {"p50": round(statistics.median(x["p50"] for x in r["1"]), 1), "p95": round(statistics.median(x["p95"] for x in r["1"]), 1),
                     "rps": round(statistics.median(x["rps"] for x in r["10"]), 1), "errors": sum(x["errors"] for c in r.values() for x in c), "bytes": r["1"][0]["bytes"]}
        log(name, out[name])
    return out


def git():
    """Seconds of a complete clone, of ten at the same time, and of the push of a commit."""
    remote = f"http://root:{TOKEN}@forge/bench/main.git"
    def timed(script):
        start = time.time()
        client("sh", "-ec", script)
        return time.time() - start
    clone, many, push = [], [], []
    for _ in range(5):
        client("rm", "-rf", "/tmp/c")
        clone.append(timed(f"git clone -q --bare {remote} /tmp/c"))
    for _ in range(ROUNDS):
        client("sh", "-c", "rm -rf /tmp/m; mkdir /tmp/m")
        many.append(timed(f"for i in 1 2 3 4 5 6 7 8 9 10; do git clone -q --bare {remote} /tmp/m/$i & done; wait"))
    client("sh", "-ec", f"rm -rf /tmp/p; git clone -q {remote} /tmp/p; cd /tmp/p; git checkout -q -B bench-push")
    for i in range(6):
        client("sh", "-ec", f"cd /tmp/p; echo {i} > pushed; git add pushed; git commit -qm 'Push [skip ci]'")
        push.append(timed("cd /tmp/p; git push -q origin bench-push"))
    out = {"clone": round(statistics.median(clone), 2), "ten_clones": round(statistics.median(many), 2), "push": round(statistics.median(push[1:]), 2)}
    call("DELETE", "/projects/bench%2Fmain/repository/branches/bench-push")
    log("git", out)
    return out


def scenario(names, restart, ready_path):
    log("restart")
    docker("stop", "-t", "120", *reversed(names))
    out = {"start": restart()}
    log("ready in", out["start"], "s; waiting for the memory at rest")
    time.sleep(180)
    out["idle_mib"] = {n: memory([n]) for n in names}
    log("at rest", out["idle_mib"])
    out["pipeline"] = pipeline()
    log("pipeline", out["pipeline"])
    out["requests"] = measure(names, out["pipeline"]["job"])
    out["git"] = git()
    out["loaded_mib"] = {n: memory([n]) for n in names}
    log("after the load", out["loaded_mib"])
    return out


def gitlab():
    def restart():
        docker("start", "bench-gitlab")
        return ready("/users/sign_in")
    out = scenario(["bench-gitlab"], restart, "")
    out["version"] = GITLAB
    out["processes"] = docker("exec", "bench-gitlab", "sh", "-c", "ls -d /proc/[0-9]* | wc -l")
    out["puma"] = docker("exec", "bench-gitlab", "sh", "-c", "cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\\0' ' ' | grep -o 'puma: cluster worker [0-9]*' | sort -u | wc -l")
    return out


def take_over():
    log("gitness takes over")
    secrets = json.loads(docker("exec", "bench-gitlab", "cat", "/etc/gitlab/gitlab-secrets.json"))["gitlab_rails"]
    key = secrets["db_key_base"]
    key = key[-1] if isinstance(key, list) else key
    docker("exec", "bench-gitlab", "gitlab-ctl", "stop", check=False)
    docker("exec", "bench-gitlab", "gitlab-ctl", "start", "postgresql")
    time.sleep(5)
    docker("run", "-d", "--name", "bench-db", "--network", "bench", "--cpuset-cpus", SERVER, "-e", "POSTGRES_USER=gitness", "-e", "POSTGRES_PASSWORD=gitness", "-v", "bench-db:/var/lib/postgresql/data",
           "postgres:17-alpine", "postgres", "-c", "max_locks_per_transaction=512")
    time.sleep(8)
    sh("bash", "-c", "set -o pipefail; docker exec -u gitlab-psql bench-gitlab /opt/gitlab/embedded/bin/pg_dump -h /var/opt/gitlab/postgresql -Fc gitlabhq_production | docker exec -i bench-db pg_restore -U gitness -d gitness --no-owner --no-acl --exit-on-error")
    docker("exec", "bench-db", "vacuumdb", "-U", "gitness", "-q", "--analyze-only", "gitness")
    docker("stop", "-t", "120", "bench-gitlab")
    docker("run", "--rm", "--network", "bench", "-v", f"{HERE}/../gitness-db/migrations:/flyway/sql:ro", "flyway/flyway:10-alpine", "-url=jdbc:postgresql://bench-db:5432/gitness", "-user=gitness",
           "-password=gitness", "-baselineOnMigrate=true", "-baselineVersion=1", "migrate")
    env = {"POSTGRES_HOST": "bench-db", "POSTGRES_USER": "gitness", "POSTGRES_PASSWORD": "gitness", "POSTGRES_DB": "gitness", "GITNESS_EXTERNAL_URL": URL, "GITNESS_DB_KEY_BASE": key,
           "GITNESS_OTP_KEY_BASE": secrets["otp_key_base"], "GITNESS_GEO_ENRICH_ENABLED": "false"}
    # "api" is the name that the interface looks for
    docker("run", "-d", "--name", "bench-api", "--network", "bench", "--network-alias", "api", "--cpuset-cpus", SERVER, "-v", "bench-data:/var/opt/gitlab", *[x for k, v in env.items() for x in ("-e", f"{k}={v}")], API)
    docker("run", "-d", "--name", "bench-ui", "--network", "bench", "--network-alias", "forge", "--cpuset-cpus", SERVER, UI)
    log("ready in", ready("/v1/config"), "s")


def gitness():
    def restart():
        # like GitLab, which has its database inside: the three containers
        start = time.time()
        docker("start", "bench-db", "bench-api", "bench-ui")
        ready("/v1/config")
        return round(time.time() - start, 1)
    out = scenario(["bench-db", "bench-api", "bench-ui"], restart, "")
    out["version"] = open(os.path.join(HERE, "..", "VERSION")).read().strip()
    return out


def images():
    size = lambda *names: sum(int(docker("image", "inspect", "-f", "{{.Size}}", n)) for n in names)
    return {"gitlab_mb": round(size(GITLAB) / 1e6), "api_mb": round(size(API) / 1e6), "ui_mb": round(size(UI) / 1e6), "postgres_mb": round(size("postgres:17-alpine") / 1e6)}


STEPS = {"clean": clean, "prepare": prepare, "start": start_gitlab, "fill": fill, "gitlab": gitlab, "take-over": take_over, "gitness": gitness, "images": images}

if __name__ == "__main__":
    for step in sys.argv[1:] or [*STEPS, "clean"]:
        result = STEPS[step]()
        if result:
            with open(os.path.join(WORK, f"{step}.json"), "w") as f:
                json.dump(result, f, indent=2)
