# VexPaaS — Self-Hosted VXLAN & containerd Multi-Node PaaS

**VexPaaS** は、**Go言語**・**gRPC**・**VXLAN**・**containerd**・**Next.js (`output: 'export'`) + Chakra UI** で構築された、EasyPanel / Heroku / Railway ライクな Self-hosted 型マルチノード PaaS です。

コンテナイメージからの直接デプロイと、Git リポジトリ / インライン Dockerfile からのビルド＆デプロイの両方をサポートします。

---

## アーキテクチャ

```text
                    +-------------------------------------------------------+
                    |                  Master Node (:8080 / :9090)          |
                    |  - Next.js (output: 'export') + Chakra UI (go:embed)  |
                    |  - REST API (/api/v1/*) & SSE Live Logs               |
                    |  - Overlay Reverse Proxy (/proxy/<service>/)          |
                    |  - IPAM (/24 VXLAN Subnet & Overlay IP Allocator)     |
                    |  - ControlPlaneService gRPC Server (:9090)            |
                    +---------------------------+---------------------------+
                                                |
                   gRPC (Register / Heartbeat / WatchCommands / StreamLogs)
                                                |
             +----------------------------------+----------------------------------+
             |                                                                     |
+------------+-------------------------+                             +-------------+------------------------+
|  Worker Node 1 (:9091)               |  <=== VXLAN UDP:4789 ====>  |  Worker Node 2 (:9092)               |
|  - VXLAN VTEP: vxlan.4200 (MTU 1450) |       (VNI 4200 Mesh)       |  - VXLAN VTEP: vxlan.4200 (MTU 1450) |
|  - Subnet: 10.240.2.0/24 (vexpaas0)  |                             |  - Subnet: 10.240.3.0/24 (vexpaas0)  |
|  - FDB + L3 Routes via Linux Netlink |                             |  - FDB + L3 Routes via Linux Netlink |
|  - containerd v2 (ns: vexpaas)       |                             |  - containerd v2 (ns: vexpaas)       |
|  - Dockerfile Builder (BuildKit/etc) |                             |  - Dockerfile Builder (BuildKit/etc) |
+--------------------------------------+                             +--------------------------------------+
```

### 主な機能

1. **VXLAN オーバーレイネットワーク (`internal/network/vxlan`)**
   - Master がクラスタ CIDR（デフォルト `10.240.0.0/16`）から各ノードへ `/24` サブネットと VTEP MAC を自動割り当て。
   - Linux Netlink (`github.com/vishvananda/netlink` / `netns`) により、ブリッジ `vexpaas0`・VXLAN デバイス `vxlan.4200`・リモートノードへの L2 FDB / L3 ARP / L3 静的ルート・コンテナ専用 `netns` + `veth` ペアを自動構成。
   - 非 root 環境や単一マシンでのマルチノード開発用に `--simulate` ドライバも搭載。
2. **containerd v2 ランタイム (`internal/runtime/containerd`)**
   - `github.com/containerd/containerd/v2/client` を利用し、`vexpaas` 名前空間で OCI イメージの Pull / Import、VXLAN `netns` へのアタッチ、CPU/メモリ cgroup 制限、stdout/stderr ログのリアルタイムストリーミングを実行。
3. **Dockerfile ビルドパイプライン (`internal/builder`)**
   - Git リポジトリ（URL / ブランチ / Dockerfile パス）または Web UI 上のインライン Dockerfile からビルド可能。
   - `buildctl` (BuildKit) / `nerdctl` / `docker` の自動検出に対応し、OCI イメージを `containerd` へ直接インポート（開発用シミュレートビルダーも内蔵）。
4. **gRPC ノード間通信 (`proto/cluster/v1/cluster.proto`)**
   - `ControlPlaneService`: `RegisterNode`, `Heartbeat`, `WatchCommands` (Server Streaming), `ReportCommandResult`, `StreamBuildLogs` / `StreamContainerLogs` (Client Streaming)
   - `WorkerService`: `InspectVXLAN` (ライブ FDB/ルート/veth 検査), `GetContainerLogs`, `HealthCheck`
5. **Master 組み込み Next.js (`output: 'export'`) + Chakra UI (`web/`)**
   - `next.config.ts` で `output: 'export'` を設定し、生成された静的サイト (`web/out/`) を `//go:embed all:dist` で `vexpaas-master` 単一バイナリに埋め込み。
   - Chakra UI v3 によるクラスタ VXLAN トポロジ可視化、サービス作成・スケーリング・環境変数編集、SSE リアルタイムログビューア、ライブ VXLAN インスペクタを提供。

---

## ビルド方法

```bash
# 1. Protocol Buffers から gRPC Go コードを再生成する場合
make proto

# 2. Next.js 静的エクスポート (output: 'export') + Go バイナリビルド
make build
```

生成物:
- `bin/vexpaas-master` (UI 埋め込み済み単一バイナリ)
- `bin/vexpaas-worker`

---

## 起動方法

### A. ローカル 3ノード開発クラスター（Master 1 + Worker 2）

```bash
./scripts/dev-cluster.sh
```

ブラウザで `http://127.0.0.1:8080` を開くと Chakra UI ダッシュボードが表示されます。

### B. 本番 Linux マルチノード構成（Real VXLAN Netlink + containerd）

**1. Master ノード (例: `192.168.10.10`)**
```bash
./bin/vexpaas-master \
  --http :8080 \
  --grpc :9090 \
  --underlay-ip 192.168.10.10 \
  --cluster-cidr 10.240.0.0/16 \
  --vni 4200 \
  --vxlan-port 4789
```
起動ログに出力される `Cluster Join Token` を控えます（Web UI の「Nodes & VXLAN」タブからもコピー可能）。

**2. Worker ノード (例: `192.168.10.11`, `192.168.10.12`)**
Linux 上で `containerd` が起動している状態で `sudo` 実行します（VXLAN Netlink / netns 操作に `CAP_NET_ADMIN` が必要です）:
```bash
sudo ./bin/vexpaas-worker \
  --node-id worker-01 \
  --master 192.168.10.10:9090 \
  --token <JOIN_TOKEN> \
  --underlay-ip 192.168.10.11 \
  --grpc :9091 \
  --containerd-socket /run/containerd/containerd.sock
```

---

## テスト

```bash
make test
```
Master + 2 Worker ノード間の gRPC 登録・VXLAN ピア同期・コンテナイメージデプロイ・Dockerfile ビルド＆デプロイを一貫検証する統合テストが実行されます。
