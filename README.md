# daer_code

泸州大贰棋牌游戏的自有 Go 后端，不再依赖 Nakama。MySQL 负责持久化，Redis 负责票据、房间快照与跨节点路由。

## 项目结构

```
daer_code/
├── cmd/
│   ├── daer/               # 主进程：meta | gateway | all
│   └── daerload/           # 进程内压测工具
├── internal/
│   ├── admin/              # 运维管理后台：实时看板、用户与牌局查询
│   ├── apperr/             # 业务错误码
│   ├── cluster/            # 跨节点路由：Redis 属主注册表、Pub/Sub、节点心跳
│   ├── game/               # 牌局引擎（发牌/行牌/算分）
│   ├── gateway/            # WebSocket 网关、会话、Resume/Ack、跨节点路由
│   ├── loadtest/           # 压测机器人（真实网关 + WebSocket 客户端）
│   ├── meta/               # 登录、刷新、WS 票据等 HTTP 服务
│   ├── metrics/            # 在线会话、帧、指令等进程指标
│   ├── protocol/           # 帧编解码
│   ├── protoconv/          # 内部类型与 proto 转换
│   ├── room/               # 房间 actor、快照恢复、历史落库
│   └── wechat/             # 微信小程序服务端接口客户端
├── pkg/
│   ├── cache/              # Redis：WS 票据与房间快照
│   └── database/           # MySQL DAO 与建表
├── api/                    # 生成的 Protobuf Go 代码与 proto 定义
├── configs/                # 环境变量示例、nginx.conf.template
├── docs/
│   ├── architecture.md     # 多进程结构与部署说明
│   ├── protocol.md         # 当前 WebSocket 帧协议与里程碑
│   ├── 腾讯云CLS日志接入方案.md  # CVM 日志采集、仪表盘与告警配置
│   └── api.md              # 旧 Nakama RPC 接口文档（已废弃，仅作历史参考）
├── docker-compose.yml      # 仅 MySQL 8.4 + Redis
├── scripts/                # stack-up.sh / stack-down.sh（含 nginx 边缘层）
├── Makefile
├── go.mod
└── go.sum
```

## 快速开始

```bash
cp configs/.env.example .env       # 按需填写微信与数据库配置
make build                         # 输出 build/daer

# 生产形态：compose 起 mysql/redis，nginx 做边缘层，应用进程跑在内部端口
./scripts/stack-up.sh
# 对外：Meta :18080 + Gateway :18081 + Admin :18082(聚合全部节点)
# 内部：meta 18090+ / gateway 18091+ / room admin 18100+ / admin 聚合 18120
DAER_META_INSTANCES=2 DAER_GATEWAY_INSTANCES=2 DAER_ROOM_INSTANCES=3 ./scripts/stack-up.sh  # 本地多实例
DAER_WITH_NGINX=0 ./scripts/stack-up.sh   # 可选：关闭 nginx，直接暴露应用端口
./scripts/stack-down.sh            # 停 nginx + 全部应用进程
./scripts/stack-down.sh --with-deps # 同时停 mysql/redis
```

本地单进程联调仍可使用 `./build/daer -mode all`（Meta :8080 + Gateway :8081 + 内置房间 actor + Admin :8082）。

管理后台通过 nginx 暴露在 http://localhost:18082，聚合全部 meta/gateway/room 节点，使用 `DAER_ADMIN_TOKEN` 登录；「集群节点」页签可查看各节点存活、在线数、房间数与运行时长。

进程模式：

- `-mode meta`：仅 HTTP 登录/刷新/票据服务；
- `-mode gateway`：仅 WebSocket 接入与路由；`DAER_GATEWAY_LOCAL_ROOMS=0` 时不承载房间 actor；
- `-mode room`：仅房间 actor，必须设置唯一 `DAER_NODE_ID`，不监听 WebSocket；
- `-mode all`：单进程联调（默认）。

生产部署为 gateway 与 room 分离：gateway 通过 `DAER_ROOM_NODES`（逗号分隔）轮询选择 room 进程建房，房间指令与下行帧经 Redis Pub/Sub 转发。多个 room 或 gateway 进程必须使用互不相同的 `DAER_NODE_ID`。

本地、2 核 4 GB 体验环境和正式分布式环境的 Docker 镜像构建、配置模板、部署脚本及回滚流程见 [docs/deployment.md](docs/deployment.md)，`testing` 自动部署测试服和 `main` 审批发布正式环境的 CI 配置见 [docs/ci-cd.md](docs/ci-cd.md)。镜像部署与本机原生脚本互不影响；正式部署只构建服务端，不依赖 `web-client`。

## 管理后台

设置 `DAER_ADMIN_ADDR` 后在承载房间的进程（`room` 或 `all`）启动管理后台（纯路由 `gateway` 不启动；未设置则不启动，未配置 Token 时拒绝启动）：

- **实时看板**：同时在线人数、房间数、Goroutines、请求数，以及最近 90 个采样的趋势图；
- **活跃房间**：本节点房间的状态、局数、人数、在线数与房主；
- **用户查询**：按用户 ID / OpenID / 设备号 / 昵称搜索，查看资料、当前房间与最近牌局；
- **牌局查询**：按房号或用户筛选历史牌局，查看玩家得失分与完整行牌记录；
- **素材管理**：在聚合后台上传、筛选、预览和删除图片与视频，可复制长期有效的公开访问链接；本地存储与 COS 使用同一套接口，视频支持 Range 拖动播放；
- **预设手牌**：把比赛标记为测试比赛（仅存 Redis），测试比赛下的房间可指定三家手牌与牌墙，配置在下一局生效。编辑器初始把 80 张牌放在牌墙，点击牌墙按「庄家 → 下家 → 上家」自动填入并按花色、点数排序，三家满 20 张后点击不再生效；支持拖拽换牌（牌与牌交换、牌拖入框移动、拖回牌墙）、右键给一/拾标记二维码（带黄色标识）、「重置发牌」一键把 80 张牌放回牌墙、内置牌型、按 `round_id` 复用历史牌堆、保存为预设并查看发牌记录。

预设手牌只对测试比赛下的房间生效，不影响普通匹配、训练与建房。每局开局都会把完整牌堆写入 `daer_round_deals`（异步、失败不影响开局），供后台按 `round_id` 复用；升级前已结束的牌局没有牌堆记录。

后台管理接口在 `/api/*`，统一使用 `Authorization: Bearer <DAER_ADMIN_TOKEN>` 鉴权；供 `<img>`、`<video>` 加载的素材内容地址使用独立的短期 HMAC 签名。看板数据来自当前进程，多网关部署时每个节点展示各自承载的会话与房间。

## 测试与压测

```bash
make check                          # gofmt + go vet + go test

make load                           # 默认 200 房间 / 50 并发
make load ROOMS=1000 PARALLEL=100   # 自定义规模
```

压测在进程内启动真实网关与房间 actor，每个房间 3 条 WebSocket 连接，执行建房、进房、准备、开局，输出吞吐与延迟分位数。

## 网页客户端

仓库根目录的 [web-client](../web-client) 是浏览器客户端，通过 Meta 的 `/api/v1/auth/*` 登录、`/api/v1/rpc/*` 调用资料/战绩/比赛/商城，并通过网关 `/ws` 使用二进制帧进行实时对局。

```bash
cd web-client
python3 -m http.server 8088
# 打开 http://127.0.0.1:8088
```

登录页需要分别填写 Meta 地址（默认 `http://127.0.0.1:18080`）与网关地址（默认 `ws://127.0.0.1:18081`）。本地联调充值可设置 `WECHAT_PAY_MOCK=1`。

## 配置

全部配置来自环境变量，示例见 [configs/.env.example](configs/.env.example)。生产环境必须修改 `META_JWT_SECRET` 与数据库/Redis 密码；当前未接入真实微信支付，只有设置 `WECHAT_PAY_MOCK=1` 时充值会直接入账。

## 接口文档

当前实时协议见 [docs/protocol.md](docs/protocol.md)。HTTP RPC 统一为 `POST /api/v1/rpc/{name}`：请求体与响应体都是裸 protobuf，鉴权用 `Authorization: Bearer <access_token>`，错误返回 `{"error":{"code","message"}}`。支持 `user_get_profile`、`user_update_profile`、`game_history_*`、`competition_*`、`shop_*`。[docs/api.md](docs/api.md) 描述的是旧 Nakama 版本接口，已不再维护。
