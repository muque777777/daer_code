# 后端架构说明

本文描述泸州大贰 Go 后端在多进程部署形态下的结构：`meta` / `gateway` / `room` 三类进程 + MySQL / Redis 两个依赖，以及房间路由、故障恢复与运维方式。

## 1. 进程角色

| 进程 | 职责 | 默认端口 | 是否承载房间 |
|---|---|---|---|
| `meta` | 登录、刷新、WS ticket、业务 RPC（资料/战绩/比赛/商城） | 18080 | 否 |
| `gateway` | WebSocket 接入、鉴权、帧分发、跨节点路由 | 18081 | 默认否（纯路由） |
| `room` | 房间 actor、牌局引擎、快照恢复、历史落库 | 无 WS，内部 admin 18100+ | 是 |
| `admin` | 聚合管理后台：发现全部节点，汇总房间、在线与指标 | 内部 18120，nginx 对外 18082 | 否 |
| `all` | 单进程联调模式，等价于 meta + gateway + room | 8080 / 8081 / 8082 | 是 |

核心原则：**gateway 不保存牌局状态，room 不直接对外暴露 WebSocket**，两者通过 Redis Pub/Sub 通信；`admin` 只做只读聚合，不参与牌局。

进程入口见 [cmd/daer/main.go](../cmd/daer/main.go)：

- `-mode meta`：仅 HTTP 登录/刷新/票据服务；
- `-mode gateway`：仅 WebSocket 接入与路由；`DAER_GATEWAY_LOCAL_ROOMS=0` 时不创建房间管理器；
- `-mode room`：仅房间 actor，必须设置唯一 `DAER_NODE_ID`；
- `-mode admin`：聚合管理后台，从 Redis 发现节点并汇总状态；
- `-mode all`：单进程联调，强制本地承载房间，保持与旧部署兼容。

## 2. 请求与路由链路

```
浏览器/小程序
   │  登录/刷新/ticket/RPC
   ├──────────────▶ meta (18080)
   │
   │  WS 二进制帧
   └──────────────▶ gateway (18081)
                        │  1. 建房 OpCreate / 房间指令
                        │     Redis Pub/Sub: daer:node:chan:room-1
                        ▼
                     room (room-1)
                        │  2. 执行房间 actor、生成下行帧
                        │     按 sessionID 投回来源网关
                        ▼
                     gateway ──▶ 客户端
```

关键机制：

- **建房**：gateway 按 `DAER_ROOM_NODES` 轮询选择 room 节点，发送 `OpCreate`；room 建房成功后回传 `room_id`，gateway 记录 `userID → roomID` 绑定。
- **房间归属**：建房时 room 通过 `SETNX daer:room:owner:<roomID>` 抢占属主；后续所有指令按属主路由。
- **下行帧**：room 用 `remoteConn` 把帧投递到 `daer:node:chan:<来源网关>`，网关再按 `sessionID` 写回具体连接。
- **故障恢复**：节点心跳 `daer:node:<nodeID>` TTL 15s；room 重启后通过快照恢复并重新抢占属主，网关掉线由客户端 Resume 重建绑定。

- **管理后台**：每个节点心跳携带 `role` 与 `admin_addr`；`admin` 聚合进程通过 `ListNodes` 发现节点，并发拉取各节点 `/api/stats`、`/api/rooms`，合并后提供 `/api/nodes`、`/api/rooms`、`/api/stats`。

相关实现：

- 跨节点消息与指令类型：[internal/cluster/message.go](../internal/cluster/message.go)
- 节点心跳、指令转发、下行帧投递：[internal/cluster/node.go](../internal/cluster/node.go)
- Redis 注册表与 Pub/Sub：[internal/cluster/backend.go](../internal/cluster/backend.go)
- 网关路由与房间连接适配：[internal/gateway/cluster.go](../internal/gateway/cluster.go)

## 3. 模块职责

```
cmd/daer/                 进程入口：-mode meta|gateway|room|all
internal/
├── meta/                 登录、token、WS 票据
├── gateway/              WS 会话、帧编解码、ClusterRouter 路由
├── cluster/              节点心跳、房间属主、Redis Pub/Sub、跨节点指令
├── room/                 房间 actor、牌局状态、快照/重放、历史
├── game/                 纯牌局规则引擎（发牌、行牌、算分）
├── admin/                运维后台（随 room 进程启动）
├── metrics/              进程指标
└── protocol/             WS 二进制帧格式
pkg/
├── cache/                Redis：票据、房间快照
└── database/             MySQL DAO 与建表
```

职责边界：

- `game` 只计算规则，不依赖网络与存储；
- `room` 负责状态机与持久化，通过 `room.Conn` 接口推送下行，不感知 WebSocket；
- `gateway` 只依赖 `Router` 接口，因此可以在“本地房间管理器”和“纯远程路由”之间切换；
- 房间解散或快照被丢弃时，通过回调清理 `daer:room:owner:<roomID>`。

## 4. 部署结构

```
docker compose
├── mysql:8.4       :3306   （账号、牌局历史）
└── redis:7.4       :6379   （票据、房间快照、节点与属主、Pub/Sub）

nginx 边缘层（对外只暴露 3 个端口）
├── :18080  -> meta 实例池     18090, 18095 ...
├── :18081  -> gateway 实例池  18091, 18096 ...（WebSocket Upgrade）
└── :18082  -> admin 聚合进程  18120（汇总全部节点）

daer 实例（内部端口）
├── meta-1      127.0.0.1:18090   DAER_NODE_ID=meta-1
├── gateway-1   127.0.0.1:18091   DAER_NODE_ID=gw-1，admin 18130
├── gateway-2   127.0.0.1:18096   DAER_NODE_ID=gw-2，admin 18135
├── room-1..3   admin 127.0.0.1:18100/18105/18110   DAER_NODE_ID=room-1..3
└── admin-1     127.0.0.1:18120   聚合节点状态、房间与指标
```

负载均衡分层：

- **meta**：无状态，nginx 按 HTTP 请求轮询多个实例；
- **gateway**：nginx 在 WebSocket 握手时按连接分发，连接建立后固定在某个 gateway；
- **room**：不暴露公网端口，由 gateway 建房时按 `DAER_ROOM_NODES` 轮询选择，之后按房间属主路由；
- **admin**：本身无状态，拉取各节点内部状态后聚合展示；节点增减自动从 Redis 心跳发现；
- 跨 gateway / 跨 room 的指令与下行帧通过 Redis Pub/Sub 转发，因此无需网关间会话共享。

所有节点 ID 必须全局唯一，避免房间属主与 Pub/Sub 频道冲突。

## 5. 启动与运维

```bash
cd daer_code
./scripts/stack-up.sh                                    # 默认各 1 个实例 + nginx 边缘层
DAER_META_INSTANCES=2 \
DAER_GATEWAY_INSTANCES=2 \
DAER_ROOM_INSTANCES=3 ./scripts/stack-up.sh              # 本地多实例联调
DAER_WITH_NGINX=0 ./scripts/stack-up.sh                  # 关闭 nginx，直接暴露应用端口
./scripts/stack-down.sh                                  # 停 nginx + 全部应用进程
./scripts/stack-down.sh --with-deps                      # 连 mysql/redis 一起停
```

默认（`DAER_WITH_NGINX=1`）的端口分配：

| 用途 | 对外 / 实例 1 | 实例 2 | 实例 3 |
|---|---|---|---|
| meta | 18080（nginx） | 18090 | 18095 |
| gateway | 18081（nginx） | 18091 | 18096 |
| gateway admin | 18130 | 18135 | 18140 |
| room admin | 18100 | 18105 | 18110 |
| admin 聚合 | 18082（nginx）/ 18120 | - | - |

内部端口按 `基准端口 + (序号-1) * DAER_INSTANCE_PORT_STEP`（默认步长 5）分配。nginx 配置模板见 [configs/nginx.conf.template](../configs/nginx.conf.template)，启动时渲染到 `run/nginx/nginx.conf`。

节点 ID 固定为 `gw-<序号>` 与 `room-<序号>`，`DAER_ROOM_NODES` 会自动生成为 `room-1,...,room-N`。

- 启停脚本：[scripts/stack-up.sh](../scripts/stack-up.sh)、[scripts/stack-down.sh](../scripts/stack-down.sh)
- 日志与 PID：`daer_code/run/logs/`、`daer_code/run/pids/`；nginx 访问日志带 `upstream=` 字段
- 健康检查（经 nginx）：
  - Gateway：`GET http://127.0.0.1:18081/health`
  - Meta：`GET http://127.0.0.1:18080/api/v1/health`
- 管理后台（经 nginx，聚合全部节点）：`http://127.0.0.1:18082`，请求头 `Authorization: Bearer <DAER_ADMIN_TOKEN>`；「集群节点」页签展示各节点角色、存活、在线数、房间数与运行时长
  - 测试期可设 `DAER_EDGE_ADMIN_BIND=0.0.0.0:` 开放局域网（如 `http://192.168.0.13:18082`），nginx 自动注入仅私网放行的 `allow/deny` 白名单；上线阶段必须改回 `127.0.0.1:` 并更换 `DAER_ADMIN_TOKEN`
- 单进程联调：`./build/daer -mode all`

常用环境变量：

| 变量 | 说明 |
|---|---|
| `DAER_NODE_ID` | 节点唯一 ID；room 模式必填 |
| `DAER_ROOM_NODES` | 纯路由 gateway 可用的 room 节点列表，逗号分隔 |
| `DAER_GATEWAY_LOCAL_ROOMS` | `1/true` 时 gateway 同时承载房间；生产推荐 `0` |
| `DAER_WITH_NGINX` | 是否启动 nginx 边缘层，默认 `1` |
| `DAER_EDGE_META_PORT` / `DAER_EDGE_GATEWAY_PORT` / `DAER_EDGE_ADMIN_PORT` | nginx 对外端口，默认 18080/18081/18082 |
| `DAER_AGGREGATOR_PORT` | admin 聚合进程监听端口，默认 18120 |
| `DAER_GATEWAY_ADMIN_BASE_PORT` | gateway 状态端点基准端口，默认 18130 |
| `DAER_META_INSTANCES` / `DAER_GATEWAY_INSTANCES` / `DAER_ROOM_INSTANCES` | stack-up 启动的实例数，默认 1 |
| `DAER_META_BASE_PORT` / `DAER_GATEWAY_BASE_PORT` / `DAER_ADMIN_BASE_PORT` | 各角色实例 1 的内部端口 |
| `DAER_INSTANCE_PORT_STEP` | 多实例端口步长，默认 5 |
| `DAER_HTTP_ADDR` | meta 监听地址 |
| `DAER_GATEWAY_ADDR` | gateway 监听地址 |
| `DAER_ADMIN_ADDR` | 管理后台监听地址，仅 room / all 生效 |
| `DAER_ADMIN_ADVERTISE_ADDR` | gateway/room 向集群通告的管理地址；跨主机时填写聚合 admin 可访问的私网地址，留空回退 `DAER_ADMIN_ADDR` |
| `DAER_MEDIA_STORE` / `DAER_MEDIA_LOCAL_DIR` | 聚合后台素材存储，默认 `local` / `run/media`；可切换为 `cos` |
| `DAER_MEDIA_IMAGE_MAX_BYTES` / `DAER_MEDIA_VIDEO_MAX_BYTES` | 图片与视频上传上限，默认 10MiB / 200MiB |
| `DAER_MEDIA_URL_TTL` / `DAER_MEDIA_SIGN_SECRET` | 素材临时内容地址有效期与签名密钥；密钥默认回退 `DAER_ADMIN_TOKEN` |
| `REDIS_ADDRESS` / `REDIS_PASSWORD` | Redis 连接参数 |
| `DAER_DATABASE_URL` | MySQL 连接串（utf8mb4、UTC、READ-COMMITTED） |

完整示例见 [configs/.env.example](../configs/.env.example)。

## 6. 与优化前相比

| 项目 | 优化前 | 优化后 |
|---|---|---|
| 进程 | meta + gateway（gateway 同时跑房间） | meta / gateway / room 独立 |
| 房间位置 | 绑定在接入网关 | 独立 room 池，按节点轮询分配 |
| gateway 状态 | 持有全部房间 actor | 只持有 session 与 user→room 映射 |
| 扩容 | 扩网关会连带扩房间，耦合 | 接入层与房间层可分别扩容 |
| 故障影响 | 网关重启影响其全部房间 | 房间在 room 进程，网关重启只影响连接 |
| 兼容性 | `-mode all` | 保留 `-mode all` 不变 |

## 7. 验证要点

- `go vet ./...` 与 `go test ./...` 全部通过；
- 经 gateway 建房后，Redis 中 `daer:room:owner:<roomID>` 指向对应 room 节点；
- 刷新 Resume、退房重进、同会话重进均能恢复牌局；
- room 进程重启后可从 Redis 快照恢复房间并重新抢占属主；
- `stack-up.sh` / `stack-down.sh` 可重复执行。

多实例联调已验证：

- nginx 三个入口 `18080/18081/18082` 健康检查通过；
- 访问日志的 `upstream=` 字段显示 meta 与 gateway 请求均分散到多个实例；
- 聚合 admin 的 `/api/nodes` 同时列出 meta、gateway、room 全部节点，状态与指标无拉取错误；
- `/api/rooms` 返回全集群房间并带 `node_id`，连续建房覆盖 room-1 / room-2 / room-3；
- 经 nginx 完成登录取票、建房、跨网关进房、准备开局与 Resume；
- `stack-down.sh` 能停止 nginx 与全部应用实例并释放端口，可重复启停。
