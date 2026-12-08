# 腾讯云 CLS 日志接入与告警方案

本文档适用于纯 CVM 部署（meta / gateway / room / admin 多进程 + nginx + Docker 依赖），
采用腾讯云日志服务 CLS 完成日志采集、检索、仪表盘与告警。

- 采集端：LogListener（CVM 安装）
- 存储与检索：CLS 日志集 / 日志主题 / 索引
- 可视化：CLS 仪表盘
- 告警：CLS 告警策略 + 通知渠道组（企业微信 / 短信 / Webhook）
- 长期归档：日志沉降低频存储，或投递 COS

> 默认地域 `ap-guangzhou`，日志目录 `/data/daer/run/logs`，按实际部署替换。

## 1. 现状与字段约定

应用日志由 `internal/logging` 统一构造，JSON 输出到 stdout，
`scripts/stack-up.sh` 以追加方式写入 `run/logs/<进程名>.log`，
`scripts/rotate-logs.sh` 按大小做 copytruncate 轮转。

固定字段：

| 字段 | 说明 |
|---|---|
| `time` | RFC3339 时间 |
| `level` | DEBUG / INFO / WARN / ERROR |
| `msg` | 日志消息 |
| `service` | meta / gateway / room / admin |
| `env` | `DAER_ENV`，默认 dev |
| `node_id` | 实例 ID，如 meta-1、gw-1、room-2 |
| `version` | 构建版本（git 短哈希） |

常用业务字段：

| 字段 | 说明 |
|---|---|
| `req_id` | meta 为 `X-Request-ID`；gateway 为上行帧 Seq |
| `room_id` / `round_id` | 房间与牌局 |
| `user_id` / `session_id` / `conn_id` | 用户与会话 |
| `alert_kind` | 应用侧告警类型：`room_panic` / `forward_failed` / `queue_drop` |
| `error` | 错误链 |
| `duration_ms` | 请求耗时 |
| `status` / `path` / `method` / `ip` | meta 访问日志 |

应用侧已内置三类关键告警，通过 `alert.Notifier` 写 Error 日志
（配置了 `DAER_ALERT_WEBHOOK` 时同时推送 webhook）。CLS 只负责检索与通知。

## 2. 前置准备

### 2.1 开通与权限

1. 开通日志服务 CLS。
2. 创建子账号，仅授予日志采集权限，不要使用主账号密钥：

```json
{
  "version": "2.0",
  "statement": [
    {
      "effect": "allow",
      "action": ["cls:pushLog", "cls:agentHeartBeat", "cls:getConfig"],
      "resource": "*"
    }
  ]
}
```

3. 运维机安装 tccli 并配置该子账号：

```bash
pip3 install tccli
tccli configure   # SecretId / SecretKey / region=ap-guangzhou
export REGION=ap-guangzhou
```

### 2.2 网络检查

在每台 CVM 上确认可访问 CLS 内网域名：

```bash
ping -c 2 ap-guangzhou.cls.tencentyun.com
```

出站需放通 TCP 80（或启用 HTTPS 时的 443）。

## 3. 创建日志集、主题与索引

> 顺序必须是“先建索引，再采集”。索引只对配置之后新写入的日志生效。

```bash
# 3.1 创建日志集
tccli cls CreateLogset --region "$REGION" --LogsetName daer-prod

# 3.2 创建日志主题：热存 7 天，总保留 30 天，之后自动转低频存储
tccli cls CreateTopic --region "$REGION" \
  --LogsetId "<LogsetId>" \
  --TopicName daer-app \
  --Period 30 \
  --StorageType hot \
  --HotPeriod 7 \
  --AutoSplit true \
  --MaxSplitPartitions 10
```

记录返回的 `TopicId`：

```bash
export TOPIC_ID=<TopicId>
```

### 3.3 索引规则

```bash
cat >/tmp/cls-index.json <<'JSON'
{
  "FullText": {
    "CaseSensitive": false,
    "Tokenizer": "@&?|#()='\",;:<>[]{}/ \n\t\r\\"
  },
  "KeyValue": {
    "CaseSensitive": false,
    "KeyValues": [
      {"Key": "level",      "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "service",    "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "env",        "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "node_id",    "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "version",    "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "req_id",     "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "room_id",    "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "user_id",    "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "session_id", "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "alert_kind", "Value": {"Type": "text", "Tokenizer": "", "SqlFlag": true}},
      {"Key": "msg",        "Value": {"Type": "text", "Tokenizer": "@&?|#()='\",;:<>[]{}/ \n\t\r\\", "SqlFlag": true}},
      {"Key": "error",      "Value": {"Type": "text", "Tokenizer": "@&?|#()='\",;:<>[]{}/ \n\t\r\\", "SqlFlag": true}}
    ]
  }
}
JSON

tccli cls CreateIndex --region "$REGION" \
  --TopicId "$TOPIC_ID" \
  --Status true \
  --IncludeInternalFields true \
  --Rule "$(cat /tmp/cls-index.json)"
```

说明：

- 若报 `SqlFlag` 不支持，把仅用于过滤的字段（`service/env/node_id/version/req_id/room_id/user_id/session_id/alert_kind`）改为 `SqlFlag: false`，检索不受影响。
- 索引字段越多费用越高，以上为排障必需集合；`duration_ms/status/path` 等按需再加。

## 4. 机器组与 LogListener

### 4.1 创建机器组

控制台：**日志服务 → 机器组管理 → 新建机器组**，类型选“IP 地址”，
每行填一台 CVM 的内网 IP，名称 `daer-cvm`。

CLI 方式：

```bash
tccli cls CreateMachineGroup --region "$REGION" \
  --GroupName daer-cvm \
  --MachineGroupType '{"Type":"ip","Values":["10.0.0.11","10.0.0.12","10.0.0.13","10.0.0.14"]}'
```

### 4.2 在每台 CVM 安装并启动 LogListener

```bash
export REGION=ap-guangzhou
export SECRET_ID=<子账号SecretId>
export SECRET_KEY=<子账号SecretKey>

wget https://mirrors.tencentyun.com/install/cls/script/loglistener/loglistener_operator
chmod u+x loglistener_operator

sudo ./loglistener_operator install -s "$SECRET_ID" -k "$SECRET_KEY" -r "$REGION"
sudo systemctl enable --now loglistener
sudo systemctl status loglistener --no-pager
```

安装后回到控制台机器组页面，状态应为“正常”。ARM 架构由安装脚本自动选择对应包。

## 5. 配置采集

控制台：**日志服务 → 日志主题 → daer-app → 采集配置 → 新建采集配置**。

| 配置项 | 值 |
|---|---|
| 绑定机器组 | `daer-cvm` |
| 采集路径（目录前缀） | `/data/daer/run/logs` |
| 采集路径（文件名） | `*.log` |
| 解析模式 | `JSON` |
| 时间字段 | 留空（使用采集时间）或选择 `time` |
| 采集时间 | 从新写入开始 |

说明：

- 应用日志为单行 JSON，JSON 模式会自动展开 `service/level/req_id/room_id` 等字段，与索引对应。
- `time` 为 RFC3339 带纳秒格式，若控制台时间解析不匹配，直接使用采集时间即可，对排障影响很小。
- nginx 日志建议单独建 `daer-nginx` 主题，使用全文模式采集，避免与业务 JSON 混在一起。

## 6. 采集验证

先在 CVM 制造日志（访问健康检查、登录一次），再执行：

```bash
NOW=$(date +%s%3N)
tccli cls SearchLog --region "$REGION" --TopicId "$TOPIC_ID" \
  --From $((NOW - 3600000)) --To "$NOW" \
  --Query 'service:meta' --Limit 5
```

控制台检索分析页依次验证：

```sql
service:meta
level:ERROR
msg:"room created"
req_id:*
```

能查到结果即采集链路正常。

## 7. 仪表盘

**日志服务 → 仪表盘 → 新建**，按下表添加图表：

| 图表 | 查询语句 |
|---|---|
| 各服务日志量 | `* \| select service, count(*) as c group by service order by c desc` |
| 错误趋势 | `level:ERROR \| select count(*) as err, time_series(__TIMESTAMP__, '1m', '%Y-%m-%d %H:%i:%s', '0') as t group by t order by t limit 1000` |
| Top 错误消息 | `level:ERROR \| select msg, count(*) as c group by msg order by c desc limit 10` |
| 登录成功/失败 | `msg:"wechat login" or msg:"device login" or msg:"wechat login failed" or msg:"device login failed" \| select msg, count(*) as c group by msg` |
| 建房/开局 | `msg:"room created" or msg:"round finished" \| select msg, count(*) as c group by msg` |
| 进程告警事件 | `alert_kind:* \| select alert_kind, count(*) as c group by alert_kind` |
| 转发失败/队列丢弃 | `alert_kind:"forward_failed" or alert_kind:"queue_drop" \| select count(*) as c, time_series(__TIMESTAMP__, '1m', '%Y-%m-%d %H:%i:%s', '0') as t group by t order by t limit 1000` |

## 8. 告警策略

### 8.1 通知渠道组

**监控告警 → 通知渠道组 → 新建**，加入企业微信机器人；紧急级别再叠加短信或电话。

自定义通知内容示例：

```
告警：{{.Alarm}}
条件：{{.Condition}}
时间：{{.StartTime}}
最近日志：{{index .QueryLog 0}}
```

### 8.2 告警规则

**监控告警 → 告警策略 → 新建**，监控对象统一选 `daer-app`。

| 告警名称 | 执行语句 | 时间范围/周期 | 触发条件 | 级别 | 持续周期 |
|---|---|---|---|---|---|
| daer-错误日志突增 | `level:ERROR \| select count(*) as err_cnt` | 最近 5 分钟 / 每 1 分钟 | `$1.err_cnt > 20` | 警告 | 2 |
| daer-进程告警事件 | `alert_kind:* \| select alert_kind, count(*) as c group by alert_kind` | 最近 5 分钟 / 每 1 分钟 | `$1.c > 0`，分组字段 `alert_kind` | 紧急 | 1 |
| daer-登录失败过多 | `msg:"wechat login failed" or msg:"device login failed" \| select count(*) as fail_cnt` | 最近 5 分钟 / 每 1 分钟 | `$1.fail_cnt > 10` | 警告 | 2 |
| daer-房间 panic | `alert_kind:"room_panic" \| select count(*) as c` | 最近 5 分钟 / 每 1 分钟 | `$1.c > 0` | 紧急 | 1 |
| daer-网关转发异常 | `alert_kind:"forward_failed" or alert_kind:"queue_drop" \| select count(*) as c` | 最近 5 分钟 / 每 1 分钟 | `$1.c > 5` | 警告 | 2 |

说明：

- 三类 `alert_kind` 由应用侧 `alert.Notifier` 写入，CLS 只做检索与通知，无需改代码。
- “进程告警事件”开启分组触发，可直接区分 `room_panic` / `forward_failed` / `queue_drop`，避免告警风暴。
- 告警恢复也会发送通知；如嫌频繁，把持续周期调到 2~3 个周期。

## 9. 费用与上线顺序

上线顺序：

1. 创建日志集与日志主题
2. 配置索引
3. 安装 LogListener
4. 创建机器组并绑定采集配置
5. 验证检索
6. 创建仪表盘与告警策略

成本控制：

- 热存 7 天 + 总保留 30 天，覆盖绝大多数排障；更长期使用日志沉降或投递 COS。
- 只对必要字段建键值索引，避免为低价值字段付索引费用。
- LogListener 使用仅含 `pushLog/agentHeartBeat/getConfig` 权限的子账号密钥。
- 排障时临时将 CVM 的 `LOG_LEVEL` 调为 `debug` 并重启对应进程，结束后调回 `info`。

## 10. 常用排障检索

```sql
-- 按请求 ID 串起 meta → gateway → room
req_id:"<request-id>"

-- 某房间最近事件
room_id:"491873"

-- 某用户会话
user_id:"<user-id>" and level:ERROR

-- 三类线上告警
alert_kind:*

-- 某节点错误
node_id:"room-2" and level:ERROR

-- 转发失败明细
alert_kind:"forward_failed" | select time, target, session_id, error order by time desc limit 20
```
