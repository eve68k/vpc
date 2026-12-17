# 設計メモ

Proxmox VE 上で、分散 NAT / 分散 FW / 分散ルーターを実現するための設計方針。
構成図は [architecture.drawio.svg](architecture.drawio.svg) を参照。

## 基本方針

「パケットを覗く」のではなく **VM の L2 の出口を Go アプリが握る**。
各 PVE ホストの Go アプリ (`vpc-agent`) が、その PVE 上の VM が出すフレームをすべて受け取り、
宛先 VM の存在する PVE ホストへカプセル化して転送する。

ブロードキャスト / マルチキャストはサポートしない（ARP は agent が代理応答する）。
VLAN タグ付きフレームもサポートせず、破棄する（#6）。

## データフロー

構成図の番号に対応する。

| # | 経路 | 内容 |
|---|------|------|
| ① | VM → Go アプリ | VM の tap (`tap<PVE の vmid>i0`) から L2 フレームを読む |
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
- パイプラインの構成は下の「フレーム処理パイプライン」に書く（#15）。

### ドメインの識別子

VM ID はドメインの識別子で、PVE の vmid や tap 名には依存させない（#27）。
PVE の vmid は PVE が VM に振る番号で、技術詳細にあたる。依存性逆転のため、ドメインが技術詳細に引きずられないようにする。
この文書で単に「VM ID」と書くときはドメインの識別子を、「PVE の vmid」と書くときは PVE の番号を指す。

- 内部表現は UUIDv7（16 バイト）。表示と API では TypeID 形式（例: `vm_01h455vb4pex5vsknk084sn02q`）を使う。
  - UUIDv7 は調整なしで生成でき、採番がスケールのボトルネックにならない。時刻順に並ぶため index の局所性も良い。
  - TypeID の接頭辞で、ほかの種類の ID との取り違えを防ぐ。base32 表現と接頭辞で長さを抑えられる（`vm_` なら 29 文字）。
- 接頭辞は用語（#7）に合わせ、`vm_` / `vni_` / `vpc_` / `subnet_` とする。
- VNI ID も VM ID と同じく UUIDv7 / TypeID（`vni_...`）にする（#28）。MAC は VNI の属性で、ID からは導出しない（下の「マッピングサービス」）。
- VM ID と PVE の vmid / tap 名との対応づけは、アダプタ（`internal/pve`）の中に閉じる。

### パッケージ構成

| パッケージ | 層 |
|------------|----|
| `cmd/vpc-agent` | 組み立て |
| `internal/vpc` | ドメイン型 |
| `internal/agent` | 制御プレーン（VNI ライフサイクル） |
| `internal/api` | 制御プレーン（Northbound API） |
| `internal/dataplane` | データプレーン（VNI テーブル、読み取り、Tunnel 受信、パイプラインの型と組み立て） |
| `internal/dataplane/pipelinetest` | データプレーン（ミドルウェアのテスト用ヘルパー） |
| `internal/dataplane/dhcp` など | データプレーン（パイプラインのミドルウェア） |
| `internal/tunnel` | データプレーン（カプセル化ヘッダ） |
| `internal/frame` | データプレーン（フレームの解析・組み立て） |
| `internal/pve` | アダプタ（VMController） |
| `internal/mapping` | アダプタ（Mapping Service client） |
| `internal/port` | アダプタ（Port） |

依存は外側から内側への一方向にする。アダプタは内側の interface を実装し、内側の層はアダプタを import しない。

### フレーム処理パイプライン

フレーム処理は `net/http` と同じ形のミドルウェアで組む（#15）。

```go
type Handler interface { HandleFrame(f *Frame) error }
type Middleware func(next Handler) Handler

egress := dataplane.Chain(terminal, dhcpServer.Middleware, acl.Middleware)
```

- パイプラインは agent 全体で方向ごとに 1 本（VM から出る egress と、他ホストから受ける ingress）。
  送信元の VNI は `Frame.In` で渡すので、Port ごとには組まない。
  conntrack など両方向にまたがるものは、1 つのインスタンスが方向ごとのミドルウェアを出す。
- `Chain` は先に渡したミドルウェアほど外側にする。終端は必須で、egress では当面ログに出すだけ、将来はカプセル化して転送する。
- `Frame` は `Data` と、VPC、受信した VNI（`In`）を持つ。解析済みヘッダはキャッシュしない
  （NAT やデカプセル化で `Data` が書き換わるため）。後段に渡すメタデータは必要になったときにフィールドを足す。
- 返信（DHCP、ARP 代理応答）は `f.In.Port` に直接書き込む。転送は終端が行う。
- 戻り値の約束:
  - `nil` は、転送または返信まで済んだことを表す。
  - 破棄は `dataplane.Drop(reason)` を返す。`next` を呼ばずに `nil` を返す「黙った破棄」はしない。
  - 外側のミドルウェアは `next` の戻り値で後段の結果を知る（conntrack は `nil` のときだけエントリを確定させる）。
  - ミドルウェアはログを出さず、エラーを返すだけにする。記録は読み取りループで行い、`Drop` は DEBUG、それ以外は WARN にする。
- `f.Data` は `HandleFrame` の間だけ有効で、保持したり非同期に渡したりする側がコピーする。
- 上の約束は `pipelinetest.Run` で検査する。`next` の二重呼び出しと黙った破棄はテストを失敗させ、
  戻った後にバッファを上書きして、保持していると壊れるようにする。

## 各コンポーネント

### Port（VM の L2 出口）

`port.Port` インターフェースで抽象化する。

- 本番: PVE の tap を `vmbr` から切り離し (`ip link set tap<PVE の vmid>i0 nomaster`)、agent が直接読み書きする。
  切り離しは agent が VM を起動した結果として行う（#11）。VM の NIC は `firewall=0` にする。
- 開発: veth（[dev-environment.md](dev-environment.md)）。
- テスト: メモリ実装 (`port.NewMemPair`)。
- 実装は AF_PACKET を基本とする。XDP / AF_XDP は README の通り現時点では対象外で、
  `Port` の差し替えで後から導入できる構造にしておく。

### マッピングサービス

SSoT。VNI ごとの NIC レコード `VNI ID → {MAC, VPC, サブネット, VM ID, placement, IP}` と、位置 `(VPC, MAC) → (host, tap)` を持つ（#11, #28）。
NIC レコードの VM ID はドメインの VM ID で、PVE の vmid ではない（#27）。位置の tap は PVE の vmid から導いた tap 名で、アダプタが登録する。
`宛先 IP (+ VPC) → 宛先 PVE ホスト IP + 宛先 MAC` を返す。
agent は結果をキャッシュし、変更は Watch / Push で反映する。

#### VNI の MAC の払い出し

MAC は VNI の属性で、VNI の作成時にマッピングサービスが払い出す（#28）。VM の作成時には、マッピングサービスが返した MAC を使う（#11）。

- VPC ごとのカウンタから、`02` に 40bit の連番を続けた形（`02:xx:xx:xx:xx:xx`）で採番する。
  先頭オクテット `02` はローカル管理ビット（U/L）が 1、I/G ビットが 0 のユニキャストである。
- MAC は VPC の中で一意であれば足りる。L2 ドメインは VPC ごとに分かれるため。
- カウンタなら衝突しないことが構造上保証され、衝突検査とリトライがいらない。
- VNI ID（128bit）は MAC（48bit）に収まらないため、MAC を ID から導出しない。
- 分散ルーターの仮想 GW MAC（「機能」の節）はカウンタの範囲外に予約し、VNI には払い出さない。
- 払い出した MAC は VNI とともに保存する。マッピングサービスは採番の状態を持つ。

### カプセル化

独自ヘッダを UDP に載せる。先頭に 8bit の Version を置き、VPC 識別のため VPC ID (`uint32`) を付ける（#2）。
VXLAN などの既存形式にしないのは、Version でヘッダの形を切り替えられるようにし、後方互換を気にせず機能を足せるようにするため。

## 機能

- **分散ルーター**: VM のデフォルト GW を仮想 IP + 固定の仮想 MAC にする。ARP は agent が代理応答する。
  - 仮想 IP はサブネットのネットワークアドレス + 1 にする（例: `10.0.0.0/24` なら `10.0.0.1`）。DHCP サーバーの IP も同じ（#4）。
  - 仮想 MAC は LAA（先頭オクテットの U/L ビットが 1、I/G ビットが 0）のユニキャストアドレスにする。
    既定値は `02:00:00:00:00:fe` で、`-dhcp-server-mac` で変えられる（#5）。
    VNI の MAC と同じ `02` で始まるため、マッピングサービスのカウンタの範囲外に予約する（#28）。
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
