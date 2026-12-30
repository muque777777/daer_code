# 服务端三环境部署方案

本文只部署 `daer_code` 服务端，不构建或发布 `web-client`。三套环境共用一份代码、一个 Dockerfile 和不可变镜像版本，区别只在配置、节点数量和数据实例。

## 1. 方案选择与本地方案纠正

### 操作系统镜像与 Docker 镜像

选择 **Docker 镜像作为服务端交付物**。操作系统镜像只用于批量初始化相同规格的云主机，不作为日常应用发布方式。

原因：

- Go 服务端已有明确的 `meta/gateway/room/admin` 进程边界，多阶段 Docker 构建足够覆盖全部运行依赖；
- 同一个镜像版本可以在本地、测试和正式主机运行，避免“本机可以、服务器不可以”；
- 镜像版本与 Git commit 对应，升级和回滚不需要重新编译整台服务器；
- 配置通过环境文件注入，密钥、数据库和运行日志不写入镜像；
- 当前规模使用 Docker Compose + 多主机即可，Kubernetes 的运维成本大于收益。

不建议把源码、Go 编译器、`.env`、MySQL 数据或 COS/微信密钥打入操作系统镜像。若后续节点数量和发布频率明显增长，再评估 Kubernetes，不影响现在的镜像交付物。

### 三套环境的正确边界

- **本地**：保留现有 Windows 原生脚本用于断点调试；新增 Docker 方式用于验证镜像和启动流程。本地 MySQL/Redis 与云端完全隔离。
- **测试体验**：2 核 4 GB 单主机，所有应用角色和 MySQL/Redis 各运行一个实例，Caddy 提供 HTTPS/WSS。它不是正式环境的小型镜像，也不承诺高可用。
- **正式分布式**：应用镜像按角色部署到多台主机，云 MySQL/Redis 只通过私网访问，CLB 负责公网 HTTPS/WSS。不要每台主机都运行全部角色，也不要让各主机使用自己的数据库。

`DAER_ENV` 表示运行安全策略，不是服务器名称。测试体验和正式环境都应设置 `DAER_ENV=production`，从而启用密钥和公网地址校验。

## 2. 文件结构

```text
Dockerfile                       # 多阶段构建，运行阶段不包含 Go 工具链和源码
deploy/
  compose.yml                    # 全部角色的公共定义
  compose.local.yml              # 本机回环端口
  compose.test.yml               # 测试服务器 80/443 与后台回环端口
  compose.prod.yml               # 正式主机的私网角色端口
  Caddyfile                      # 本地/测试反向代理，测试域名自动 HTTPS
  env/
    local.env.example
    test.env.example
    prod.env.example
scripts/
  docker-image.sh                # 镜像构建和推送
  deploy-docker.sh               # 配置检查、部署、状态与健康检查
  clean-local.ps1                # 本机可再生产物清理，默认仅预览
.deploy/                         # 实际环境文件，已加入 .gitignore
```

## 3. 本地环境

在 Git Bash/WSL 中执行：

```bash
cd daer_code
./scripts/deploy-docker.sh init local
# 如需微信登录，编辑 .deploy/local.env；普通设备登录联调可直接启动
./scripts/deploy-docker.sh local check
./scripts/deploy-docker.sh local up
./scripts/deploy-docker.sh local health
```

入口：

- Meta：`http://127.0.0.1:18080/api/v1/health`
- Gateway：`ws://127.0.0.1:18081/ws`
- Admin：`http://127.0.0.1:18082`

`local up` 会从当前源码重新构建 `daer:local`。`local down` 会停止并删除容器，但保留数据库、语音、素材和 Caddy 数据卷。现有 `./scripts/stack-up.sh` 与 Windows 开机脚本继续可用；两种方式使用相同端口，**不能同时启动**。

## 4. 镜像构建与推送

镜像标签使用日期和完整/短 Git commit，禁止测试、正式环境使用 `latest`：

```bash
VERSION="$(date +%Y%m%d)-$(git rev-parse --short HEAD)"
IMAGE="registry.example.com/daer/server:${VERSION}"
./scripts/docker-image.sh build "$IMAGE"
docker run --rm --entrypoint /usr/local/bin/daer "$IMAGE" -h
./scripts/docker-image.sh push "$IMAGE"
```

先在构建机运行 `go test ./...` 和 `go vet ./...`，再推送镜像。正式主机不拉源码、不安装 Go，只拉取已经验证的镜像。GitHub Actions 自动测试部署、正式审批和同镜像回滚的完整配置见 [docs/ci-cd.md](ci-cd.md)；镜像版本仍必须由 commit 生成，正式部署按 digest 固定镜像内容。

构建机访问 Docker Hub 受限时，可显式选择镜像源，不影响镜像内容：

```bash
./scripts/docker-image.sh build "$IMAGE" \
  --build-arg GO_IMAGE=docker.m.daocloud.io/library/golang:1.25.5-alpine \
  --build-arg ALPINE_IMAGE=docker.m.daocloud.io/library/alpine:3.22 \
  --build-arg GOPROXY=https://goproxy.cn,direct
```

MySQL、Redis、Caddy 也可在环境文件中通过 `MYSQL_IMAGE`、`REDIS_IMAGE`、`CADDY_IMAGE` 覆盖镜像地址。镜像加速服务只用于拉取，不应替代正式环境的私有镜像仓库。

## 5. 2 核 4 GB 测试体验服务器

### 资源分配

- Ubuntu 22.04 LTS、Docker Engine 与 Compose 插件；
- 100 GB SSD，公网开放 80/443，SSH 仅管理员 IP；
- MySQL buffer pool 默认 768 MB，最大连接 150；
- Redis `maxmemory=256mb`、`noeviction`、AOF 开启；容量不足时报警，不驱逐房间快照；
- 应用各一个容器，不在 4 GB 主机上照搬本机 2 meta/2 gateway/2 room；
- 每日备份 MySQL，定期备份 `voice_data`、`media_data`；正式使用素材前建议改用 COS。

### 部署步骤

1. 准备 `api-test` 和 `ws-test` 两个域名并解析到服务器公网 IP。先开放 80/443，Caddy 才能申请和续期证书。
2. 把 `deploy/`、`scripts/deploy-docker.sh` 与配置模板放到服务器的同一发布目录；不需要 Go 源码。
3. 创建配置并替换所有 `REPLACE_ME`、`example.com`，将 `DAER_IMAGE` 设置为已推送的版本。
4. `DAER_DATABASE_URL` 中的数据库密码必须与 `MYSQL_PASSWORD` 一致。
5. 部署并检查：

```bash
./scripts/deploy-docker.sh init test
chmod 600 .deploy/test.env
./scripts/deploy-docker.sh test check
./scripts/deploy-docker.sh test up
./scripts/deploy-docker.sh test ps
```

若镜像已经通过其他方式加载到本机，可设置 `DEPLOY_PULL=0` 跳过仓库拉取。Admin 仅绑定宿主机 `127.0.0.1:18082`，通过 SSH 隧道访问：

```bash
ssh -L 18082:127.0.0.1:18082 <管理员>@<测试服务器>
```

测试服 MySQL/Redis 虽映射到宿主机回环地址供运维使用，但不能在安全组开放 3306/6379。

### 本地调试直连测试服

测试服允许本地网页端和 Unity 编辑器直接联调，需要配置两项：

```dotenv
# 配置该项会替换程序内置的 localhost 默认白名单，所以本地来源必须显式列出
DAER_GATEWAY_ORIGINS=trial.example.com,127.0.0.1:*,localhost:*
# 仅测试环境允许；正式环境会被配置检查直接拒绝
DAER_DEVICE_LOGIN=1
```

修改后执行 `./scripts/deploy-docker.sh test up` 生效。本地网页端把登录服务器填为 `https://<API_DOMAIN>`、网关填为 `wss://<WS_DOMAIN>`，用昵称直接登录即可。

`DAER_DEVICE_LOGIN=1` 意味着任何知道测试域名的人都能不经过微信建号。对外邀请试用前应改回 `0` 并重新 `test up`。只在本地调试时，也可以配合 SSH 隧道访问，避免长期开启：

```bash
ssh -L 18080:127.0.0.1:18080 -L 18081:127.0.0.1:18081 <管理员>@<测试服务器>
```

该方式需要在 `deploy/compose.test.yml` 为 meta/gateway 增加 `127.0.0.1` 回环端口映射，不映射则无法从宿主机访问。

## 6. 正式分布式环境

### 推荐最小拓扑

| 节点 | 起始配置 | 容器角色 | 说明 |
|---|---|---|---|
| 接入主机 A/B | 各 4 核 8 GB | meta + gateway | CLB 后端，至少两台；每台节点 ID 不同 |
| 房间主机 A/B | 各 4 核 8 GB | room | 至少两个房间属主，逐个发布 |
| 管理节点 | 可复用接入 A，或独立 2 核 4 GB | admin | 故障不影响对局，仅私网/SSH 访问 |
| 云 MySQL | 按容量选择 | 不部署代码 | 私网、高可用、自动备份 |
| 云 Redis | 按容量选择 | 不部署代码 | 私网、持久化；承载房间快照与 Pub/Sub |
| CLB | 按云厂商配置 | 不部署代码 | API/WSS 的 443 入口与后端健康检查 |

公网链路：

- `https://api.example.com/*` → CLB → 接入主机私网 `18080`；
- `wss://ws.example.com/ws` → CLB → 接入主机私网 `18081`，开启长连接空闲超时和 WebSocket 支持；
- Admin 不配置公网 CLB。

私网安全组：

- CLB 到接入主机：18080/18081；
- Admin 到 gateway：18130；Admin 到 room：18100；
- 应用节点到云 MySQL/Redis：3306/6379；
- 其他来源不开放角色端口。所有节点配置 NTP，保证集群签名时间窗口有效。

### 每台主机的配置

```bash
./scripts/deploy-docker.sh init prod
```

接入主机示例：

```dotenv
DAER_SERVICES=meta,gateway
DAER_META_NODE_ID=prod-meta-1
DAER_GATEWAY_NODE_ID=prod-gw-1
DAER_GATEWAY_ADMIN_ADVERTISE_ADDR=10.0.0.11:18130
DAER_ROOM_NODES=prod-room-1,prod-room-2
```

房间主机示例：

```dotenv
DAER_SERVICES=room
DAER_ROOM_NODE_ID=prod-room-1
DAER_ROOM_ADMIN_ADVERTISE_ADDR=10.0.1.11:18100
DAER_ROOM_NODES=prod-room-1,prod-room-2
```

第二台接入/房间主机必须使用不同节点 ID。`DAER_ADMIN_ADVERTISE_ADDR` 是聚合 Admin 实际访问的私网地址；`DAER_ADMIN_ADDR` 由 Compose 固定为容器监听地址，不能再把 `0.0.0.0` 广播到集群。

所有正式主机必须使用相同的镜像版本、MySQL/Redis、`DAER_CLUSTER_SECRET` 和 `DAER_ADMIN_TOKEN`，并使用 COS 保存语音和素材。数据库账号应按最小权限分配，不必给应用 root 账号。

### 发布与回滚顺序

1. 发布前备份数据库，确认新旧版本数据库结构兼容；当前服务启动会执行 `ensureSchema`，回滚镜像不等于回滚数据库。
2. 用新镜像完整部署测试服，完成登录、建房、三人行牌、结算、断线重连和语音回调验证。
3. 正式环境先逐台更新 meta/gateway，再逐台更新 room，最后更新 admin。 gateway 重启会导致其连接重连；room 重启会经历快照恢复，不承诺无感发布。
4. 每台执行 `./scripts/deploy-docker.sh prod up`，等待健康后再操作下一台。
5. 异常时把 `DAER_IMAGE` 改回上一版本并执行 `prod up`。若数据库结构不兼容，停止回滚并按备份/前向修复预案处理。

`prod down` 不需要在日常发布中使用，也不应对数据库卷执行 `down -v`。

## 7. 配置与密钥管理

- 版本库只提交 `deploy/env/*.example`；真实文件放在 `.deploy/` 并设为仅当前用户可读写。
- 本地、测试、正式分别使用独立数据库、Redis、JWT、Admin、集群和签名密钥。
- 密钥可分别执行 `openssl rand -hex 32` 生成。数据库密码同样建议使用随机 hex，避免 `@`、`:`、`/`、`#` 等字符同时影响 DSN 和环境文件解析；`DAER_DATABASE_URL` 中填写同一个 hex 密码。
- 测试/正式配置检查会拒绝占位值、`latest`、模拟支付和全 Origin 放行；设备登录只允许在测试环境开启并给出警告，正式环境强制禁止；正式还强制 COS。
- 构建上下文已经排除 `.env`、`.deploy`、`secrets`、`run` 和 `build`，但仍应避免在 Dockerfile 中写入任何密钥。
- `logs` 和 `ps` 可用于日常检查，不要把完整环境文件、Compose 全量配置或密钥粘贴到公开故障单。

## 8. 本地文件清理

```powershell
# 默认只列出文件，不删除
powershell -File scripts/clean-local.ps1

# 确认后清理；保留活跃进程文件、Nginx 工具和业务数据
powershell -File scripts/clean-local.ps1 -Apply
```

清理范围是未被运行进程占用的 `build/` 旧二进制和日志、`run/tools/*.zip`、超过 7 天的运行日志。`run/voice`、`run/media`、密钥、数据库卷、压测报告和源码均不属于缓存，不自动删除。调整日志保留天数可用 `-LogOlderThanDays 30`。

## 9. 上线前必须完成的验证

- `go test ./...`、`go vet ./...`、Docker 镜像构建通过；
- `local/test/prod` 配置分别执行 `check`；
- 测试服 HTTPS/WSS、证书续期、微信登录与语音回调可用；
- 正式 CLB 健康检查只摘除异常 meta/gateway，不暴露 room/admin；
- 任意 gateway 停止后客户端可重连，任意 room 停止后房间可从快照恢复；
- Admin 的节点列表中所有地址均为正确私网地址，无 `0.0.0.0` 或容器回环地址；
- MySQL/Redis 备份可恢复，监控覆盖 CPU、内存、磁盘、连接数、房间数和 Redis 写入失败。
