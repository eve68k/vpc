# 設計メモ

Proxmox VE 上で、分散 NAT / 分散 FW / 分散ルーターを実現するための設計方針。
構成図は [architecture.drawio.svg](architecture.drawio.svg) を参照。

## 基本方針

「パケットを覗く」のではなく **VM の L2 の出口を Go アプリが握る**。
各 PVE ホストの Go アプリ (`vpc-agent`) が、その PVE 上の VM が出すフレームをすべて受け取り、
宛先 VM の存在する PVE ホストへカプセル化して転送する。

ブロードキャスト / マルチキャストはサポートしない（ARP は agent が代理応答する）。

## データフロー

構成図の番号に対応する。

| # | 経路 | 内容 |
|---|------|------|
| ① | VM → Go アプリ | VM の tap (`tap<vmid>i0`) から L2 フレームを読む |
| ② | Go アプリ → マッピングサービス | 宛先 (IP / テナント) の所在を問い合わせる |
| ③ | マッピングサービス → Go アプリ | 宛先 PVE ホストの IP と宛先 MAC を返す |
| ④ | Go アプリ → Go アプリ | フレームをカプセル化して宛先 PVE へ UDP 送信 |
| ⑤ | 宛先 Go アプリ → マッピングサービス | 送信元の検証（受信フレームの送信元が正当か問い合わせる） |
| ⑥ | マッピングサービス → 宛先 Go アプリ | ⑤ の検証結果を返す |
| ⑦ | Go アプリ → VM | デカプセル化して宛先 VM の tap へ書き込む |

## agent のアーキテクチャ

agent は 1 ホスト 1 プロセスで、次の 4 層からなる。

```
            ┌───────────── 制御プレーン ─────────────┐
 API サーバー → Northbound API → VNI ライフサイクル
            └──────┬───────────────────┬──────────┘
                   │ Attach / Detach    │ interface 経由で使う
            ┌──────▼──────────┐   ┌────▼────────────────────┐
            │ データプレーン   │   │ アダプタ                 │
            │ VNI テーブル     │   │ VMController ← PVE       │
            │ VNI ごとの読取り │   │ Mapping Service client   │
            │ Tunnel 受信      │   │ Port ← AF_PACKET / mem   │
            │ パイプライン     │   └──────────────────────────┘
            └─────────────────┘
                   ▲ すべての層が参照する
            ドメイン型: VPCID, VNI, VMID, Subnet
```

| 層 | 責務 |
|----|------|
| 制御プレーン | API サーバーの要求を受け、VMController で VM を起動・停止し、その結果に応じて VNI を Attach / Detach する。フレームには触れない |
| データプレーン | Attach された VNI を VNI テーブルに持ち、VNI ごとの読み取りと Tunnel の受信をパイプラインに流す。PVE や API サーバーを知らない |
| アダプタ | PVE、Mapping Service、AF_PACKET など外部との境界。内側の層が定義した interface を実装する |
| ドメイン型 | VPCID などの識別子と値。どの層にも依存しない |

- 制御プレーンとデータプレーンの接点は Attach / Detach だけにする。
- データプレーンが外部に問い合わせるのは他ホスト宛ての位置 Lookup だけで、結果はキャッシュする。
  DHCP や ARP 代理応答は、Attach 時に受け取った NIC レコードだけで応答する。
- interface は使う側のパッケージで定義する。Mapping Service は、制御プレーンが使うもの
  （NIC レコードの参照、位置の登録・解除、ホストのリース）とデータプレーンが使うもの（位置 Lookup）に分かれる。
- `cmd/vpc-agent` はアダプタを生成して各層に注入するだけにする。
- パイプラインの構成は #15 で扱う。

### パッケージ構成

| パッケージ | 層 |
|------------|----|
| `cmd/vpc-agent` | 組み立て |
| `internal/vpc` | ドメイン型 |
| `internal/agent` | 制御プレーン（VNI ライフサイクル） |
| `internal/api` | 制御プレーン（Northbound API） |
| `internal/dataplane` | データプレーン（VNI テーブル、読み取り、Tunnel 受信、パイプラインの組み立て） |
| `internal/dataplane/pipeline` | データプレーン（#15） |
| `internal/dataplane/dhcp` など | データプレーン（パイプラインのミドルウェア） |
| `internal/tunnel` | データプレーン（カプセル化ヘッダ） |
| `internal/frame` | データプレーン（フレームの解析・組み立て） |
| `internal/pve` | アダプタ（VMController） |
| `internal/mapping` | アダプタ（Mapping Service client） |
| `internal/port` | アダプタ（Port） |

依存は外側から内側への一方向にする。アダプタは内側の interface を実装し、内側の層はアダプタを import しない。

## 各コンポーネント

### Port（VM の L2 出口）

`port.Port` インターフェースで抽象化する。

- 本番: PVE の tap を `vmbr` から切り離し (`ip link set tapXXXi0 nomaster`)、agent が直接読み書きする。
  切り離しは agent が VM を起動した結果として行う（#11）。VM の NIC は `firewall=0` にする。
- 開発: veth（[dev-environment.md](dev-environment.md)）。
- テスト: メモリ実装 (`port.NewMemPair`)。
- 実装は AF_PACKET を基本とする。XDP / AF_XDP は README の通り現時点では対象外で、
  `Port` の差し替えで後から導入できる構造にしておく。

### マッピングサービス

SSoT。NIC レコード `MAC → {サブネット, vmid, placement, IP}` と、位置 `MAC → (host, tap)` を持つ（#11）。
`宛先 IP (+ VPC) → 宛先 PVE ホスト IP + 宛先 MAC` を返す。
agent は結果をキャッシュし、変更は Watch / Push で反映する。

### カプセル化

独自ヘッダを UDP に載せる。先頭に 8bit の Version を置き、VPC 識別のため VPC ID (`uint32`) を付ける（#2）。

## 機能

- **分散ルーター**: VM のデフォルト GW を仮想 IP + 固定の仮想 MAC にする。ARP は agent が代理応答する。
- **分散 FW**: 5 タプルの conntrack を agent 内に持ち、ルールを評価する。
- **分散 NAT**: conntrack に NAT エントリを持たせ、IP / ポートを書き換える。IP / L4 チェックサムの再計算が必要。
  外部への出口は特定ホストまたは GW に集約する。

## 注意点

1. **オフロード**: virtio は checksum / TSO / GSO を省略したフレームを出す。
   tap で `ethtool -K <if> tx off tso off gso off` を設定するか、部分チェックサムを自前で処理する。
2. **MTU**: カプセル化で約 50 バイト増える。物理側 (AT-x510) をジャンボフレーム化するか、VM 側 MTU を下げる。
3. **VM マイグレーション**: ライブマイグレーションはしない。復旧は別ホストでの新規起動として扱う（#10, #11）。
4. **性能**: AF_PACKET は数 Gbps 付近が限界になりやすい。マルチキュー、CPU 固定などで対処する。

## 実装ステップ

1. agent が VM の起動後に tap を切り離す。
2. tap の読み書きループと ARP 代理応答を作る。
3. マッピングサービスをモックし、UDP カプセル化で VM 間通信を通す。
4. conntrack、FW、NAT を順に足す。
