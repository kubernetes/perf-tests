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

Each run creates a fresh etcd cluster and initializes its data.
The kind cluster and client image are reused.

To repeat a custom workload, export the same `CL2_ETCD_*` values before the loop.
Values set only for an earlier command do not carry over.
Without overrides, the loop uses the defaults in `config.yaml`.
Run it from `clusterloader2/testing/etcd` after loading the client image:

```sh
batch=$(date +%Y%m%d-%H%M%S)
for run in 1 2 3; do
  make test STORAGE_CLASS=standard REPORT_DIR="./report/${batch}-${run}" || break
done
```

Each run saves reports in a separate directory.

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
