# 泸州大贰 后端接口文档（已废弃）

> **本文件描述的是旧 Nakama 插件版本接口，代码与依赖均已移除，仅作历史参考。**
> 当前后端协议请见 [protocol.md](protocol.md)。
>
> 版本：v2.10
> 更新日期：2026-12-05
> 协议：Protobuf（旧版运行在 Nakama Runtime RPC 之上）
> 适用端：微信小程序

---

## 1. 基础信息

| 项目 | 值 |
| --- | --- |
| API / WebSocket | `http://<host>:7350` |
| gRPC | `<host>:7349` |
| Nakama 控制台 | `http://<host>:7351` |
| Prometheus 指标 | `http://<host>:9100` |
| RPC 路径 | `POST /v2/rpc/{rpc_id}` |
| 服务端密钥 | 默认 `defaultkey`，由环境变量 `NAKAMA_SERVER_KEY` 配置；生产环境必须修改，并同步更新客户端 |

> 小程序正式环境要求请求域名使用 HTTPS，并在微信公众平台配置 request/socket 合法域名；本地开发可在开发者工具中关闭域名校验。

Nakama 的 RPC 请求体只能是字符串，因此本项目的 protobuf 消息按以下方式传输：

1. 客户端用 protobuf 序列化请求消息，得到二进制 `bytes`；
2. 对 `bytes` 做 **标准 Base64** 编码，得到字符串，作为 RPC payload；
3. 服务端返回的也是 Base64 字符串，客户端 Base64 解码后再用 protobuf 反序列化。

兼容带/不带 padding 的标准 Base64 和 URL-safe Base64，推荐统一使用带 padding 的标准 Base64。

### 1.1 术语

| 术语 | 含义 |
| --- | --- |
| 局（round） | 从发牌开始到胡牌或黄牌结束的一次完整行牌，对应唯一的 `round_id`，也是牌局历史的最小记录单位。 |
| 场（session） | 房间创建时由 `rounds` 设定的一组局；打满设定的局数即一场结束，服务端广播场结算（`session_result`）并落库，房间随后回到 `waiting` 准备阶段。 |
| 局间准备 | 每一局结束后房间进入 `between_rounds`，所有玩家需重新准备（可随时取消）才能开启本场下一局。 |
| 房间（room） | 可连续进行多场：一场结束后保留在场玩家，重新准备即可开始下一场；最近一场场结算保留到下一场开始，供重连与回看。 |
| 提前结束 | 一场因 30 分钟无行动自动解散或房主主动解散而未打满设定局数时，视为该场提前结束，仍计为一场；其中已结束的局照常进入历史。解散时若仍有牌局在行牌中，该局会以 `reason=aborted` 落库（不计得失分），避免行牌记录丢失。 |

> 接口字段 `round`、`current_round`、`round_id` 均指“局”；`rounds` 指“一场设定的局数”；`total_deltas` / `match_total_deltas` 为“本场累计净得分”。

---

## 2. 登录注册流程

小程序端没有独立"注册"接口：**首次微信登录即自动注册**，通过响应中的 `created` 字段区分。

```
wx.login()
   │  得到临时 code
   ▼
POST /v2/rpc/auth_wechat_login  (免登录，HTTP)
   │  payload = base64(protobuf WechatLoginRequest)
   ▼
服务端 code2session -> openid
   │
   ├─ 首次 openid：创建 Nakama 账号（注册），created = true
   └─ 已存在 openid：直接登录，created = false
   ▼
返回 token / refresh_token / need_profile
   │
   ├─ need_profile = true  -> 前端补充昵称/头像后调用 user_update_profile
   └─ need_profile = false -> 进入游戏
   ▼
后续请求携带 token（HTTP Bearer 或 WebSocket 认证）
```

要点：

- `token` 是 Nakama 会话 JWT，默认有效期 7200 秒（可通过环境变量 `NAKAMA_SESSION_TOKEN_EXPIRY_SEC` 调整）；
- `token` 过期后用 `refresh_token` 调用 Nakama 内置刷新接口，无需自定义 RPC；
- 服务端只会把微信 `session_key` 保存在账号私有存储中，不会下发给客户端；
- 同一 openid 始终映射到同一 Nakama 账号。

---

## 3. 接口列表

| RPC ID | 说明 | 需要登录 |
| --- | --- | --- |
| `daer_health` | 健康检查，验证插件已加载 | 否 |
| `auth_wechat_login` | 微信登录 / 自动注册 | 否 |
| `user_update_profile` | 更新昵称、头像 | 是 |
| `user_get_profile` | 查询当前用户资料 | 是 |
| `room_create` | 创建房间，生成 6 位房间号 | 是 |
| `room_join` | 通过房间号查找房间，获取 match_id | 是 |
| `room_dissolve` | 房主主动解散房间 | 是 |
| `game_history_list` | 分页查询当前用户的牌局历史 | 是 |
| `game_history_get` | 查询单局结算与完整行牌记录 | 是 |
| `game_history_session_list` | 分页查询当前用户的场历史（一场 = 房间内打满设定局数的一段牌局） | 是 |
| `game_history_session_get` | 查询单场汇总、参与者战绩与所属各局摘要 | 是 |
| `competition_create` | 创建比赛，拥有者自动成为成员 | 是 |
| `competition_end` | 拥有者结束比赛（仅标记，不删除数据） | 是 |
| `competition_apply` | 申请加入比赛 | 是 |
| `competition_review` | 拥有者同意/拒绝加入申请 | 是 |
| `competition_leave` | 成员主动退出比赛 | 是 |
| `competition_remove_member` | 拥有者移除成员 | 是 |
| `competition_list` | 查询当前用户可见的比赛 | 是 |
| `competition_detail` | 查询比赛详情与成员/待审批 | 是 |
| `competition_leaderboard` | 拥有者按时间段查询比赛排行榜 | 是 |
| `shop_wallet_get` | 查询钻石余额与最近流水 | 是 |
| `shop_products_list` | 查询上架商品（一期为充值档位） | 是 |
| `shop_recharge_create` | 创建充值订单，返回小程序支付参数 | 是 |
| `shop_recharge_get` | 查询单笔充值订单状态 | 是 |
| `shop_recharge_list` | 分页查询我的充值记录 | 是 |
| `shop_items_list` | 查询我的道具背包 | 是 |
| `shop_item_purchase` | 使用钻石购买道具 | 是 |

支付异步回调不是 RPC，而是公开 HTTP 接口：`POST /daer/pay/notify`（仅微信支付服务端调用）。

WebSocket 传输层帧与业务 opCode 不在上表内，完整清单见 [5.5 消息类型与服务端处理规则](#55-消息类型与服务端处理规则)。

Proto 定义文件：

- [`api/proto/common.proto`](../api/proto/common.proto)
- [`api/proto/auth.proto`](../api/proto/auth.proto)
- [`api/proto/room.proto`](../api/proto/room.proto)
- [`api/proto/game.proto`](../api/proto/game.proto)
- [`api/proto/history.proto`](../api/proto/history.proto)
- [`api/proto/competition.proto`](../api/proto/competition.proto)
- [`api/proto/shop.proto`](../api/proto/shop.proto)
- [`api/proto/nakama.proto`](../api/proto/nakama.proto)：Nakama 原生 HTTP 认证/会话与 WebSocket 传输层帧

重新生成 Go 代码：

```bash
cd daer_code
protoc --go_out=. --go_opt=module=github.com/muque777777/daer_code api/proto/common.proto api/proto/auth.proto api/proto/room.proto api/proto/game.proto api/proto/history.proto api/proto/competition.proto api/proto/shop.proto api/proto/nakama.proto
```

---

## 4. 接口详情

### 4.1 daer_health

健康检查。payload 可为空字符串。

**请求：HealthRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| - | - | - | 无字段 |

**响应：HealthResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `status` | string | 固定 `ok` |
| `service` | string | 固定 `daer_code` |

```proto
message HealthRequest {}

message HealthResponse {
  string status = 1;
  string service = 2;
}
```

---

### 4.2 auth_wechat_login

微信小程序登录 / 自动注册。**必须走 HTTP RPC**，因为此时还没有会话，无法使用 WebSocket RPC。

**请求：WechatLoginRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `code` | string | 是 | `wx.login()` 返回的临时登录凭证，一次性使用 |
| `nickname` | string | 否 | 可选。首次登录直接携带昵称，可免去后续补资料步骤 |
| `avatar_url` | string | 否 | 可选。头像 URL，最长 512 字节 |

```proto
message WechatLoginRequest {
  string code = 1;
  string nickname = 2;
  string avatar_url = 3;
}
```

**响应：WechatLoginResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | string | Nakama 用户 ID（UUID） |
| `username` | string | Nakama 用户名，可能为空 |
| `token` | string | 会话 JWT，用于后续 HTTP / WebSocket 认证 |
| `refresh_token` | string | 刷新 token |
| `created` | bool | `true` 表示本次为首次登录并自动注册 |
| `need_profile` | bool | `true` 表示还需前端补充昵称/头像 |

```proto
message WechatLoginResponse {
  string user_id = 1;
  string username = 2;
  string token = 3;
  string refresh_token = 4;
  bool created = 5;
  bool need_profile = 6;
}
```

**服务端行为**

1. 调用微信 `jscode2session` 换取 `openid` / `session_key` / `unionid`；
2. 使用 `wx_<openid>` 作为 Nakama Custom 认证 ID 登录，不存在则创建；
3. 将 `session_key` 等敏感信息写入账号私有存储 `wechat/session`（客户端不可读）；
4. 若请求携带了合法昵称，则同步写入 `profile/self` 并返回 `need_profile=false`。

---

### 4.3 user_update_profile

更新当前登录用户的昵称与头像。需要携带会话。

**请求：UpdateProfileRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `nickname` | string | 是 | 昵称，1-32 个字符（按 Unicode 字符计） |
| `avatar_url` | string | 否 | 头像 URL，最长 512 字节 |

**响应：UpdateProfileResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `need_profile` | bool | 完成后固定为 `false` |

```proto
message UpdateProfileRequest {
  string nickname = 1;
  string avatar_url = 2;
}

message UpdateProfileResponse {
  bool need_profile = 1;
}
```

**服务端行为**：写入账号私有存储 `profile/self`，并同步到账号 `display_name` / `avatar_url` 供控制台查看。同步失败不影响资料写入，仅记录日志。

---

### 4.4 user_get_profile

查询当前登录用户资料。需要携带会话。

**请求：GetProfileRequest**（payload 可为空）

**响应：GetProfileResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | string | 用户 ID |
| `username` | string | Nakama 用户名，可能为空 |
| `nickname` | string | 昵称，未设置时为空 |
| `avatar_url` | string | 头像 URL |
| `need_profile` | bool | `true` 表示尚未设置昵称 |

```proto
message GetProfileRequest {}

message GetProfileResponse {
  string user_id = 1;
  string username = 2;
  string nickname = 3;
  string avatar_url = 4;
  bool need_profile = 5;
}
```

---

### 4.5 room_create

创建房间并生成 6 位数字房间号。需要登录。

**请求：CreateRoomRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `game_mode` | string | 否 | 玩法标识，默认 `classic` |
| `rounds` | int32 | 否 | 一场设定的局数，默认 `1`；大于 1 时同一场内连续进行多局，打满后统一结算本场总分 |
| `rules` | GameRuleConfig | 否 | 计分规则，不传则使用默认规则 |
| `competition_id` | string | 否 | 可选，房间归属的比赛 ID；创建者必须是该比赛的有效成员，否则返回 `COMPETITION_MEMBER_REQUIRED` |

**计分规则 GameRuleConfig**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `base_mode` | BaseMode | `1` 加底 / `2` 不加底 |
| `base_score` | int32 | 泸州为底分阶梯起始值：不加底 2、加底 3（不可单独选择）；兴文为方案首档 2/5/10 |
| `score_cap` | int32 | 封顶颗数 48/96/128/256/280 |
| `qia_luan_mode` | QiaLuanMode | `1` 默认(2/2)、`2` 恰五乱六(5/6)、`3` 恰八乱八(8/8)、`4` 恰八乱十(8/10) |
| `bottom_reveal` | BottomReveal | 红底与堂底归共用的底牌翻开时机：`1` 开局翻、`2` 结束翻；开启任一玩法时必须为 1/2，否则为 0（泸州/兴文均适用） |
| `self_draw_double` | bool | 特殊玩法 1：自摸翻倍 |
| `discard_pay_all` | bool | 特殊玩法 2：放炮包赔 |
| `special_plays` | repeated SpecialPlay | 特殊玩法 3～13、15～18；泸州独立水上漂为 18，兴文水上漂沿用合并开关 7。无限归 17 是归 4 的延伸子选项，旧配置只有 17 时服务端自动补 4；两者同时开启只按无限归计分 |
| `max_players` | int32 | 房间人数，属于开局配置；支持 `2`、`3`、`4`，传 `0` 按 3 处理；2 人与 4 人（轮庄）仅普通建房可选，匹配与比赛固定 3 人 |

标准建房面板中，两地均可选归、红堂底、圈和二维码；红堂底一次提交 `10` 与 `11`，并共用 `bottom_reveal`。兴文另可选无限归、查叫及四项合并开关 7，泸州另可选三拢四坎、三招胡、黑摆、空中飞 7 和水上漂 18。泸州查叫仅自动判下叫且不赔付，海底捞/海底炮固定启用；兴文查叫赔付由 16 控制。昆四番 9、血战 13、整胡翻倍 15 不在标准面板展示，协议与引擎继续兼容旧房配置。

**响应：CreateRoomResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `room_id` | string | 6 位数字房间号，其他玩家凭此加入 |
| `match_id` | string | Nakama match ID，所有玩家用其加入 WebSocket 对局 |
| `game_mode` | string | 玩法标识 |
| `max_players` | int32 | 房间最大人数，来自 `rules.max_players` |
| `status` | string | 房间状态，创建后为 `waiting` |
| `rules` | GameRuleConfig | 本房间实际生效的规则 |
| `competition_id` | string | 所属比赛 ID，空表示不归属比赛 |

字段与 `JoinRoomResponse` 完全一致，客户端可复用同一套进房逻辑。

```proto
enum BaseMode {
  BASE_MODE_UNSPECIFIED = 0;
  BASE_MODE_ADD = 1;
  BASE_MODE_PLAIN = 2;
}

enum QiaLuanMode {
  QIA_LUAN_UNSPECIFIED = 0;
  QIA_LUAN_DEFAULT = 1;
  QIA_LUAN_5_6 = 2;
  QIA_LUAN_8_8 = 3;
  QIA_LUAN_8_10 = 4;
}

message GameRuleConfig {
  BaseMode base_mode = 1;
  int32 base_score = 2; // 泸州：阶梯起始值（不加底 2、加底 3）；兴文：方案首档
  int32 score_cap = 3;
  QiaLuanMode qia_luan_mode = 4;
  bool self_draw_double = 5;
  bool discard_pay_all = 6;
  repeated SpecialPlay special_plays = 7; // 枚举值 3～13、15～18
  int32 max_players = 8; // 房间人数，属于开局配置；支持 2/3/4，传 0 按 3 处理
  Region region = 9;
  BottomReveal bottom_reveal = 10; // 红底/堂底归共用的底牌翻开时机
}

message CreateRoomRequest {
  reserved 1, 3; // 1: 原 max_players；3: 原 base_score（统一用 rules.base_score）
  string game_mode = 2;
  int32 rounds = 4;
  GameRuleConfig rules = 5;
  string competition_id = 6; // 可选，归属比赛 ID
}

message CreateRoomResponse {
  string room_id = 1;
  string match_id = 2;
  string game_mode = 3;
  int32 max_players = 4;
  string status = 5;
  GameRuleConfig rules = 6;
  string competition_id = 7;
}
```

**服务端行为**

1. 以 `SETNX` 方式在 Redis 预留 6 位房间号（TTL 24 小时，冲突时重试）；
2. 调用 Nakama `MatchCreate` 创建 `daer_room` 权威对局；
3. 把房间号与 match ID 的映射写入 Redis；
4. 创建者同样需要用返回的 `match_id` 加入 WebSocket 对局。

> 一场多局：`rounds > 1` 时，每局结束后房间进入 `between_rounds`，服务端先广播结束态 `GameState`（phase=finished，含所有人手牌）再广播本局结算（`GAME_RESULT`），随后将所有玩家准备状态置为 `false`；所有玩家重新准备后自动开启下一局（重新洗牌发牌，庄家按上一局结算的 `next_dealer_seat` 顺延/连庄），`GameResult.match_total_deltas` 给出本场累计得分；打满 `rounds` 局后广播 `final_round=true`，本场结束，随后清空本场局数与累计分并回到 `waiting` 准备阶段，玩家重新准备即可在同一房间开始下一场。局间在场玩家少于房间人数（`max_players`，2/3/4）时本场暂停：保留场次序号与累计分，房间回到 `waiting`，缺员补回后继续本场；30 分钟无行动则自动解散。

> 二人房（`max_players=2`）：每人 20 张、牌墙 40 张，庄家声明阶段补第 21 张后为 21/20/39；唯一对手同时是下家与上家，其舍牌始终可吃；结算不设底家，自摸由唯一对手付、点炮由放炮者付。二人房不应用后台按三家 20 张排列的固定手牌测试发牌，自动回退随机发牌。

> 四人轮庄房（`max_players=4`，仅普通建房）：每局庄家、下家、上家上桌，庄家对家轮空；上桌三家仍按每人 20 张、牌墙 20 张行牌，轮空者 `GameState.self_seat=-1`、无自己的 `self_hand` 与响应选项，本局未结束时仅通过私发的 `observed_hand` 查看本局庄家暗手，另外两家的暗手不下发；结算 `deltas/total_deltas` 按四位房间座位下发，泸州轮空座位为 0，兴文按醒家规则计入得分。换庄与三人房一致：庄家胡牌或荒庄庄家下叫则连庄，闲家胡牌或荒庄庄家未下叫则下家当庄（荒庄下叫由系统自动判定）；无连庄时四局跑完一圈每人各当一次庄、各轮空一次。四人房同样不应用后台固定手牌测试发牌。

---

### 4.6 room_join

通过房间号查找房间。需要登录。

**请求：JoinRoomRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `room_id` | string | 是 | 6 位数字房间号 |

**响应：JoinRoomResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `room_id` | string | 房间号 |
| `match_id` | string | 用于 WebSocket `joinMatch`；经纬度在 `joinMatch` 的 `metadata` 中携带 |
| `game_mode` | string | 玩法标识 |
| `max_players` | int32 | 房间最大人数，来自 `rules.max_players` |
| `status` | string | `waiting` / `playing` / `between_rounds` / `dissolved` |
| `rules` | GameRuleConfig | 房间计分规则 |
| `competition_id` | string | 房间所属比赛 ID，空表示不归属比赛 |

```proto
message JoinRoomRequest {
  string room_id = 1;
}

message JoinRoomResponse {
  string room_id = 1;
  string match_id = 2;
  string game_mode = 3;
  int32 max_players = 4;
  string status = 5;
  GameRuleConfig rules = 6;
  string competition_id = 7; // 房间所属比赛，空表示不归属比赛
}
```

> 房间不存在返回 `ROOM_NOT_FOUND`；Redis 异常返回 `ROOM_UNAVAILABLE`。房间已开始游戏时，新玩家的 `joinMatch` 会被拒绝。房间归属比赛时，加入者必须是该比赛的有效成员，否则返回 `COMPETITION_MEMBER_REQUIRED`；WebSocket `joinMatch` 阶段服务端还会复核一次成员资格。

---

### 4.7 room_dissolve

房主主动解散房间。需要登录。未打满设定局数时，本场视为提前结束，仍计为一场；其中已结束的局照常保留在历史中。

**请求：DissolveRoomRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `room_id` | string | 是 | 6 位数字房间号 |

**响应：DissolveRoomResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `dissolved` | bool | 解散成功为 `true` |
| `room_id` | string | 被解散的房间号 |

```proto
message DissolveRoomRequest {
  string room_id = 1;
}

message DissolveRoomResponse {
  bool dissolved = 1;
  string room_id = 2;
}
```

> 非房主调用返回 `PERMISSION_DENIED`；房间不存在或对局已结束返回 `ROOM_NOT_FOUND`。解散后服务端广播 `RoomState.status=dissolved`，并踢出房间内所有玩家。

---

### 4.8 game_history_list

分页查询当前用户参与过的牌局，按结束时间倒序。需要登录。payload 可省略（使用默认每页 20 条）。

**请求：GameHistoryListRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `limit` | int32 | 否 | 每页数量，默认 20，最大 50 |
| `cursor` | string | 否 | 上一页响应中的 `next_cursor`，首次留空；切换筛选条件时必须重置 |
| `start_ms` | int64 | 否 | 起始时间（毫秒），最早为当前时间前 30 天，超出由服务端钳制 |
| `end_ms` | int64 | 否 | 结束时间（毫秒），缺省为当前时间，未来时间由服务端钳制 |
| `competition_id` | string | 否 | 按比赛筛选；必须仍是该比赛的有效成员 |

**响应：GameHistoryListResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `rounds` | repeated GameHistoryRound | 当前页牌局摘要 |
| `next_cursor` | string | 下一页游标；为空表示没有更多 |

**GameHistoryRound 字段**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `round_id` | string | 本局唯一 ID（UUID） |
| `room_id` | string | 房间号 |
| `game_mode` | string | 玩法标识 |
| `round` / `rounds` | int32 | 本场第几局 / 本场设定的局数 |
| `reason` | string | `hu` / `draw` / `aborted`（全员掉线或房间解散导致的未完成局） |
| `winner_seat` | int32 | 胡牌座位，黄庄为 -1 |
| `my_seat` | int32 | 查看者在本局的座位 |
| `my_delta` | int32 | 查看者本局净得分 |
| `my_match_total` | int32 | 查看者截至本局的本场累计净得分 |
| `final_round` | bool | 是否为本场最后一局 |
| `finished_at` | int64 | 结束时间（Unix 秒） |
| `competition_id` | string | 所属比赛 ID，空表示不归属比赛 |

```proto
message GameHistoryListRequest {
  int32 limit = 1;
  string cursor = 2;
  int64 start_ms = 3;        // 起始时间（毫秒），最早 now-30d
  int64 end_ms = 4;          // 结束时间（毫秒），缺省 now
  string competition_id = 5; // 按比赛筛选
}

message GameHistoryListResponse {
  repeated GameHistoryRound rounds = 1;
  string next_cursor = 2;
}
```

> 游标无效返回 `INVALID_ARGUMENT`。正常结束的局进入历史；房间解散或全员掉线超时时，行牌中的局会以 `reason=aborted` 落库（不计得失分），已结束的局照常保留。
>
> 时间窗口：服务端只允许查询最近 30 天，`start_ms` 早于 30 天会被钳制、`end_ms` 晚于当前时间会被钳制；起止无效返回 `INVALID_ARGUMENT`。仅限制查询窗口，不清理历史数据。
>
> 比赛筛选：只允许筛选当前仍为有效成员（`active`）且未结束的比赛，否则返回 `COMPETITION_MEMBER_REQUIRED` 或 `COMPETITION_NOT_FOUND`；已结束、已退出、被移除的比赛不会出现在筛选选项中。

---

### 4.9 game_history_get

查询单局结算与完整行牌记录。仅该局参与者可见，非参与者返回 `ROUND_NOT_FOUND`。需要登录。

**请求：GameHistoryGetRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `round_id` | string | 是 | 本局唯一 ID |

**响应：GameHistoryGetResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `summary` | GameHistoryRound | 与列表相同的摘要 |
| `dealer_seat` | int32 | 本局庄家座位 |
| `hu_shu` | int32 | 最终胡数（黄庄为 0） |
| `special` / `bao_type` | string | 特殊胡 / 爆牌类型 |
| `started_at` | int64 | 开局时间（Unix 秒） |
| `players` | repeated GameHistoryPlayer | 各座位用户与得分 |
| `actions` | repeated GameHistoryAction | 按 `seq` 升序的完整行牌记录 |
| `deal` | GameHistoryDeal | 开局发牌记录；该局没有可用记录时不下发 |

**GameHistoryDeal**：`available` 为 `false` 表示该局没有可用的发牌记录（旧数据或非三人局）；`hands` 为三家初始手牌，按座位升序，未排序，客户端按牌面整理后展示；`wall` 为牌墙剩余 20 张，严格按摸牌顺序，`wall[0]` 先摸、最后一张为海底；`deck_hash` 为牌堆摘要。仅该局参与者可见，权限与整局详情一致。

**GameHistoryAction.type**：`start`（开局）、`draw`（摸牌/补牌）、`discard`（打牌）、`keep`（历史遗留：等价于过牌）、`quad`（招/垅）、`peng`、`zhao`、`chi`、`pass`、`hu`、`draw_result`（黄庄查叫）。`cards` 为该动作涉及的牌，`source_seat` 为碰/招/吃/胡的来源座位（无则为 -1）。

```proto
message GameHistoryGetResponse {
  GameHistoryRound summary = 1;
  int32 dealer_seat = 2;
  int32 hu_shu = 3;
  string special = 4;
  string bao_type = 5;
  int64 started_at = 6;
  repeated GameHistoryPlayer players = 7;
  repeated GameHistoryAction actions = 8;
  GameHistoryDeal deal = 9;
}

message GameHistoryDeal {
  bool available = 1;
  repeated GameHistoryHand hands = 2;
  repeated Card wall = 3;
  string deck_hash = 4;
}

message GameHistoryHand {
  int32 seat = 1;
  repeated Card cards = 2;
}
```

---

### 4.9.1 game_history_session_list

分页查询当前用户参与过的场，按结束时间倒序。参数与 `game_history_list` 一致，同样限制最近 30 天。
仅返回调用者参与的场；指定 `competition_id` 时要求调用者是该比赛的有效成员。

**请求：GameSessionListRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `limit` | int32 | 否 | 每页数量，默认 20，最大 50 |
| `cursor` | string | 否 | 上一页 `next_cursor` |
| `start_ms` / `end_ms` | int64 | 否 | 结束时间范围（Unix 毫秒） |
| `competition_id` | string | 否 | 按比赛筛选 |

**响应：GameSessionListResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `sessions` | repeated GameSessionSummary | 场摘要列表 |
| `next_cursor` | string | 下一页游标；空表示没有更多 |

**GameSessionSummary 主要字段**：`session_id`、`room_id`、`competition_id`、`game_mode`、
`rounds_total`、`completed_rounds`、`aborted`、`end_reason`、`my_seat`、`my_total`、`rank`、
`started_at`、`finished_at`。`end_reason` 取值与场结算事件一致（`completed` / `dissolved` / `voted` /
`banned` / `timeout` / `owner_offline` / `insufficient_players`）。

---

### 4.9.2 game_history_session_get

查询单场完整战绩。仅该场参与者可见，非参与者返回 `ROUND_NOT_FOUND`。

**请求：GameSessionGetRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `session_id` | string | 是 | 来自场结算事件或场历史列表 |

**响应：GameSessionGetResponse**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `summary` | GameSessionSummary | 与列表相同的摘要（含调用者本人战绩） |
| `players` | repeated GameSessionPlayer | 各座位用户、本场得分与名次 |
| `rounds` | repeated GameHistoryRound | 该场各局摘要，按局号升序 |

场记录由服务端在每场结束时异步落库（`daer_sessions` / `daer_session_players`），局记录通过
`daer_rounds.session_id` 关联；同一场重复保存按 `session_id` 幂等。

---

### 4.10 比赛 RPC

比赛用于把多个房间、多个场次的对局聚合到一起。比赛 ID 为 **6 位数字**；成员状态：

| 状态 | 含义 |
| --- | --- |
| `pending` | 已提交申请，等待拥有者审批 |
| `active` | 有效成员，可建房/进房/筛选历史 |
| `left` | 主动退出 |
| `removed` | 被拥有者移除 |
| `rejected` | 申请被拒绝 |

已结束、已退出、被移除、被拒绝的比赛对该用户不可见：不出现在比赛列表、比赛详情、建房归属下拉、历史比赛筛选中；数据库不删除记录。

**角色与权限**

- `owner`：创建者，自动成为 `active` 成员；可审批申请、移除成员、结束比赛、查看排行榜；不能退出比赛。
- `member`：审批通过的成员；可主动退出比赛。
- `applicant`：已提交申请；只能出现在比赛列表中，不能建房/进房/筛选历史。

**CompetitionSummary**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `competition_id` | string | 6 位数字比赛 ID，比赛唯一标识 |
| `owner_id` | string | 拥有者用户 ID |
| `created_at` | int64 | 创建时间（Unix 秒） |
| `my_role` | string | `owner` / `member` / `applicant` |
| `member_count` | int32 | 有效成员数 |
| `pending_count` | int32 | 待审批数，仅拥有者可见，其余为 0 |

**competition_create**

无请求字段。比赛 ID 由服务端生成（6 位数字，全局唯一），不支持名称或备注。

响应 `CreateCompetitionResponse.competition` 为新比赛的 `CompetitionSummary`（`my_role=owner`）。

**competition_end**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `competition_id` | string | 是 | 比赛 ID |

仅拥有者可操作；只写 `ended_at` 标记，不删除比赛、成员与历史数据。已结束或不存在返回 `COMPETITION_NOT_FOUND`；非拥有者返回 `COMPETITION_FORBIDDEN`。

**competition_apply**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `competition_id` | string | 是 | 比赛 ID |

已是有效成员返回 `active`；已有待审批申请返回 `pending`；其余情况创建 `pending` 申请。已结束比赛返回 `COMPETITION_NOT_FOUND`。

**competition_review**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `competition_id` | string | 是 | 比赛 ID |
| `user_id` | string | 是 | 申请人用户 ID |
| `approve` | bool | 是 | `true` 同意 / `false` 拒绝 |

仅拥有者可操作；同意后状态为 `active` 并写入 `joined_at`，拒绝后为 `rejected`。目标不是 `pending` 或比赛已结束返回 `COMPETITION_NOT_FOUND`。

**competition_leave**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `competition_id` | string | 是 | 比赛 ID |

有效成员主动退出，状态变为 `left`。拥有者不能退出（返回 `COMPETITION_FORBIDDEN`），只能结束比赛。

**competition_remove_member**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `competition_id` | string | 是 | 比赛 ID |
| `user_id` | string | 是 | 被移除成员的用户 ID |

仅拥有者可操作；不能移除自己。移除后状态为 `removed`。

**competition_list**

无请求字段。返回当前用户可见的 `CompetitionSummary` 列表（`owner` / `member` / `applicant`，仅未结束比赛）。

**competition_detail**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `competition_id` | string | 是 | 比赛 ID |

响应 `CompetitionDetail`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `summary` | CompetitionSummary | 比赛摘要 |
| `members` | repeated CompetitionMember | 有效成员（`active`） |
| `pending` | repeated CompetitionMember | 待审批申请，仅拥有者返回 |

`CompetitionMember` 字段：`user_id`、`nickname`、`status`、`joined_at`（Unix 秒，未加入为 0）。

**competition_leaderboard**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `competition_id` | string | 是 | 比赛 ID |
| `start_ms` | int64 | 否 | 起始时间（毫秒），最早为当前时间前 30 天 |
| `end_ms` | int64 | 否 | 结束时间（毫秒），缺省为当前时间 |

仅拥有者可查看；已结束比赛返回 `COMPETITION_NOT_FOUND`；非拥有者返回 `COMPETITION_FORBIDDEN`。服务端把查询窗口钳制到最近 30 天，响应返回实际生效的 `start_ms` / `end_ms`。

`CompetitionLeaderboardEntry` 按累计净得分降序（其次胜局降序、局数升序）排列：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `rank` | int32 | 名次，从 1 开始 |
| `user_id` / `nickname` | string | 成员用户 ID / 昵称 |
| `rounds` | int32 | 时间段内参与局数 |
| `wins` | int32 | 时间段内胜局数（仅 `hu` 行动计入，黄庄不计） |
| `net_score` | int32 | 时间段内累计净得分 |

```proto
message CompetitionLeaderboardRequest {
  string competition_id = 1;
  int64 start_ms = 2;
  int64 end_ms = 3;
}

message CompetitionLeaderboardResponse {
  repeated CompetitionLeaderboardEntry entries = 1;
  int64 start_ms = 2; // 实际生效的起始时间
  int64 end_ms = 3;   // 实际生效的结束时间
}
```

---

### 4.11 商城与充值 RPC

充值档位与钻石余额为人民币充值入口；道具商店使用钻石购买，购买后写入用户背包（`daer_item_orders` / `daer_user_items`）。

#### 4.11.1 shop_wallet_get

请求 `GetWalletRequest`（空消息）。

响应 `GetWalletResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `wallet.diamonds` | int64 | 当前钻石余额 |
| `wallet.total_recharged` | int64 | 累计充值获得的钻石（含赠送） |
| `recent_ledger` | DiamondLedgerEntry[] | 最近 20 条流水，字段：`ledger_id`、`delta`、`balance_after`、`reason`、`ref_id`、`created_at`（Unix 秒） |

#### 4.11.2 shop_products_list

请求 `ListShopProductsRequest`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | string | 否 | `recharge` 查充值档位，`item` 查道具；为空返回全部上架商品 |

响应 `ListShopProductsResponse.products[]`：`product_id`、`kind`、`name`、`description`、`diamonds`、`bonus_diamonds`、`price_fen`、`icon_url`、`sort_order`。

#### 4.11.3 shop_recharge_create

请求 `CreateRechargeOrderRequest`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `product_id` | string | 是 | 充值档位 ID，如 `diamond_60` |

响应 `CreateRechargeOrderResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `order_id` | string | 商户订单号，后续查询/对账使用 |
| `status` | string | `created` 待支付；`paid` 已支付（mock 时直接返回） |
| `diamonds` | int64 | 基础钻石 |
| `bonus_diamonds` | int64 | 赠送钻石 |
| `amount_fen` | int64 | 应付金额（分），由服务端商品配置决定，客户端不可指定 |
| `mock` | bool | `true` 表示本地 mock 支付已直接入账，仅开发环境 |
| `pay_params` | PayParams | 小程序支付参数：`time_stamp`、`nonce_str`、`package`、`sign_type`、`pay_sign` |

支付流程：

```
客户端                        服务端                        微信支付
  │ shop_recharge_create        │                              │
  │────────────────────────────>│ 读取商品配置 + 生成订单      │
  │                             │── JSAPI 下单 ───────────────>│
  │<── order_id + pay_params ───│<── prepay_id ────────────────│
  │ wx.requestPayment(pay_params)                              │
  │                             │<── POST /daer/pay/notify ────│
  │                             │ 验签 + 解密 + 事务入账       │
  │ shop_recharge_get / wallet  │                              │
  │────────────────────────────>│                              │
```

#### 4.11.4 shop_recharge_get

请求 `GetRechargeOrderRequest`（`order_id`），响应 `GetRechargeOrderResponse.order`：

| 字段 | 说明 |
| --- | --- |
| `order_id` / `product_id` / `product_name` | 订单与商品信息 |
| `status` | `created` / `paid` / `closed` / `failed` / `refunded`（预留） |
| `diamonds` / `bonus_diamonds` | 到账钻石 |
| `amount_fen` | 订单金额（分） |
| `created_at` / `paid_at` | Unix 秒，未支付时 `paid_at = 0` |

只能查询当前用户自己的订单。

查单补偿：当订单仍为 `created` / `failed` 且微信支付已配置（非 mock）时，本接口会顺带调用微信查单接口
`GET /v3/pay/transactions/out-trade-no/{order_id}`。若微信侧 `trade_state = SUCCESS` 且金额一致，
则按支付成功入账并返回最新状态，用于兜底回调丢失；查单失败不影响本次查询结果，仅记录告警日志。

#### 4.11.5 shop_recharge_list

请求 `ListRechargeOrdersRequest`：`limit`（1-50，默认 20）、`cursor`（首页留空）。

响应 `ListRechargeOrdersResponse`：`orders`（RechargeOrder 数组）、`next_cursor`（为空表示没有更多）。

#### 4.11.6 支付回调 `POST /daer/pay/notify`

- 仅由微信支付服务端调用，必须为公网 HTTPS 地址。
- 服务端校验 `Wechatpay-Timestamp`、`Wechatpay-Nonce`、`Wechatpay-Signature`、`Wechatpay-Serial`，并用平台证书验签。
- 使用 API v3 密钥做 AES-256-GCM 解密 `resource`，校验 `appid`、`mchid`、`trade_state=SUCCESS`、订单号与金额。
- 单事务内完成：订单状态 `created → paid`、钻石余额原子累加、写入钻石流水；重复回调直接返回成功，保证幂等。
- 成功返回 HTTP 200：

```json
{"code": "SUCCESS", "message": "成功"}
```

- 验签失败返回 401，其他失败返回 5xx，微信会按策略重试。

### 4.12 道具购买 RPC

#### 4.12.1 shop_items_list

查询当前用户的道具背包，只返回持有数量大于 0 的道具。

请求 `ListInventoryRequest`（空消息）。

响应 `ListInventoryResponse.items[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `product_id` | string | 道具商品 ID，如 `item_rename_card` |
| `name` | string | 道具名称 |
| `description` | string | 道具描述 |
| `icon_url` | string | 图标 URL，可为空 |
| `quantity` | int64 | 持有数量 |

#### 4.12.2 shop_item_purchase

使用钻石购买道具。

请求 `PurchaseItemRequest`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `product_id` | string | 是 | 道具商品 ID（`kind = item`） |
| `quantity` | int32 | 否 | 购买数量，1-99；传 0 按 1 处理 |
| `client_order_id` | string | 否 | 客户端幂等键，≤64 字节；同一用户重复提交相同值只扣款一次并返回首次订单 |

响应 `PurchaseItemResponse`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `order_id` | string | 道具订单号，以 `I` 开头 |
| `product_id` / `product_name` | string | 商品 ID 与名称快照 |
| `quantity` | int32 | 购买数量 |
| `unit_diamonds` | int64 | 单价钻石 |
| `total_diamonds` | int64 | 本次消耗钻石总数 |
| `balance_after` | int64 | 购买后钻石余额 |

服务端行为：

1. 校验商品存在、已上架且 `kind = item`；
2. 在单个 MySQL 事务内锁定钱包行，校验余额充足后扣减钻石；
3. 写入钻石流水（`reason = purchase`，`ref_id = 订单号`）、道具订单（`daer_item_orders`）并累加背包（`daer_user_items`）；
4. 余额不足返回 `SHOP_INSUFFICIENT_DIAMONDS`，商品不可用返回 `SHOP_PRODUCT_NOT_FOUND`；
5. 创建订单与充值共用限流：10 次/分钟；
6. `client_order_id` 非空时按 `(user_id, client_order_id)` 去重：并发重复请求由唯一索引兜底，
   只有首次请求会扣款与写 Storage 镜像，后续请求直接返回首次订单，不重复扣款。

---

## 5. 房间与 WebSocket 对局

### 5.1 对局流程

```
创建者                    服务端                        其他玩家
  │ room_create              │                              │
  │─────────────────────────>│ 生成房间号 + MatchCreate      │
  │<── room_id + match_id ───│                              │
  │ WS connect + joinMatch   │                              │
  │─────────────────────────>│                              │
  │<── RoomState(100) 广播 ──│                              │
  │                          │<──── room_join(room_id) ─────│
  │                          │───── match_id 返回 ─────────>│
  │                          │<──── WS joinMatch ───────────│
  │<── RoomState(100) 广播 ──│──── RoomState(100) 广播 ────>│
  │                          │                              │
  │ sendMatchState(READY=1)  │                              │
  │─────────────────────────>│ 更新准备状态                  │
  │<── RoomState(100) 广播 ──│──── RoomState(100) 广播 ────>│
  │                          │                              │
  │        所有人准备且人数达到房间人数：自动开局                │
  │<── RoomState(playing) ───│──── RoomState(playing) ─────>│
  │<── GameStartEvent(101) ──│──── GameStartEvent(101) ────>│
  │                          │                              │
  │       一局结束：GameState(phase=finished，含所有人手牌) + GAME_RESULT(201) 结算
  │<── RoomState(between_rounds) ─│─ RoomState(between_rounds) ─>│
  │                          │                              │
  │  所有人重新准备（可取消）  │                              │
  │─────────────────────────>│ 开启本场下一局                 │
  │<── GameStartEvent(101) ──│──── GameStartEvent(101) ────>│
```

### 5.2 连接与认证

| 项目 | 说明 |
| --- | --- |
| WebSocket 地址 | `ws(s)://<host>:7350/ws`，生产环境使用 `wss://` |
| 认证方式 | **握手时**在 query 中携带 `token`，或使用 `Authorization: Bearer <token>` |
| 消息格式 | 默认 JSON；`?format=protobuf` 可切换为 protobuf 帧 |
| 推荐 SDK | 与 Nakama 3.37 配套的 `@heroiclabs/nakama-js`（自动拼接地址、携带 token、处理心跳） |
| 心跳 | SDK 自动发送 ping/pong，业务层无需处理 |
| 消息上限 | 单帧默认 4096 字节（Nakama `socket.max_message_size_bytes`） |

握手 URL 示例：

```
wss://game.example.com/ws?token=<Nakama 会话 token>&format=json&status=true
```

SDK 方式：

```js
const session = Session.restore(token, refreshToken)
const socket = client.createSocket()
await socket.connect(session, true) // true: 同步在线状态
```

原始握手（仅用于抓包/自研客户端参考）：

```http
GET /ws?token=<session token>&format=json HTTP/1.1
Host: game.example.com
Upgrade: websocket
Connection: Upgrade
Sec-WebSocket-Key: <随机值>
Sec-WebSocket-Version: 13
```

认证失败时直接返回 HTTP 401：

```jsonc
HTTP/1.1 401 Unauthorized
Missing or invalid token

// 连接建立后的心跳（SDK 自动）
{"cid": "1", "ping": {}}
{"pong": {}}
```

> 本服务使用的 Nakama 3.37 WebSocket 路径是 `/ws`（不是旧版的 `/websocket`），且 token 必须在握手阶段提供，不支持先升级连接再发送 `authentication` 帧。前端 SDK 版本需与 3.37 配套。

Token 过期或被吊销时连接会被关闭。此时需用 `refresh_token` 刷新会话，再用新 token 重新 `connect` 并重新 `joinMatch`，Nakama 不会自动恢复对局。

### 5.3 加入、离开与重连

调用 `joinMatch(match_id, token, metadata)` 加入对局，并**应通过 `metadata` 携带用户当前经纬度**（`lat`、`lng`），服务端据此执行同位置防作弊判定。创建者拿到 `match_id` 后也必须执行这一步，否则不在房间内。

```js
// 经纬度可由浏览器定位、原生定位 SDK 或自有定位接口获得
const match = await socket.joinMatch(matchId, null, {
  lat: '28.871700',
  lng: '105.442500',
})
```

原始 JSON 帧：

```jsonc
// 客户端 -> 服务端
{"cid": "3", "match_join": {"match_id": "<match_id>", "metadata": {"lat": "28.871700", "lng": "105.442500"}}}

// 加入成功
{"cid": "3", "match": {"match_id": "<match_id>", "authoritative": true}}

// 加入失败（例如满员）
{"cid": "3", "error": {"code": 3, "message": "ROOM_FULL: room is full"}}
```

`metadata` 是字符串键值对，`lat` / `lng` 必须是十进制字符串（建议最多 6 位小数），不要传 JSON 数字。坐标缺失、非数字、越界或为 `(0,0)` 时服务端视为未上报：不阻断进房，但该玩家不参与同位置判定。服务端只保留约 100 米精度（小数点后 3 位）后用于判定，不会把精确位置下发给其他玩家。

服务端在玩家加入/离开时会推送 `match_presence_event`，随后广播最新的 `RoomState`。客户端可以用 presence 事件做"玩家掉线"提示，但**房间状态一律以 `RoomState` 为准**。

> `cid` 由客户端生成，用于把请求与响应关联（响应会原样带回）；服务端主动推送的 `match_data`、`match_presence_event` 不带 `cid`。

离开与重连：

| 场景 | 行为 |
| --- | --- |
| `socket.leaveMatch(matchId)` | 服务端移除玩家并广播 `RoomState`；最后一人离开则对局结束、房间号释放 |
| 主动断开连接 | 同离开；房主离开时房主自动转移给剩余座位号最小的玩家 |
| 房主调用 `room_dissolve` | 服务端广播 `RoomState.status=dissolved` 并踢出所有玩家，房间号释放；未打满的场视为提前结束，仍计为一场 |
| 断线重连 | 重新 `connect` + `joinMatch(同一 match_id)`，并重新携带最新经纬度（未携带则沿用上次坐标）；同一 `user_id` 允许在游戏开始后重连，座位与当前准备状态保留。服务端先补发 `RoomState`；若在行牌中（或局间）再私发该座位可见的 `GameState`，本局已结束时补发 `GameResult` |
| 对局已结束 | `joinMatch` 返回 match not found，客户端应清理本地房间记录并回到大厅 |

### 5.4 帧格式与编码

业务消息（opCode + payload）始终是 **原始 protobuf 二进制**，与 RPC 的 Base64 字符串不同：

- SDK：`socket.sendMatchState(matchId, opCode, Uint8Array)`；`onmatchdata` 的 `matchData.data` 已经是 `Uint8Array`。
- 原始 JSON 帧：`data` 字段是该二进制再做一次 Base64。

```jsonc
// 客户端 -> 服务端：设置准备（data = base64(ReadyRequest{ready:true})）
{"cid": "4", "match_data_send": {
  "match_id": "<match_id>",
  "op_code": 1,
  "data": "CAE=",
  "reliable": true
}}

// 服务端 -> 客户端：房间状态（data = base64(RoomState)）
{"match_data": {
  "match_id": "<match_id>",
  "op_code": "100",
  "data": "<base64>",
  "reliable": true
}}
```

> JSON 模式下 `op_code` 是 **int64，服务端推送时会序列化为字符串**（如 `"100"`）。客户端判断时建议先 `Number(matchData.op_code)` 再比较；使用 SDK 的 protobuf 模式时则为数字。

补充说明：

- 使用 `@heroiclabs/nakama-js-protobuf` 时整帧为 protobuf，业务 payload 的编码方式不变。
- 当前服务端所有房间广播均使用 `reliable=true`，同一对局内按发送顺序可靠投递。
- 单帧上限 4096 字节，后续牌局消息需控制体积，超出会被服务端断开连接。

### 5.5 消息类型与服务端处理规则

WebSocket 消息分两类：Nakama 原生传输层帧（负责连接、进房与消息投递）和业务 opCode（`match_data` 的 payload）。

**传输层帧（Nakama 原生）**

| 帧 | 方向 | 说明 |
| --- | --- | --- |
| `match_join` | 客户端 → 服务端 | 加入对局。携带 `match_id`，并通过 `metadata` 上报 `lat` / `lng`；需带 `cid` |
| `match` | 服务端 → 客户端 | `match_join` 成功回执，含 `match_id`、`authoritative=true`；失败时回 `error` |
| `match_leave` | 客户端 → 服务端 | 离开对局。服务端广播 `RoomState`；最后一人离开则对局结束 |
| `match_data_send` | 客户端 → 服务端 | 发送业务消息：`match_id` + `op_code` + Base64 编码的 `data` |
| `match_data` | 服务端 → 客户端 | 推送业务消息：`match_id` + `op_code` + Base64 编码的 `data` |
| `match_presence_event` | 服务端 → 客户端 | 玩家加入/离开/断线的 presence 变化，仅用于提示，房间状态以 `RoomState` 为准 |
| `ping` / `pong` | 双向 | 心跳，客户端发 `ping`，服务端回 `pong` |
| `error` | 服务端 → 客户端 | 请求失败，带 `cid`、`code`、`message` |

> 认证 token 在 WebSocket 握手参数中提供，不存在单独的认证帧。本服务不使用 `matchmaker_*`、`channel_*` 等其他 Nakama 帧。
>
> 上表帧的字段与字段编号已整理为 [`api/proto/nakama.proto`](../api/proto/nakama.proto) 中的 `Envelope` 子集，可直接用于客户端生成类型定义。

**业务 opCode**

| opCode | 名称 | 方向 | payload | 可用阶段 / 触发时机 | 说明 |
| --- | --- | --- | --- | --- | --- |
| `1` | `ROOM_OP_READY` | 客户端 → 服务端 | `ReadyRequest` | `waiting` / `between_rounds` | 切换准备状态，服务端广播 `RoomState` |
| `2` | `ROOM_OP_LOCATION_CONFIRM` | 客户端 → 服务端 | `LocationConfirmRequest`（可为空） | `waiting` / `between_rounds` | 确认位置相近提示，幂等；服务端广播全量 `RoomState` |
| `10` | `GAME_OP_DISCARD` | 客户端 → 服务端 | `DiscardRequest` | 轮到自己出牌 | 打出一张牌 |
| `11` | `GAME_OP_SELF_DRAW_WIN` | 客户端 → 服务端 | `SelfDrawWinRequest` | 自己摸牌后（含起手胡） | 自摸/起手胡 |
| `12` | `GAME_OP_DECLARE_QUAD` | 客户端 → 服务端 | `DeclareQuadRequest` | 手牌/翻牌满足招、垅 | 声明招或垅 |
| `13` | `GAME_OP_CLAIM_HU` | 客户端 → 服务端 | `ClaimHuRequest` | 他人打牌后的响应阶段 | 响应胡 |
| `14` | `GAME_OP_CLAIM_PENG` | 客户端 → 服务端 | `ClaimPengRequest` | 他人打牌后的响应阶段 | 响应碰 |
| `15` | `GAME_OP_CLAIM_CHI` | 客户端 → 服务端 | `ClaimChiRequest` | 他人打牌后的响应阶段 | 响应吃 |
| `16` | `GAME_OP_PASS` | 客户端 → 服务端 | `PassRequest` | 待响应阶段 / `declaring` 声明阶段 | 放弃本次响应；`declaring` 阶段用于放弃爆牌 |
| `17` | `GAME_OP_CLAIM_ZHAO` | 客户端 → 服务端 | `ClaimZhaoRequest` | 他人打牌后的响应阶段 | 响应招 |
| `19` | `GAME_OP_DECLARE_BAO` | 客户端 → 服务端 | `DeclareBaoRequest` | `declaring` 声明阶段 | 宣布爆牌；不爆牌用 `PASS(16)` |
| `20` | `GAME_OP_VOICE` | 客户端 → 服务端 | `VoiceRequest` | `waiting` / `playing` / `between_rounds` | 发送预设语音 |
| `100` | `ROOM_EVENT_STATE` | 服务端 → 客户端 | `RoomState` | 成员、准备、阶段变化 | 全房广播；新进房/重连者改收 `103` |
| `101` | `ROOM_EVENT_GAME_START` | 服务端 → 客户端 | `GameStartEvent` | 开局（含本场后续局） | 全房广播，带 `current_round`、`round_id` |
| `102` | `ROOM_EVENT_LOCATION_CONFLICT` | 服务端 → 客户端 | `LocationConflictEvent` | `waiting` / `between_rounds` 阶段新进房且与在场玩家位置相近 | 全房广播，含昵称与大致坐标；`playing` 阶段重连/回座不广播 |
| `103` | `ROOM_EVENT_SNAPSHOT` | 服务端 → 客户端 | `RoomSnapshot` | 进房 / 重连 | 仅私发给进入者，一次性恢复房间、牌局与结算 |
| `200` | `GAME_EVENT_STATE` | 服务端 → 客户端 | `GameState` | 行牌状态变化 | 按玩家私发，仅含自己的 `self_hand`；四人房醒家另收仅含庄家暗手的 `observed_hand` |
| `201` | `GAME_EVENT_RESULT` | 服务端 → 客户端 | `GameResult` | 一局结束 / 血战中间胡 | 全房广播 |
| `202` | `GAME_EVENT_VOICE` | 服务端 → 客户端 | `VoiceEvent` | 有人发送 `GAME_OP_VOICE` | 全房广播，含发送者座位、昵称、预设 `voice_id` 或录音 `voice_key` + `url` |
| `203` | `GAME_EVENT_VOICE_REVOKED` | 服务端 → 客户端 | `VoiceRevokedEvent` | 录音语音被举报或审核不通过 | 全房广播，客户端应停止播放并移除该条语音 |

> 行牌 opCode 从 `10` 起编号，避免与 `ROOM_OP_READY(1)` 冲突。完整行牌算法见 [`docs/行牌算法.md`](./行牌算法.md)。

接收门禁：

- 行牌 opCode `10`–`19` 仅在房间状态为 `playing` 时分发（`declaring` 是 `playing` 内的引擎子阶段）；`waiting` / `between_rounds` 下这些消息会被静默丢弃，`GAME_OP_VOICE(20)` 不受此限制。
- `ROOM_OP_READY(1)`、`ROOM_OP_LOCATION_CONFIRM(2)` 仅在 `waiting` / `between_rounds` 处理，`playing` 阶段忽略。
- 发送者必须是当前房间成员，非房间成员的消息（含语音）一律丢弃。

广播时机：

| 事件 | 广播内容 |
| --- | --- |
| 玩家加入/重连 | 在场其他玩家收到 `RoomState`（包含新玩家）；本次进入的玩家**只收到一条** `RoomSnapshot` |
| 新玩家进房且与在场玩家位置相近 | `RoomState`（含 `location_conflicts`、`location_confirm_pending`、`conflict_locations`）+ `LocationConflictEvent`（昵称与大致坐标）；新进入者仍需以随后的 `RoomSnapshot` 为准。`RoomState.locations` 始终包含房间内所有已上报位置的玩家坐标，与是否冲突无关 |
| 玩家离开 | `RoomState`（房主离开时自动转移房主） |
| 准备状态变化 | `RoomState` |
| 所有人准备 | `RoomState`（status=playing）+ `GameStartEvent` |
| 一局结束（本场未打满） | 先广播 `GameState`（phase=finished，含所有人手牌），再广播 `GAME_RESULT`（结算），最后 `RoomState`（status=between_rounds，所有人 ready=false） |
| 一局结束且本场已打满 | 先广播 `GameState`（phase=finished，含所有人手牌），再广播 `GAME_RESULT`（`final_round=true`），最后 `RoomState`（status=waiting，`current_round=0`，所有人 ready=false，座位与房间保留）；全员重新准备后直接在同一房间开始下一场，无需退出大厅 |

处理规则：

- 加入房间时默认 `ready=false`，座位号按加入顺序从 `0` 递增分配。
- `ROOM_OP_READY` 可在 `waiting`（新一场）与 `between_rounds`（本场下一局）反复切换 `true/false`；`playing` 阶段的准备消息会被忽略。
- payload 不是合法 `ReadyRequest`、发送者不在房间内、opCode 未知时，服务端**静默忽略**并记录日志，不会单独回错误帧。
- 每次有效的准备变更都会广播全量 `RoomState`，客户端应以其为唯一状态来源，避免本地乐观更新导致不一致。
- 对局以 `tickRate=5` 运行，准备变更通常在 200ms 内处理并广播。
- 开局条件：房间内至少 3 人且全部 `ready=true`，且不存在未完成的位置确认（见下节）。一局结束后所有人准备状态重置，需重新全部准备才开启下一局；开局后新玩家不能加入，但同一玩家重连不受影响。
- `ROOM_OP_LOCATION_CONFIRM` 可在 `waiting` 与 `between_rounds` 发送，重复发送幂等；`playing` 阶段会被忽略。
- 进房与重连统一走 `ROOM_EVENT_SNAPSHOT(103)`：服务端把房间、牌局（`GameState`）与结算（`GameResult`）合并为一条消息私发给本次进入的玩家，保证前端原子渲染，不依赖 `RoomState`/`GameState`/`GAME_RESULT` 多条消息的到达顺序。客户端收到后应先应用 `room`，再按 `has_game`/`has_result` 恢复牌局与结算界面。其余在场玩家仍通过 `RoomState` 感知成员变化。

**同位置防作弊规则**

- 客户端调用 `joinMatch` 进房时**应带上** `lat`、`lng`，通过 Nakama `match_join` 的 `metadata` 上报（十进制字符串，如 `{"lat":"39.908700","lng":"116.397500"}`）；服务端在 `MatchJoinAttempt` 解析并缓存。重连时应重新上报最新坐标，未携带则沿用上次坐标。
- “位置相近”指两名玩家的直线距离不超过 **500 米**（Haversine 计算）；缺少坐标、坐标非法或 `(0,0)` 的玩家不参与判定。
- 新进房（含重连刷新坐标）的未确认玩家若与在场玩家位置相近，服务端先广播 `RoomState`，再向全房广播一次 `LocationConflictEvent`；事件携带冲突玩家的昵称与经纬度（`players`），供确认弹窗展示大致位置；`RoomState.conflict_locations` 同样提供这些坐标。
- 存在相近关系时，房间内**所有在线玩家**都需要发送 `ROOM_OP_LOCATION_CONFIRM`。全部确认前允许准备/取消准备，但不会开局。
- **有新玩家正式进房时，房间内已有的确认全部作废**，所有人需要重新确认；已有玩家重连或回座不会作废确认。
- 确认状态按「房间 + user_id」保存在房间内，跨局、跨场保留，因此同一房间相同用户进行第二场时无需再次确认；只有新建房间才重新开始。
- 玩家离开后冲突自动重算；若冲突消失，`location_confirm_pending` 归零，无需再确认即可开局。

**语音消息**

- 任意房间阶段（`waiting` / `playing` / `between_rounds`）都可以发送 `GAME_OP_VOICE(20)`，payload 为 `VoiceRequest`。
- 两种模式二选一：
  - **预设语音**：`voice_id > 0`，由服务端下发文本，客户端播放本地音频；客户端不能提交自定义文本。
  - **录音语音**：`voice_key` 为 `voice_upload` 返回的 ID，音频保留 24 小时，先发后审。
- 服务端校验后向全房广播 `GAME_EVENT_VOICE(202)`；客户端按 `voice_id` 播放本地音频，或按 `url` 拉取录音。
- 语音不推进牌局，也不刷新房间无行动计时，不能用于保持房间存活。

**录音语音上传与举报**

| RPC | 说明 |
| --- | --- |
| `POST /api/v1/rpc/voice_upload` | 裸 protobuf `VoiceUploadRequest`，返回 `VoiceUploadResponse`；成功后把 `voice_key` 通过 `GAME_OP_VOICE` 广播 |
| `POST /api/v1/rpc/voice_report` | 裸 protobuf `VoiceReportRequest`；举报后立即撤回并删除音频 |

- 上传接口需要 `Authorization: Bearer <access_token>`，与其他 RPC 一致。
- 音频上限 256KB、时长上限 60 秒、每人每日 50 条（均可通过环境变量调整）。
- 上传成功后服务端异步调用微信 `mediaCheckAsync`；审核结果 `risky` 或玩家举报时，服务端向房间广播 `GAME_EVENT_VOICE_REVOKED(203)` 并删除音频。
- 播放地址为 `/api/v1/voice/media/{voice_key}?exp=..&sig=..`，带 HMAC 时效签名，默认 1 小时有效。

**预设语音编号**

内置预设如下（编号不可随意调整，需与客户端音频 `audio/voice-<id>.m4a` 一一对应）：

| voice_id | 文本 |
| --- | --- |
| `1` | 快点吧，我等到花儿都谢了 |
| `2` | 不好意思，我又胡了 |
| `3` | 你的牌打得也太好了吧 |
| `4` | 大家不要走，决战到天亮 |
| `5` | 手气真差，一张好牌都没有 |
| `6` | 碰！ |
| `7` | 胡了！ |
| `8` | 老板，给点力啊 |

```proto
message VoiceRequest { // op_code=20
  int32 voice_id = 1;    // 预设语音编号，1 起
  string voice_key = 2;  // 录音语音 ID；预设语音留空
  int32 duration_ms = 3; // 录音时长（毫秒）
}

message VoiceEvent { // op_code=202
  int32 seat = 1;        // 发送者座位号
  string user_id = 2;    // 发送者 user_id
  string nickname = 3;   // 发送者昵称
  int32 voice_id = 4;    // 预设语音编号
  string text = 5;       // 预设语音文本
  string voice_key = 6;  // 录音语音 ID；预设语音为空
  int32 duration_ms = 7; // 录音时长（毫秒）
  string url = 8;        // 录音音频下载地址（带时效签名）
}

message VoiceRevokedEvent { // op_code=203
  string voice_key = 1; // 被撤回的语音 ID
  string user_id = 2;   // 发送者 user_id
  string reason = 3;    // report / media_check_risky / expired
}
```

### 5.6 消息定义

```proto
message ReadyRequest {
  bool ready = 1;
}

message LocationConfirmRequest {} // op_code=2，payload 可为空

message LocationConflict { // 一对位置相近的玩家，仅下发 user_id
  string user_id_a = 1;
  string user_id_b = 2;
}

message PlayerLocation { // 冲突参与者的坐标，用于弹窗展示大致位置
  string user_id = 1;
  double lat = 2;
  double lng = 3;
}

message LocationConflictEvent { // op_code=102
  repeated string nicknames = 1;       // 仅昵称
  repeated PlayerLocation players = 2; // 冲突参与者坐标
}

message RoomPlayer {
  string user_id = 1;
  string username = 2;
  string nickname = 3;
  bool ready = 4;
  int32 seat = 5;
  bool location_confirmed = 6; // 是否已完成本房间的位置相近确认
}

message RoomState {
  string room_id = 1;
  string owner_id = 2;
  string game_mode = 3;
  int32 max_players = 4;
  int32 base_score = 5;
  int32 rounds = 6;
  string status = 7; // waiting / playing / between_rounds / dissolved
  repeated RoomPlayer players = 8;
  GameRuleConfig rules = 9;
  int32 current_round = 10;         // 本场当前局序号，未开局为 0
  repeated int32 total_deltas = 11; // 本场各局累计净得分
  int64 action_deadline_at = 12;    // 无行动自动解散时间（Unix 秒）
  string competition_id = 13;       // 房间所属比赛，空表示不归属比赛
  repeated LocationConflict location_conflicts = 14; // 当前在线玩家之间的位置相近关系
  int32 location_confirm_pending = 15;              // 仍需确认的在线玩家数，>0 时阻止开局
  repeated PlayerLocation conflict_locations = 16;  // 冲突参与者坐标，供确认弹窗展示
  int32 protocol_version = 17;
  DissolveVote dissolve_vote = 18;            // 进行中的解散投票
  int64 vote_cooldown_until_ms = 19;          // 下一轮解散投票最早可发起时间
  repeated PlayerLocation locations = 20;     // 房间内所有已上报位置的玩家坐标（无论是否冲突）
}

message RoomSnapshot { // op_code=103，进房/重连者私发，一次恢复前端全部状态
  RoomState room = 1;
  GameState game = 2;   // 仅 has_game=true 时有效，SelfSeat/SelfHand/ObservedHand 已按该玩家权限填充
  GameResult result = 3; // 仅 has_result=true 时有效，表示刚结束的上一局结算
  bool has_game = 4;
  bool has_result = 5;
}

message GameStartEvent {
  string room_id = 1;
  string game_mode = 2;
  int32 base_score = 3;
  int32 rounds = 4;
  repeated RoomPlayer players = 5;
  int64 started_at = 6;
  GameRuleConfig rules = 7;
  int32 current_round = 8;         // 本场第几局，1 起
  repeated int32 total_deltas = 9; // 本局开始前的累计净得分
  string round_id = 10;            // 本局唯一 ID，可用于查询牌局历史
}
```

> 每开一局（含同一场内多局的后续局）都会广播一次 `GameStartEvent`，客户端应以其中的 `current_round` 区分本场内的新局，并用 `round_id` 查询该局历史。`RoomState.current_round` 与 `total_deltas` 始终为当前场的最新进度。
>
> 倒计时与解散：`action_deadline_at` 为「所有玩家长时间无有效行动」的解散时间（最近一次有效行动 + 30 分钟）。到达该时间后服务端广播 `status=dissolved` 的 `RoomState`、踢出所有玩家并释放房间号。客户端可用它展示倒计时。

**RoomPlayer 字段**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | string | 用户 ID |
| `username` | string | Nakama 用户名，可能为空 |
| `nickname` | string | 服务端读取的资料昵称 |
| `ready` | bool | 是否已准备 |
| `seat` | int32 | 座位号，从 0 开始，按加入顺序分配 |
| `location_confirmed` | bool | 是否已完成本房间的位置相近确认；与 `RoomState.location_conflicts` 配合展示“待确认/已确认” |

> 开始游戏的条件：房间内至少 2 人，且全部 `ready=true`。开始后新玩家会被拒绝加入，同一玩家断线重连仍允许。

### 5.7 客户端完整示例

```js
import { Client, Session } from '@heroiclabs/nakama-js'
import protobuf from 'protobufjs'

const API_HOST = 'game.example.com'
const client = new Client('defaultkey', API_HOST, '7350', true)

const root = await protobuf.load('/proto/room.proto')
const ReadyRequest = root.lookupType('daer.api.ReadyRequest')
const RoomState = root.lookupType('daer.api.RoomState')
const GameStartEvent = root.lookupType('daer.api.GameStartEvent')

// 建立连接并绑定回调；重连时重新调用即可
async function connectSocket(token, refreshToken) {
  const session = Session.restore(token, refreshToken)
  const socket = client.createSocket()

  socket.ondisconnect = (evt) => console.warn('socket disconnected', evt)
  socket.onerror = (evt) => console.error('socket error', evt)
  socket.onmatchpresence = (evt) => {
    console.log('presence joins', evt.joins, 'leaves', evt.leaves)
  }
  socket.onmatchdata = (matchData) => {
    switch (Number(matchData.op_code)) {
      case 100: {
        const state = RoomState.decode(matchData.data)
        console.log('room state', state.status, state.players)
        // 渲染玩家列表、房主、准备状态
        break
      }
      case 101: {
        const start = GameStartEvent.decode(matchData.data)
        console.log('game start', start)
        // 进入牌桌
        break
      }
    }
  }

  await socket.connect(session, true)
  return { socket, session }
}

// 1. 连接（token 来自 auth_wechat_login，matchId 来自 room_create/room_join）
//    joinMatch 应携带经纬度，否则该玩家不参与同位置判定
const { socket } = await connectSocket(token, refreshToken)
const match = await socket.joinMatch(matchId, null, {
  lat: '28.871700',
  lng: '105.442500',
})

// 2. 准备 / 取消准备
function setReady(ready) {
  const data = ReadyRequest.encode(ReadyRequest.create({ ready })).finish()
  socket.sendMatchState(match.match_id, 1, data)
}

// 3. 离开房间
async function leaveRoom() {
  await socket.leaveMatch(match.match_id)
}

// 4. 断线重连：刷新 token 后重新连接，并携带最新经纬度加入同一个 match
async function reconnect(newToken, newRefreshToken, location) {
  const conn = await connectSocket(newToken, newRefreshToken)
  return conn.socket.joinMatch(match.match_id, null, {
    lat: location.lat,
    lng: location.lng,
  })
}
```

### 5.8 错误与异常处理

`joinMatch` 失败时错误信息带有以下前缀：

| 错误信息 | 场景 | 客户端处理 |
| --- | --- | --- |
| `ROOM_FULL: room is full` | 房间人数已满 | 提示房间已满，重新加入其他房间 |
| `ROOM_ALREADY_STARTED: game has started` | 游戏已开始，非重连玩家不能加入 | 提示开局中，不能加入 |
| `INTERNAL: invalid room state` | 服务端状态异常 | 提示稍后重试 |
| match not found | 对局已结束或房间号已释放 | 退出房间界面，重新创建/加入 |

其他情况：

| 情况 | 表现 | 处理建议 |
| --- | --- | --- |
| token 过期 / 被吊销 | socket 断开，或认证返回 `code=16` | 用 `refresh_token` 刷新会话后重连 |
| 发送的准备消息 payload 非法 | 服务端静默忽略，无错误帧 | 检查 protobuf 编码与 opCode |
| 对局已开始后再发准备消息 | 服务端忽略，`RoomState` 不变 | 客户端禁止继续操作准备按钮 |
| 断线后未重新 joinMatch | 收不到任何 `RoomState` | 重连成功后必须重新 `joinMatch` |
| Redis 不可用 | 房间 RPC 返回 `ROOM_UNAVAILABLE` | 提示服务暂不可用，稍后重试 |
| 非房主调用 `room_dissolve` | RPC 返回 `PERMISSION_DENIED` | 仅显示房主的解散入口 |

### 5.9 行牌流程与牌局消息

房间满员（`max_players`，2/3/4 人，含机器人）全部 `ready` 后服务端自动发牌：三人房每人 20 张、牌墙 20 张；二人房每人 20 张、牌墙 40 张；四人轮庄房每局庄家、下家、上家上桌（3 人 × 20 张、牌墙 20 张），庄家对家轮空。至少一家可爆牌时进入 `declaring` 声明阶段；无人可爆牌时跳过声明，直接下发 `phase=playing`。规则由创建房间时的 `GameRuleConfig` 决定。

```
开局（至少一家可爆牌）(GAME_START + GAME_STATE，phase=declaring)
   │  可 DeclareBao(19) 爆牌 / Pass(16) 放弃；默认 15 秒超时
   ▼
开局（无人可爆牌）：跳过声明，直接 GAME_STATE phase=playing
   │
声明结束：庄家未爆牌补摸第 21 张；已爆牌不补摸
   │
   ▼
轮到 current_seat：已进牌待打牌
   │  可 Discard(10) / SelfDrawWin(11) / DeclareQuad(12)
   ▼
摸牌先翻牌明示；打出的牌或有响应者的翻牌 -> claiming，推送 GAME_STATE
   │  可 ClaimHu(13) / ClaimChi(15) / Pass(16)；翻牌人可选择胡/碰/砍/吃或过牌
   │  碰/招由服务端自动执行，无需发送 ClaimPeng(14)/ClaimZhao(17)
   ▼
普通模式胡牌 = 结束；血战模式 = 结算后继续，第二胡结束
碰/招/吃 = 操作者接管打牌；第二次招垅触发八块免出
全部放弃/超时 = 翻牌人过牌并打出翻牌，或下家摸牌
底牌摸尽 = 查叫黄庄，GAME_RESULT(reason=draw)
```

**GameState（opCode 200，按玩家私发）**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `room_id` | string | 房间号 |
| `phase` | string | `declaring` / `playing` / `claiming` / `finished` |
| `current_seat` | int32 | 当前行动座位 |
| `dealer_seat` | int32 | 庄家座位（首期为 0） |
| `wall_remain` | int32 | 底牌剩余张数 |
| `last_discard` | repeated Card | 当前桌面待响应牌（翻牌或打出的牌） |
| `last_discard_seat` | int32 | 待响应牌来源座位 |
| `players` | repeated GamePlayerState | 各玩家座位、手牌数与状态；`phase=finished` 时附带所有人手牌 |
| `players[].hand` | repeated Card | 仅本局结束公示时下发，包含所有玩家剩余手牌 |
| `table` | GameTable | 全桌公共牌河/副露/翻牌，按座位下发一次（v3 起；`players` 内不再重复） |
| `self_seat` | int32 | 接收者座位；四人房醒家为 -1 |
| `self_hand` | repeated Card | **仅接收者自己的手牌** |
| `observed_hand` | GameObservedHand | 四人房醒家在本局未结束时私有接收，仅含本局庄家座位及其当前暗手；其他玩家与结束态为空 |
| `claim_deadline_ms` | int64 | 响应截止时间戳（毫秒），非 claiming 为 0 |
| `last_card_is_draw` | bool | 当前待响应牌是否来自底牌摸牌（即翻牌） |
| `draw_ack_required` | bool | 翻牌人是否仍可胡/碰/砍/吃而需要表态；过牌后必须打出翻牌 |
| `claim_options` | ClaimOptions | 本人对翻牌或舍牌的胡/碰/砍/吃选项及 `must_claim`（碰/砍自动执行，通常不下发） |
| `self_quad_cards` | repeated Card | 当前可声明的招/垅 |
| `circle_card` | Card | 本局圈牌（跨局圈序：贰→柒→拾→二→七→十） |
| `result_seq` | int32 | 已产生的结算序号，血战递增 |
| `self_can_special_win` | bool | 本人当前可声明起手特殊胡 |
| `self_can_declare_bao` | bool | 声明阶段本人当前是否满足爆牌条件 |
| `declare_deadline_ms` | int64 | 声明阶段截止时间戳（毫秒），非 declaring 为 0 |
| `players[].bao` | bool | 该玩家本局是否已爆牌 |
| `players[].declare_responded` | bool | 声明阶段是否已表态 |
| `action_deadline_at` | int64 | 房间无行动自动解散时间（Unix 秒） |

**GameResult（opCode 201，广播）**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `reason` | string | `hu` / `draw` |
| `winner_seat` | int32 | 胡牌座位 |
| `discarder_seat` | int32 | 点炮座位（自摸为 -1） |
| `win_type` | string | `self_draw` / `discard` |
| `hu_shu` | int32 | 胡牌总胡数 |
| `fan` | int32 | 总倍数（各名堂倍数连乘；0 表示无名堂） |
| `points` | int32 | 每家应付分数（已封顶） |
| `deltas` | repeated int32 | 各座位净得分，下标为座位号；长度为房间人数，四人房包含醒家座位 |
| `qia_hu` / `luan_hu` | bool | 恰胡 / 乱胡标记 |
| `result_seq` | int32 | 结算序号，血战每次胡牌递增 |
| `next_dealer_seat` | int32 | 下一局庄家座位 |
| `patterns` | repeated string | 本次全部番型标识 |
| `total_deltas` | repeated int32 | 本局累计得失分（血战累计），下标为座位号；四人房包含醒家座位 |
| `red_count` / `tier` | int32 / string | 红牌数 / 台数档位 |
| `special` / `bao_type` | string | 特殊胡 / 爆牌类型 |
| `bottom_card` | Card | 本局底牌（发牌时牌墙最后一张），红底与堂底归共用 |
| `ting_seats` | repeated int32 | 黄庄查叫时已下叫座位 |
| `bao_seats` | repeated int32 | 本局爆牌（叫牌）座位 |
| `round` | int32 | 本场第几局，1 起 |
| `final_round` | bool | 是否为本场最后一局；`true` 表示本场结束 |
| `match_total_deltas` | repeated int32 | 本场累计净得分（含本局） |
| `round_id` | string | 本局唯一 ID，对应牌局历史 |

```proto
message Card { Suit suit = 1; int32 rank = 2; }

message GamePlayerState {
  reserved 4, 13, 14, 18; // 原 melds / discards / exposed_draws / discard_tags
  int32 seat = 1;
  string user_id = 2;
  int32 hand_count = 3;
  bool is_dealer = 5;
  bool has_entered = 6;
  bool no_chi = 7;
  bool no_peng = 8;
  int32 zhao_count = 9;
  int32 quad_action_count = 10;
  bool out = 11;
  repeated Card hand = 12; // 仅本局结束公示时下发
}

// v3 新增：公共牌河/副露/翻牌只下发一次
message GameSeatTable {
  int32 seat = 1;
  repeated Meld melds = 2;
  repeated Card discards = 3;
  repeated Card exposed_draws = 4;
  repeated string discard_tags = 5; // 与 discards 一一对应：discard / flip
}

message GameTable {
  repeated GameSeatTable seats = 1; // 按座位号排列，与 players 一一对应
}

message GameObservedHand {
  int32 seat = 1;
  repeated Card cards = 2; // 当前接收者额外获准查看的暗手
}

message GameState {
  string room_id = 1;
  string phase = 2;
  int32 current_seat = 3;
  int32 dealer_seat = 4;
  int32 wall_remain = 5;
  repeated Card last_discard = 6;
  int32 last_discard_seat = 7;
  repeated GamePlayerState players = 8;
  int32 self_seat = 9;
  repeated Card self_hand = 10;
  int64 claim_deadline_ms = 11;
  bool last_card_is_draw = 12;
  bool draw_ack_required = 13;
  ClaimOptions claim_options = 14;
  repeated Card self_quad_cards = 15;
  reserved 16; // 原 exposed_wall_card：底牌不再对外展示
  Card circle_card = 17;
  int32 result_seq = 18;
  bool self_can_special_win = 19;
  int64 action_deadline_at = 20; // 房间无行动自动解散时间（Unix 秒）
  GameTable table = 23; // 全桌公共牌河/副露/翻牌（v3）
  GameObservedHand observed_hand = 26; // 四人房醒家行牌中仅观察庄家；其他玩家及结束态为空
}

message GameResult {
  reserved 26; // 原 hands
  string room_id = 1;
  string reason = 2;
  int32 winner_seat = 3;
  int32 discarder_seat = 4;
  string win_type = 5;
  int32 hu_shu = 6;
  int32 fan = 7;
  int32 points = 8;
  repeated int32 deltas = 9;
  bool qia_hu = 10;
  bool luan_hu = 11;
  int32 result_seq = 12;
  int32 next_dealer_seat = 13;
  repeated string patterns = 14;
  repeated int32 total_deltas = 15;
  int32 red_count = 16;
  string tier = 17;
  string special = 18;
  string bao_type = 19;
  Card bottom_card = 20;
  repeated int32 ting_seats = 21;
  int32 round = 22;
  bool final_round = 23;
  repeated int32 match_total_deltas = 24;
  string round_id = 25;
}
```

**ClaimOptions / 吃牌与比牌（`GameState.claim_options`）**

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `can_hu` | bool | 是否可胡该待响应牌 |
| `can_peng` / `can_zhao` | bool | 碰/砍选项；翻牌人可胡时随胡选项一并下发，其余情况由服务端自动执行 |
| `can_chi` | bool | 是否可吃 |
| `chi_options` | repeated ChiOption | 全部可吃法，每种吃法用两张手牌表示 |
| `must_claim` | bool | 对子必碰、有坎必招时不能 Pass |

每个 `ChiOption` 的 `compare_options` 给出该吃法下可整列移入明牌的比牌候选：

- 无候选：正常吃，`ClaimChiRequest.compare_cards` 留空；
- 恰好 1 个候选：服务端自动整列移出，`compare_cards` 可省略；
- 多个候选：`ClaimChiRequest.compare_cards` 必填，取值必须是其中一个候选；缺失或不匹配时服务端拒绝该请求（静默忽略并记录日志），需重新提交。

```proto
message ChiOption {
  Card first = 1;                              // 吃牌用的第一张手牌
  Card second = 2;                             // 吃牌用的第二张手牌
  repeated ChiCompareOption compare_options = 3;
}

// ChiCompareOption 是一种比牌整列：手牌中与舍牌同面的牌组成的 3 张列。
message ChiCompareOption {
  repeated Card cards = 1;
}

message ClaimOptions {
  bool can_hu = 1;
  bool can_peng = 2;
  bool can_zhao = 3;
  bool can_chi = 4;
  repeated ChiOption chi_options = 5;
  bool must_claim = 6;
}

message ClaimChiRequest {
  repeated Card cards = 1;         // 吃牌用的两张手牌
  repeated Card compare_cards = 2; // 比牌整列（3 张）；无可比牌时为空
}
```

处理规则：

- `GAME_EVENT_STATE` 按玩家私发，行牌过程中普通上桌玩家只收到自己的 `self_hand`；对手只暴露 `hand_count`、公共牌河/副露（`table.seats`）和行牌状态。四人房醒家没有自己的 `self_hand`，仅额外收到 `observed_hand` 中的庄家暗手，另外两家的暗手仍不下发；该字段不写入 `players[].hand`。`phase=finished` 时 `observed_hand` 清空，`players[].hand` 附带所有人的剩余手牌，结算手牌统一由结束态 `GameState` 组装。
- 摸牌即翻牌明示；翻牌不可保留，翻牌人可先胡/碰/砍/吃，未操作则过牌并必须打出该张翻牌。
- 打牌限制：翻牌仍在明示区时必须打出该张，不能打手牌；该牌被招/碰/吃/胡取走或本回合没有翻牌（吃/碰后打牌、招/垅补牌后打牌）时，才从手牌中打出。打出的牌进入牌河（出牌区），此时仅下家可决定是否吃。
- 自己碰：翻牌与手牌中的一对凑成三张时，服务端自动组成碰并亮桌，玩家改从手牌打牌；若该翻牌已能直接胡牌，则保留胡牌权，不自动碰。
- 动作优先级：自摸 > 胡 > 垅 > 招 > 碰 > 吃；同类冲突取距离来源最近（上家优先）。翻牌窗口的吃仅限翻牌人先吃；翻牌打出到牌河后，舍牌窗口的吃仅限来源玩家的下家。
- 对舍牌或翻牌的碰/招由服务端直接执行，不等待玩家选择，也不下发对应 `claim_options`；可同时招时必招。可胡的座位仍保留选择权，胡优先于招/碰。
- `must_claim=true` 仅可能出现在可胡且可招/碰的座位上；不胡而超时则自动招/碰。主动 `PASS` 放弃可吃牌后，本局只是不能再吃该牌面，仍可碰、可胡；因更高优先级自动招/碰失去吃牌机会不算过张。
- 吃后比牌：吃牌（同大小写相连列或同点大小写混合）后，若手牌中仍有与舍牌同牌面的牌且能与另外两张手牌组成一列，则整列 3 张移入明牌，成为独立 `MeldChi`；若手中仍留有同面牌却无法组列，则该吃法不成立，不提供该吃选项（合江严格口径，同点吃同样适用）。坎不可拆：成坎的牌不参与吃，也不能拆入比牌列。多个比牌候选时由玩家在 `ClaimChiRequest.compare_cards` 中选择。第二次及以后招/垅触发八块免出。
- 血战每次胡牌都广播递增 `result_seq` 的 `GAME_RESULT`，房间保持 `playing`；只有整局结束时 `phase=finished` 的 `GameState` 才公示所有人手牌，避免中间胡牌泄露未退出玩家的手牌。
- 黄庄执行查双赔付，`ting_seats` 给出下叫座位，`next_dealer_seat` 给出换庄结果。
- 非法动作（未到该玩家、阶段不符、手牌不含该牌、碰/招已自动执行后的迟到请求）服务端静默忽略并记录日志，不下发错误帧。
- 一场多局时，每局结束后先广播结束态 `GameState`（phase=finished，含所有人手牌），再广播 `GAME_RESULT.final_round=false`，房间进入 `between_rounds` 且所有人 `ready=false`；所有玩家重新准备后广播下一局 `GameStartEvent`。`match_total_deltas` 为截至本局的本场累计得分。
- 打满 `rounds` 局、房主主动解散或 30 分钟无行动自动解散时，本场结束：已结束的局保留历史，行牌中的局以 `reason=aborted` 落库（不计得失分）；打满时最后一局结算 `final_round=true`，随后清空 `current_round`、`match_total_deltas` 与牌局数据，房间回到 `waiting`，保留在场玩家且准备状态重置，可重新准备开始下一场。若在 `between_rounds` 阶段人数不足房间人数（`max_players`），本场暂停而非结束：保留场次序号与累计分，回到 `waiting` 等待补位，补位后继续本场。房间可连续进行多场。
- 普通单局（`rounds=1`）结束时 `phase=finished` 且 `final_round=true`，同样回到 `waiting` 准备阶段。

---

## 6. 调用示例

### 6.1 小程序 HTTP 调用登录

```js
import protobuf from 'protobufjs'
import { fromByteArray, toByteArray } from 'base64-js'

const root = await protobuf.load('/proto/auth.proto')
const WechatLoginRequest = root.lookupType('daer.api.WechatLoginRequest')
const WechatLoginResponse = root.lookupType('daer.api.WechatLoginResponse')

function rpc(id, RequestType, ResponseType, body, token) {
  const bytes = RequestType.encode(RequestType.create(body)).finish()
  return new Promise((resolve, reject) => {
    wx.request({
      url: `${API_BASE}/v2/rpc/${id}?unwrap=true`,
      method: 'POST',
      header: {
        'Content-Type': 'application/json',
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      },
      // 请求体直接放 Base64 文本，不要再套一层 JSON 字符串。
      data: fromByteArray(bytes),
      success(res) {
        if (res.statusCode !== 200) {
          return reject(new Error(typeof res.data === 'string' ? res.data : JSON.stringify(res.data)))
        }
        resolve(ResponseType.decode(toByteArray(res.data)))
      },
      fail: reject,
    })
  })
}

Page({
  async onLoad() {
    const { code } = await wx.login()

    const resp = await rpc('auth_wechat_login', WechatLoginRequest, WechatLoginResponse, {
      code,
      nickname: '',
      avatarUrl: '',
    })

    wx.setStorageSync('token', resp.token)
    wx.setStorageSync('refreshToken', resp.refreshToken)

    if (resp.needProfile) {
      // 引导用户填写昵称/头像
      await rpc('user_update_profile',
        root.lookupType('daer.api.UpdateProfileRequest'),
        root.lookupType('daer.api.UpdateProfileResponse'),
        { nickname: '玩家123', avatarUrl: '' },
        resp.token)
    }
  },
})
```

> 注意：`unwrap=true` 时请求体与响应体都是裸 Base64 文本；若再包一层 JSON 引号，服务端会报 `payload is not valid base64`。

### 6.2 带会话的 RPC

HTTP：

```
POST /v2/rpc/user_get_profile?unwrap=true
Authorization: Bearer <token>
Content-Type: application/json

"<base64(GetProfileRequest)>"   // 裸 Base64 文本，不带 JSON 引号
```

WebSocket（Nakama 实时连接建立后）：

```js
// 建立连接
const session = { token, refresh_token: refreshToken }
const socket = client.createSocket()
await socket.connect(session, true)

// 发送 RPC
const bytes = GetProfileRequest.encode(GetProfileRequest.create({})).finish()
const resp = await socket.rpc('user_get_profile', fromByteArray(bytes))
```

### 6.3 刷新会话（Nakama 内置）

```
POST /v2/account/session/refresh
Content-Type: application/json

{"token": "<refresh_token>"}
```

> 请求体字段是 `token`（Nakama 官方 `AccountRefresh` 定义），值填登录返回的 `refresh_token`。

---

## 7. 错误码

RPC 失败时，Nakama 返回错误信息，格式为：

```
<CODE>: <detail>
```

| 错误码 | 含义 | 常见原因 |
| --- | --- | --- |
| `INVALID_ARGUMENT` | 请求参数不合法 | code 为空、昵称超长、payload 不是合法 Base64/Protobuf |
| `UNAUTHENTICATED` | 未登录 | 资料接口未携带有效 token |
| `WECHAT_CONFIG_MISSING` | 微信配置缺失 | 服务端未配置 `WECHAT_APP_ID` / `WECHAT_APP_SECRET`，或 AppID/AppSecret 错误 |
| `WECHAT_CODE_INVALID` | 登录凭证无效 | code 过期、已使用、伪造 |
| `WECHAT_API_ERROR` | 微信接口其他业务错误 | 微信侧限频、参数异常等 |
| `WECHAT_API_UNAVAILABLE` | 无法访问微信接口 | 网络超时、HTTP 非 200 |
| `ROOM_NOT_FOUND` | 房间不存在 | 房间号错误、房间已结束或已过期 |
| `ROOM_FULL` | 房间已满 | 加入人数达到 `max_players`，或牌局中离场保留的座位尚未回归 |
| `ROOM_ALREADY_STARTED` | 游戏已开始 | 非重连玩家尝试加入进行中的房间 |
| `ROOM_UNAVAILABLE` | 房间服务不可用 | Redis 不可用或读写失败 |
| `COMPETITION_NOT_FOUND` | 比赛不存在或已结束 | 比赛 ID 错误、比赛已结束、已退出/被移除、申请已处理 |
| `COMPETITION_FORBIDDEN` | 没有比赛操作权限 | 非拥有者尝试审批/移除/结束/看排行榜，或拥有者尝试退出 |
| `COMPETITION_MEMBER_REQUIRED` | 不是比赛有效成员 | 未加入比赛就尝试建房/进房/按比赛筛选历史 |
| `SHOP_PRODUCT_NOT_FOUND` | 商品不存在或已下架 | `product_id` 错误、商品被下架、商品类型不匹配（如用道具 ID 充值） |
| `SHOP_ORDER_NOT_FOUND` | 充值订单不存在 | 订单号错误或不属于当前用户 |
| `SHOP_INSUFFICIENT_DIAMONDS` | 钻石余额不足 | 购买道具时余额小于商品单价 × 数量 |
| `PAYMENT_CONFIG_MISSING` | 微信支付未配置 | 服务端缺少商户号/证书/通知地址，且未开启 mock |
| `PAYMENT_UNAVAILABLE` | 微信支付暂不可用 | 微信下单接口超时或返回错误 |
| `PAYMENT_OPENID_MISSING` | 缺少微信 openid | 用户不是通过微信登录，无法发起 JSAPI 支付 |
| `PAYMENT_ORDER_STATE_CONFLICT` | 订单状态冲突 | 重复回调金额不一致、订单已关闭后收到支付成功 |
| `RATE_LIMITED` | 请求过于频繁 | 创建充值或道具订单超过 10 次/分钟 |
| `INTERNAL` | 服务端内部错误 | 账号创建、存储读写失败等 |

---

## 8. 服务端配置

| 环境变量 | 必填 | 说明 |
| --- | --- | --- |
| `WECHAT_APP_ID` | 是 | 微信小程序 AppID |
| `WECHAT_APP_SECRET` | 是 | 微信小程序 AppSecret |
| `WECHAT_MCH_ID` | 否 | 微信支付商户号；未配置时充值接口返回 `PAYMENT_CONFIG_MISSING` |
| `WECHAT_PAY_SERIAL_NO` | 否 | 商户 API 证书序列号 |
| `WECHAT_PAY_API_V3_KEY` | 否 | 微信支付 API v3 密钥，必须 32 字节 |
| `WECHAT_PAY_PRIVATE_KEY_FILE` | 否 | 商户私钥 PEM 文件路径，建议只读挂载到 `/run/secrets/wechatpay/apiclient_key.pem` |
| `WECHAT_PAY_PLATFORM_CERT_FILE` | 否 | 微信支付平台证书路径，用于回调验签 |
| `WECHAT_PAY_NOTIFY_URL` | 否 | 公网 HTTPS 回调地址，如 `https://api.example.com/daer/pay/notify` |
| `WECHAT_PAY_MOCK` | 否 | 设为 `1` 时充值直接入账，**仅限本地开发**；当 `DAER_ENV=production` 时启动直接失败 |
| `DAER_ENV` | 否 | 部署环境，`production` / `prod` 视为生产；默认按开发环境处理 |
| `DAER_MEDIA_STORE` | 否 | 管理后台素材存储：`local`（默认）或 `cos` |
| `DAER_MEDIA_LOCAL_DIR` | 否 | 本地素材目录，默认 `run/media` |
| `DAER_MEDIA_IMAGE_MAX_BYTES` | 否 | 图片上限，默认 10MiB |
| `DAER_MEDIA_VIDEO_MAX_BYTES` | 否 | 视频上限，默认 200MiB；调大时同步调整管理端 nginx `client_max_body_size` |
| `DAER_MEDIA_URL_TTL` | 否 | 素材临时内容地址有效期，默认 10 分钟 |
| `DAER_MEDIA_SIGN_SECRET` | 否 | 素材内容地址 HMAC 密钥，默认回退 `DAER_ADMIN_TOKEN` |
| `REDIS_ADDRESS` | 是 | Redis 地址，compose 内为 `redis:6379` |
| `REDIS_PASSWORD` | 否 | Redis 密码，默认 `daer_redis_pwd`，生产环境务必修改 |
| `REDIS_DB` | 否 | Redis 库编号，默认 `0` |
| `MYSQL_PASSWORD` | 否 | MySQL 业务账号密码，默认 `localdb`，生产环境务必修改 |
| `NAKAMA_SERVER_KEY` | 否 | 客户端连接使用的服务端密钥，默认 `defaultkey`，生产环境务必修改 |
| `NAKAMA_RUNTIME_HTTP_KEY` | 否 | 服务端间调用 RPC 的 HTTP Key，默认 `daer-runtime-http-key`，生产环境务必修改 |
| `NAKAMA_SESSION_TOKEN_EXPIRY_SEC` | 否 | 会话有效期，默认 `7200` |
| `NAKAMA_CONSOLE_USERNAME` | 否 | 控制台账号，默认 `admin` |
| `NAKAMA_CONSOLE_PASSWORD` | 否 | 控制台密码，默认 `password`，生产环境务必修改 |

在 `daer_code/.env` 中配置后执行 `docker compose up -d` 即可生效。以下均为示例值，部署前请全部替换：

```dotenv
WECHAT_APP_ID=wx1234567890abcdef
WECHAT_APP_SECRET=your_app_secret
# 微信支付（未配置时可设置 WECHAT_PAY_MOCK=1 仅做本地联调）
WECHAT_MCH_ID=1900000001
WECHAT_PAY_SERIAL_NO=your_merchant_cert_serial
WECHAT_PAY_API_V3_KEY=0123456789abcdef0123456789abcdef
WECHAT_PAY_PRIVATE_KEY_FILE=/run/secrets/wechatpay/apiclient_key.pem
WECHAT_PAY_PLATFORM_CERT_FILE=/run/secrets/wechatpay/platform_cert.pem
WECHAT_PAY_NOTIFY_URL=https://api.example.com/daer/pay/notify
```

商户私钥与平台证书放在 `daer_code/secrets/wechatpay/`，compose 会将其只读挂载到容器的
`/run/secrets/wechatpay/`，因此 `WECHAT_PAY_*_FILE` 建议填容器内路径（见上）。
`secrets/` 已加入 `.gitignore`，请勿把真实密钥提交到仓库。

对应微信服务端接口：`GET https://api.weixin.qq.com/sns/jscode2session`。

---

## 9. 数据存储说明

| 存储位置 | 集合 / Key | 权限 | 内容 |
| --- | --- | --- | --- |
| Nakama Storage | `wechat` / `session` | 仅服务端 | `openid`、`unionid`、`session_key`、更新时间 |
| Nakama Storage | `profile` / `self` | 仅服务端 | `nickname`、`avatar_url`、更新时间 |
| Nakama Storage | `daer_rounds` / `<round_id>` | 仅服务端 | 每局按玩家写入的对局摘要，供控制台 Storage 查询 |
| Nakama Wallet | 货币 `DIAMOND` | - | `daer_wallets.diamonds` 的展示镜像，控制台用户详情可查 |
| Redis | `daer:room:code:<room_id>` | - | 房间号 → match ID 映射，TTL 24 小时，对局结束时清理 |
| MySQL | `daer_competitions` | 服务端 | 比赛 ID、拥有者、创建时间、结束时间（比赛只用 6 位 ID 标识，不含名称与备注） |
| MySQL | `daer_competition_members` | 服务端 | 比赛成员与状态（`pending/active/left/removed/rejected`）、昵称、申请/加入时间 |
| MySQL | `daer_rounds` | 服务端 | 每局摘要（房间、局序号、庄家、胡数、番型、`competition_id` 等），按 `finished_at` 周分区，默认保留 90 天 |
| MySQL | `daer_round_players` | 服务端 | 每局各座位得分与胜负，按 `finished_at` 周分区，默认保留 90 天 |
| MySQL | `daer_round_actions` | 服务端 | 行牌回放压缩 blob，按 `finished_at` 日分区，默认只保留 7 天 |
| MySQL | `daer_history_partitions` | 服务端 | 分区元数据（分区名、父表、起止时间），供保留期任务建/删分区 |
| MySQL | `daer_wallets` | 服务端 | 用户钻石余额与累计充值钻石 |
| MySQL | `daer_diamond_ledger` | 服务端 | 钻石流水，`(reason, ref_id)` 唯一索引保证回调幂等 |
| MySQL | `daer_shop_products` | 服务端 | 商城商品；`kind=recharge` 为充值档位，`kind=item` 为钻石道具 |
| MySQL | `daer_payment_orders` | 服务端 | 微信充值订单，`out_trade_no` 主键、`transaction_id` 唯一 |
| MySQL | `daer_item_orders` | 服务端 | 钻石购买道具订单，`diamonds` 为单价、`quantity` 为数量；`client_order_id` 与 `user_id` 组成幂等唯一键 |
| MySQL | `daer_user_items` | 服务端 | 用户道具持有数量 |
| MySQL | `daer_media_assets` | 管理后台 | 图片与视频元数据、对象 key、存储后端及删除状态；文件本体位于本地目录或 COS |

玩家资料、微信会话、牌局历史与比赛数据由 MySQL 持久化；房间号映射存放在 Redis，房间内的实时状态由 Nakama 内存中的权威对局维护。

牌局历史保留期可通过环境变量调整：`DAER_HISTORY_RETENTION_DAYS`（摘要，默认 90）、`DAER_HISTORY_REPLAY_RETENTION_DAYS`（回放，默认 7）、`DAER_HISTORY_PARTITION_AHEAD_DAYS`（预建分区天数，默认 3）。分区维护任务每小时执行一次，到期分区直接 `DROP TABLE` 回收。

## 10. Nakama 控制台可见性

控制台自身不支持注册自定义页面，因此采用「镜像」方式把运营常用信息暴露到控制台已有页面。业务数据仍以 MySQL 为准，镜像只用于查看。

| 控制台页面 | 可见内容 | 来源 / 刷新时机 |
| --- | --- | --- |
| Users / 用户详情 → Wallet | 钻石余额（货币代码 `DIAMOND`）与变动流水 | `daer_wallets`；充值、道具购买成功后立即同步，用户打开钱包时也会校准 |
| Users / 用户详情 → Storage | 每局对局摘要（房间、局序号、庄家、胡数、番型、本人得分、全场玩家得分） | `daer_rounds` 集合，key 为 `round_id`；每局历史落库成功后写入 |
| Matches | 活跃房间的 match ID、人数与房间 label（房间号、模式、状态、局数、规则） | 进行中的 Nakama 权威对局，实时更新 |

说明：

- 钱包镜像采用「数据库余额 - 已镜像余额 = 差额」的方式更新，重复同步不会重复累加；控制台手工改动钱包会在下一次同步时被校准回数据库余额。
- 对局历史以原始 JSON 展示，适合按用户或 `round_id` 定位；如需按时间、房间、比赛等多条件检索，仍应查询 MySQL 或使用独立运营后台。
- 充值订单、道具订单、比赛成员等自定义表不会出现在控制台中。

## 11. 管理后台素材接口

素材管理仅在聚合后台提供，支持 JPEG、PNG、WebP、GIF 图片和 MP4、WebM 视频。管理接口使用 `Authorization: Bearer <DAER_ADMIN_TOKEN>`。

| 接口 | 说明 |
| --- | --- |
| `POST /api/media` | 上传素材；`multipart/form-data`，文件字段名为 `file`，每个请求一个文件 |
| `GET /api/media?type=image&page=1&page_size=20` | 分页查询；`type` 可为 `image`、`video` 或留空 |
| `GET /api/media/{id}` | 查询可用素材详情 |
| `DELETE /api/media/{id}` | 删除素材及存储对象，重复调用保持幂等 |
| `GET /api/media/{id}/content?exp=..&sig=..` | 后台预览；使用短期 HMAC 签名，不需要 Admin Token |
| `GET /media/{id}` | 长期稳定的公开只读地址，不需要 Admin Token；素材删除后返回 404 |

上传、列表和详情响应包含 `id`、`asset_type`、`original_name`、`content_type`、`size_bytes`、`width`、`height`、`storage_kind`、`created_at`、`preview_url` 与 `access_url`。`preview_url` 是后台临时预览地址；`access_url` 是根据当前后台访问入口生成的绝对地址，可用于其他页面直接访问，不携带签名或过期时间。

本地内容接口支持 `HEAD` 和 HTTP Range；COS 内容接口通过 302 跳转到预签名 GET 地址，因此切换到 COS 后 `access_url` 保持不变。素材记录保存 `storage_kind`，切换 `DAER_MEDIA_STORE` 后仍按记录选择旧素材的存储后端。COS 使用 `media/` 前缀，录音生命周期规则只能配置在 `voice/` 前缀。
