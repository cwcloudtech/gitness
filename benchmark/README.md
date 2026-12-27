# Benchmark

Compares GitLab CE and gitness on the same data, on one machine with Docker (8 CPUs and 8 GB at least), Go and Python 3. The results are in [the documentation](https://www.gitness.tech/docs/benchmark).

```shell
docker build --target api -t gitness-api:bench ..
docker build --target ui -t gitness-ui:bench ..
python3 run.py          # everything, or the steps one by one: clean prepare start fill gitlab take-over gitness images
```

1. A new GitLab is filled through its API: 51 projects, one of which has the repository of [gin](https://github.com/gin-gonic/gin), 500 issues, 30 merge requests, a runner and a job with a log of 20,000 lines.
2. It's restarted, left alone for three minutes, then measured.
3. It's stopped. gitness takes over its database, its directories and its address, and is measured in the same way. Nobody touches the runner.

The servers have the CPUs 0 to 3, the client and the runner 4 to 7 (`BENCH_SERVER_CPUS`, `BENCH_CLIENT_CPUS`). The images and the repository can be changed too: see the beginning of `run.py`. The containers, the volumes and the network are named `bench*`, and `clean` removes them. The results are written in `work/*.json`, and `../gitness-doc/src/data/benchmark.json` holds those of the chart.
