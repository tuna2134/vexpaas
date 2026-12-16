#!/usr/bin/env bash
set -euo pipefail

# Launches a local 3-node VexPaaS cluster (1 Master + 2 Worker nodes)
# communicating over gRPC with VXLAN overlay networking, containerd, CoreDNS, Caddy,
# bbolt persistence, and OWASP authentication (bootstrapped via ADMIN_BOOTSTRAP_PASSWORD).

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
DATA_DIR="${ROOT_DIR}/data/dev-cluster"
TOKEN="vxp_dev_cluster_token_2026"
export ADMIN_BOOTSTRAP_PASSWORD="${ADMIN_BOOTSTRAP_PASSWORD:-vexpaas-admin-2026-secure!}"

SIM_FLAG="--simulate"
if [[ "${REAL_MODE:-0}" == "1" ]]; then
  SIM_FLAG=""
fi

mkdir -p "${DATA_DIR}"

cleanup() {
  echo ""
  echo "[dev-cluster] shutting down cluster processes..."
  kill ${PID_W2:-} ${PID_W1:-} ${PID_MASTER:-} 2>/dev/null || true
}
trap cleanup EXIT INT TERM

echo "[dev-cluster] starting vexpaas-master (HTTP :8080, gRPC :9090, CoreDNS :1053, bbolt vexpaas.db)..."
"${ROOT_DIR}/bin/vexpaas-master" \
  --http :8080 \
  --grpc :9090 \
  --advertise-grpc 127.0.0.1:9090 \
  --underlay-ip 192.168.50.10 \
  --data-dir "${DATA_DIR}/master" \
  --token "${TOKEN}" &
PID_MASTER=$!

sleep 1

echo "[dev-cluster] starting worker-tokyo-01 (gRPC :9091, underlay 192.168.50.11)..."
"${ROOT_DIR}/bin/vexpaas-worker" \
  --node-id worker-tokyo-01 \
  --hostname tokyo-01 \
  --master 127.0.0.1:9090 \
  --token "${TOKEN}" \
  --grpc :9091 \
  --advertise-grpc 127.0.0.1:9091 \
  --underlay-ip 192.168.50.11 \
  --labels region=tokyo,tier=compute \
  ${SIM_FLAG} &
PID_W1=$!

echo "[dev-cluster] starting worker-osaka-02 (gRPC :9092, underlay 192.168.50.12)..."
"${ROOT_DIR}/bin/vexpaas-worker" \
  --node-id worker-osaka-02 \
  --hostname osaka-02 \
  --master 127.0.0.1:9090 \
  --token "${TOKEN}" \
  --grpc :9092 \
  --advertise-grpc 127.0.0.1:9092 \
  --underlay-ip 192.168.50.12 \
  --labels region=osaka,tier=compute \
  ${SIM_FLAG} &
PID_W2=$!

echo ""
echo "=================================================================="
echo "  VexPaaS 3-Node Cluster Running!"
echo "  Dashboard UI  : http://127.0.0.1:8080"
echo "  Admin Login   : admin / ${ADMIN_BOOTSTRAP_PASSWORD}"
echo "  Master gRPC   : 127.0.0.1:9090"
echo "  CoreDNS UDP   : 127.0.0.1:1053"
echo "  Join Token    : ${TOKEN}"
echo "=================================================================="
wait
