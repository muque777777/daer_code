# daer_code

基于 [Nakama](https://github.com/heroiclabs/nakama) 的泸州大贰棋牌游戏后端，以 Go 插件（`.so`）形式运行；PostgreSQL 负责持久化，Redis 负责房间号映射等缓存。

## 项目结构

```
daer_code/
├── cmd/                    # 插件入口，InitModule
├── internal/               # 私有业务代码
│   ├── apperr/             # 业务错误码
│   ├── codec/              # RPC payload 的 Base64 + Protobuf 编解码
│   ├── game/               # 牌局引擎（发牌/行牌/算分）
│   ├── match/              # 权威对局状态机（房间/准备/开局）
│   ├── payment/            # 微信支付 v3 客户端
│   ├── protoconv/          # 内部类型与 proto 转换
│   ├── room/               # 房间号与状态辅助
│   ├── rpc/                # 对外 RPC 接口
│   ├── service/            # 业务逻辑层
│   ├── token/              # Nakama 会话 token 解析
│   ├── hook/               # 生命周期钩子（预留）
│   └── wechat/             # 微信小程序服务端接口客户端
├── pkg/                    # 可复用公共库
│   ├── model/              # 数据模型
│   ├── cache/              # Redis 封装（房间号映射）
│   └── database/           # PostgreSQL DAO 与迁移
├── api/                    # 生成的 Protobuf Go 代码
│   └── proto/              # Protobuf 协议定义
├── configs/                # 环境变量示例
├── secrets/                # 微信支付私钥/证书（本地，已 gitignore）
├── scripts/                # 构建脚本
├── docs/                   # 接口文档
├── docker-compose.yml
├── go.mod
└── go.sum
```

## 快速开始

```bash
cp configs/.env.example .env   # 填写 WECHAT_APP_ID / WECHAT_APP_SECRET；支付配置见 docs/api.md 第 8 节
docker compose up -d --build
```

> 生产部署必须修改 `.env` 中的默认密码与 `NAKAMA_SERVER_KEY`；微信支付私钥/平台证书放入
> `secrets/wechatpay/`，该目录已加入 `.gitignore`，请勿提交真实密钥。

## 本地编译插件

```bash
./scripts/build_plugin.sh
```

## 接口文档

见 [docs/api.md](docs/api.md)。
