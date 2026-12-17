# Etcd write throughput benchmark

This scenario deploys etcd with etcd-operator and runs `request-benchmark etcd-put` clients.
ClusterLoader2 collects throughput, latency, storage, and resource measurements through Prometheus.

## Run locally with Kind

Install Docker, kind, kubectl, make, and the Go version required by [clusterloader2/go.mod](../../go.mod).
Start Docker before creating the cluster.
On macOS with Colima, run:

```sh
colima start --cpu 8 --memory 16
```

If the default kind cluster already exists, skip `make cluster`.
Run these commands from the `perf-tests` repository root:

```sh
cd clusterloader2/testing/etcd
make cluster
make test-local STORAGE_CLASS=standard
```

`make cluster` creates the default `kind` cluster with one control-plane node and three workers.
The Makefile uses `~/.kube/config` for ClusterLoader2.
`make test-local` builds the benchmark client image, loads it into kind, and runs the scenario with Prometheus enabled.
`STORAGE_CLASS=standard` selects kind's storage class instead of the Makefile's `ssd` default.
The kind nodes share the Docker host, so this run does not isolate clients and servers on separate machines.

## Repeat the same workload

Run again with a fresh etcd cluster and a separate report directory:

```sh
make test STORAGE_CLASS=standard REPORT_DIR=./report/run-2
```

## Compare etcd 3.5 and 3.6

From `clusterloader2/testing/etcd`, run `make cluster` if you need a Kind cluster.
Run `make load-image` once to load the benchmark client.
Use the same workload configuration for both image tags.
To repeat the 4,000 writes/s workload, export these settings before both runs.

```sh
export CL2_ETCD_WRITER_REPLICAS=40 CL2_ETCD_INIT_QPS=0
```

```sh
CL2_ETCD_VERSION=v3.5.37 make test STORAGE_CLASS=standard REPORT_DIR=./report/etcd-v3.5.37
CL2_ETCD_VERSION=v3.6.18 make test STORAGE_CLASS=standard REPORT_DIR=./report/etcd-v3.6.18
```

For a repeat, use a new subdirectory such as `REPORT_DIR=./report/etcd-v3.5.37/run-2`.

## Compare upstream main and local changes

Build an image from the root of the etcd checkout that contains your changes.
Run the build on the host that runs Kind.
The build includes uncommitted changes.

```sh
tag=bench-local
GOOS=linux make build
docker build -t "registry.k8s.io/etcd:$tag" -f - ./bin <<'EOF'
FROM registry.k8s.io/etcd:3.7.2-0
COPY etcd etcdctl etcdutl /usr/local/bin/
EOF
kind load docker-image "registry.k8s.io/etcd:$tag"
```

The release image supplies the filesystem. The image runs the binaries from your checkout.

To build upstream `main`, create a separate checkout from the root of your etcd repository.

```sh
git fetch https://github.com/etcd-io/etcd.git main
main_dir=$(mktemp -d)
git worktree add --detach "$main_dir" FETCH_HEAD
cd "$main_dir"
```

Repeat the image build in that checkout with `tag=bench-main`.
From `clusterloader2/testing/etcd`, compare the images with the same workload configuration.

```sh
CL2_ETCD_VERSION=bench-main make test STORAGE_CLASS=standard REPORT_DIR=./report/etcd-main
CL2_ETCD_VERSION=bench-local make test STORAGE_CLASS=standard REPORT_DIR=./report/etcd-local
```

## Change the workload

The defaults in [config.yaml](config.yaml) use one etcd member, 150,000 keys, and ten writers at 100 QPS each.
The measurement period lasts 15 minutes after initialization.
For a one-minute smoke test, pass `CL2_ETCD_*` environment variables to override the scenario:

```sh
CL2_ETCD_KEY_COUNT=10000 \
CL2_ETCD_WRITER_REPLICAS=1 \
CL2_ETCD_BENCHMARK_DURATION=1m \
make test-local STORAGE_CLASS=standard
```

For compaction measurements, use a longer duration than the default 90-second compaction interval.
After loading the client image, use `make test STORAGE_CLASS=standard` to run without rebuilding it.

## Results and clean up

ClusterLoader2 writes measurement reports to `report/` in this directory.
The [measurement definitions](modules/measurements.yaml) contain the Prometheus queries.

TBD: Document local [PerfDash](../../../perfdash/README.md) comparisons across repeated runs of the same workload.

After a successful run, ClusterLoader2 deletes the test namespace, including the benchmark etcd cluster, writer pods, and PVCs.
The kind cluster, Prometheus, and etcd-operator remain for the next run.
Failed or interrupted cleanup can leave test resources behind.

Copy any reports that you want to keep before cleanup.
Run this command from `clusterloader2/testing/etcd`:

```sh
make clean
```

This removes `report/` contents and deletes the default `kind` cluster.
