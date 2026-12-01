# daer_code

基于 [Nakama](https://github.com/heroiclabs/nakama) 的泸州大贰棋牌游戏后端，以 Go 插件（`.so`）形式运行；PostgreSQL 负责持久化，Redis 负责房间号映射等缓存。

## 项目结构

```
daer_code/
├── cmd/                    # 插件入口，InitModule
├── internal/               # 私有业务代码
│   ├── apperr/             # 业务错误码
│   ├── codec/              # RPC payload 的 Base64 + Protobuf 编解码
│   ├── match/              # 权威对局状态机（房间/准备/开局）
│   ├── rpc/                # 对外 RPC 接口
│   ├── service/            # 业务逻辑层
│   ├── token/              # Nakama 会话 token 解析
│   ├── hook/               # 生命周期钩子（待实现）
│   └── wechat/             # 微信小程序服务端接口客户端
├── pkg/                    # 可复用公共库
│   ├── model/              # 数据模型
│   ├── cache/              # Redis 封装（房间号映射）
│   └── database/           # PostgreSQL DAO（待实现）
├── api/                    # 生成的 Protobuf Go 代码
│   └── proto/              # Protobuf 协议定义
├── configs/                # 环境变量示例
├── scripts/                # 构建脚本
├── docs/                   # 接口文档
├── docker-compose.yml
├── go.mod
└── go.sum
```

## 快速开始

```bash
cp configs/.env.example .env   # 填写 WECHAT_APP_ID / WECHAT_APP_SECRET
docker compose up -d --build
```

## 本地编译插件

```bash
./scripts/build_plugin.sh
```

## 接口文档

见 [docs/api.md](docs/api.md)。
