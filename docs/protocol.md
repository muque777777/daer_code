# 泸州大贰实时协议 v1

> 状态：M1 已落地。帧编解码见 `internal/protocol`；控制帧与错误码见 `api/proto/wire.proto`，
> 房间消息（`RoomCmd` / `RoomEvent` / `RoomState` 等）见 `api/proto/room.proto`，
> 行牌消息（`GameCmd` / `GameState` / `GameResult` 等）见 `api/proto/game.proto`。
> 字段裁剪在 M3 进行。本文与代码不一致时以代码为准，并同步修正本文。

## 1. 角色与分层

| 层 | 传输 | 职责 |
|---|---|---|
| Meta | HTTPS + JSON | 登录、刷新 token、WS 换票、资料、历史、商城、比赛、支付回调 |
| Gateway | WSS + 二进制帧 | 连接与会话、房间路由、下行推送、优雅下线 |
| Room | 内部 RPC | 房间 actor、牌局状态机、Redis 快照 |

协议层刻意不出现这些东西：

- `match_id`：房间只用 `room_id` 标识；
- 节点地址：客户端永远只连 Gateway；
- Base64：payload 是裸 protobuf 二进制；
- Envelope：一帧一条消息，不做多路复用。

## 2. 连接建立

```
客户端                          Meta                        Gateway
  │  POST /api/v1/auth/wechat    │                              │
  │─────────────────────────────>│                              │
  │  {access_token, refresh}     │                              │
  │<─────────────────────────────│                              │
  │  POST /api/v1/ws-ticket      │                              │
  │─────────────────────────────>│                              │
  │  {ticket, expires_in: 300}   │                              │
  │<─────────────────────────────│                              │
  │  WSS /ws?ticket=xxx          │                              │
  │─────────────────────────────────────────────────────────────>│
  │                              │        GETDEL ticket:{ticket}│
  │  Hello{protocol_version,client_version}                      │
  │─────────────────────────────────────────────────────────────>│
  │  Welcome{protocol_version,session_id,server_ms,heartbeat_ms} │
  │<─────────────────────────────────────────────────────────────│
  │  RoomCmd.join / GameCmd...                                   │
```

约束：

- ticket 一次性、5 分钟有效，Redis `GETDEL` 消费；凭据不放进 URL 查询串之外的任何日志字段。
- 连接建立后 5 秒内未收到 `Hello`，服务端直接关闭。
- `Hello.protocol_version` 不在服务端支持范围内时，回 `WireError{1002}` 后关闭。
- 断线重连必须重新换票，但 `Resume.resume_token` 可在 5 分钟保留窗口内恢复原座位。

## 3. 帧格式

```
uvarint(len) | version(1) | kind(1) | epoch(2, BE) | seq(4, BE) | payload(len-8)
```

| 偏移 | 长度 | 字段 | 说明 |
|---|---|---|---|
| 0 | 1–3 | `len` | uvarint，**不含长度前缀自身**的字节数 |
| +0 | 1 | `version` | 帧格式版本，当前为 1 |
| +1 | 1 | `kind` | 1=Control，2=Room，3=Game |
| +2 | 2 | `epoch` | 房间世代，大端 |
| +4 | 4 | `seq` | 房间内序号，大端；上行帧复用为请求 ID |
| +8 | len−8 | `payload` | 一条 protobuf 消息 |

规则：

- `len` 合法范围 `[8, 65536]`，即 payload 最大 65528 字节；超限关闭连接。
- 接收方必须循环读取：一次 `Read` 可能拿到半帧，也可能拿到多帧。
- 长度前缀最多 3 字节（64KiB 以内），解析时仍按 uvarint 通用规则处理。
- 服务端下行会把最多 8 帧、32 KiB 的已就绪帧拼接进同一条 WebSocket 消息以减少写次数；
  客户端必须按上一条规则循环解析，不能假设「一条消息只含一帧」。
- `kind` 与 payload 类型必须匹配，否则回 `WireError{1005}` 并关闭。

客户端读取伪代码：

```js
buf = concat(buf, socket.read())
while (true) {
  const { size, n } = readUvarint(buf)
  if (size === null) break                       // 半包，继续读
  if (buf.length < n + size) break               // payload 未到齐
  const frame = decodeFrame(buf.subarray(n, n + size))
  buf = buf.subarray(n + size)
  dispatch(frame)
}
```

## 4. 头部字段语义

| 字段 | 上行（客户端→服务端） | 下行（服务端→客户端） |
|---|---|---|
| `version` | 固定 1 | 固定 1 |
| `kind` | 2=RoomCmd，3=GameCmd，1=Control | 1=Control，2/3=RoomEvent |
| `epoch` | 客户端已知的房间世代；控制帧填 0 | 当前房间世代；控制帧填 0 |
| `seq` | 请求 ID，客户端自增且不复用 | 房间内单调递增；控制帧填 0 |

`epoch` 的取值来源：

- 建房时从 Redis 递增计数器分配（1..65535），每个房间实例不同；同一连接解散后立即新建房间也会换新 epoch；
- 房间被迁移到其他节点或从 Redis 快照恢复时 +1；
- 回绕到 65535 后回到 1（跳过 0，避免与初始世代混淆），客户端把任何变化都视为「需要重同步」。

`seq` 是本进程内房间级事件序号，严格递增但不保证连续：私发事件（如按座位裁剪的牌局状态、全量快照）只占用一个序号，其他玩家会看到跳号。房间从 Redis 快照恢复时 `epoch+1` 且 `seq` 从 0 重新计数，客户端因 epoch 变化丢弃本地状态并等待全量快照。

## 5. 序号、确认与重同步

服务端每个房间在内存维护最近 **256 条**下行事件的环形缓冲，客户端通过 `Ack` 推进可裁剪位置。缓冲只在进程内存中，进程重启后为空；恢复出的房间 epoch 已变化，客户端会直接走全量快照。

客户端收到下行帧时按以下规则处理：

| 条件 | 处理 |
|---|---|
| `epoch != localEpoch` | 清空本地牌局状态，发 `Control.Resume{room_id}`，等待 `RoomEvent.snapshot` |
| `seq > lastSeq` | 正常应用，更新 `lastSeq`；跳号可能来自他人私发事件，不视为丢帧 |
| `seq <= lastSeq` | 重复帧，直接丢弃 |

连接内 WebSocket 不丢帧；发送队列积压时服务端会关闭连接，由客户端重连后通过 `Resume` 补发。`Resume` 携带 `epoch` 与 `last_seq` 时，服务端按以下规则处理：

1. `epoch` 与当前不一致 → 直接下发 `RoomEvent.snapshot`；
2. `last_seq` 落在环形缓冲范围内 → 按序补发 `(last_seq, now]` 内与该座位相关的事件；
3. 超出缓冲范围 → 下发 `RoomEvent.snapshot`。

`Ack` 建议每 2 秒或每 8 条事件发送一次；只有全部成员都确认过的序号才会被裁剪，因此短暂断线不会触发全量快照。

## 5.1 跨节点路由（内部）

客户端无感知：房间指令始终发往当前连接的 Gateway，由该节点按房间属主转发。

- **属主注册表**：房间在创建它的 Gateway 节点本地运行；Redis `daer:room:owner:<room_id>` 记录属主节点，无 TTL，解散或房间丢弃时删除。
- **房号预约**：建房时用 `SETNX daer:room:owner:<room_id> <node_id>` 抢占房号，避免多节点生成同一房号。
- **请求转发**：非属主节点把 Join / Leave / Ready / Dissolve / LocationConfirm / Resync / Game 封装为集群消息（含 `user_id`、`session_id`、`room_id`、`op` 与请求 ID），发布到 `daer:node:chan:<owner>`；属主节点执行后按请求 ID 回执。发起方等待回执，超时或节点失联分别返回 `ERROR_CODE_INTERNAL` 与 `ERROR_CODE_ROOM_NOT_FOUND`。
- **下行回投**：属主节点把房间下行帧按成员所在节点投递到 `daer:node:chan:<node>`，目标节点按 `session_id` 找到连接并写入；帧的 `epoch`/`seq` 保持房间原值，客户端看到的序号语义与单节点一致。
- **节点存活**：`daer:node:<node_id>` 带 15 秒 TTL，节点每 5 秒续期，优雅停机立即删除。转发前校验属主存活，属主失联时视为房间不存在。
- **启动接管**：节点启动时先注册存活，再扫描房间快照；Redis Lua 脚本原子抢占属主，仅接管属主为自身或属主已失联的房间。抢占失败不删除快照，留待下次启动重试；接管成功后 `epoch+1`、`seq` 归零。
- **单节点部署**：上述机制照常运行，属主始终为自身，指令不出进程。

已知限制：房间不主动迁移；运行中的节点不会周期性扫描接管失联节点的房间（只在启动恢复时抢占）；集群消息依赖内网信任，未做节点鉴权。

## 6. 心跳与超时

| 项 | 值 |
|---|---|
| 连接保活 | 服务端每 25 秒发送 WebSocket Ping，10 秒内未收到 Pong 即断开 |
| 客户端心跳 | 不需要。`Welcome.heartbeat_interval_ms` 下发 0；浏览器/微信网络栈自动回 Pong |
| 服务端兜底 | 连续 90 秒既无数据帧也无 Pong 则断开 |
| 重连退避 | 0.5s / 1s / 2s / 5s，之后固定 5s，带 ±20% 抖动 |

连接保活基于 WebSocket 协议层控制帧，不依赖页面 JS 定时器，因此后台标签页被浏览器节流、小程序切后台挂起 JS 时仍能准确判断连接是否存活。切后台导致底层 socket 被系统关闭时，客户端仍按断线重连流程走 `Resume`。

`Heartbeat` 帧保留为可选能力：客户端可主动发送用于 RTT 与时钟校正，上行只填 `client_ms`，下行原样回填并补 `server_ms`，RTT = 收到时间 − `client_ms`。服务端不再依赖该帧判断存活。

## 7. 消息清单

### 7.1 Control（kind = 1）

| oneof 字段 | 消息 | 方向 | 说明 |
|---|---|---|---|
| `hello` | `Hello` | C→S | 首帧；协议版本与客户端版本 |
| `welcome` | `Welcome` | S→C | 协商结果、`session_id`、心跳参数 |
| `heartbeat` | `Heartbeat` | 双向 | 可选；RTT 与时钟校正（保活由协议层 Ping/Pong 负责） |
| `ack` | `Ack` | C→S | 确认已收到的 `seq` |
| `resume` | `Resume` | C→S | 重连后恢复房间订阅 |
| `go_away` | `GoAway` | S→C | 服务端主动断开，附重连理由与延迟 |
| `error` | `WireError` | S→C | 统一错误下行 |

### 7.2 RoomCmd（kind = 2，上行）

| oneof 字段 | 消息 | 说明 |
|---|---|---|
| `create` | `CreateRoomRequest` | 建房；`rules` 沿用现有规则配置 |
| `join` | `JoinRoomRequest` | 按 6 位房间号进房；可上报进房来源与邀请人昵称 |
| `leave` | `LeaveRoomRequest` | 主动离房；未开局可自由离开，房主离房等同解散；牌局进行中拒绝（2009） |
| `ready` | `ReadyRequest` | 准备 / 取消准备 |
| `dissolve` | `DissolveRoomRequest` | 房主解散；未开局或牌局中仅剩 1 名在线玩家时可直接解散 |
| `vote_dissolve` | `VoteDissolveRequest` | 牌局进行中解散投票；`agree=true` 同意（首票即发起），`agree=false` 拒绝 |
| `vote_kick` | `VoteKickRequest` | 等待阶段踢人投票；任意成员发起，`agree=false` 拒绝；仅创建的房间可用 |
| `location_confirm` | `LocationConfirmRequest` | 位置相近确认 |
| `resync` | `ResyncRequest` | 请求补发或全量快照 |

“牌局进行中”指 `playing` 或 `between_rounds`（局间）。房主在此阶段单独调用 `dissolve` 会被拒绝（2008），
必须走 `vote_dissolve`：所有在线玩家同意后解散，两轮投票之间间隔 10 秒（冷却期返回 2010）；
有玩家拒绝时立即结束本轮投票并广播 `vote_result`。

`vote_kick` 仅在 `waiting` 阶段、创建的房间（非匹配房/训练房）且房间已满员（按 `max_players`，2/3/4 人）时可用：
发起人可以是任意成员（含房主），目标不能是房主或自己，且目标没有投票权；
除目标外所有成员同意后目标被移出房间，并私发 `closed.reason=kicked`；
任一成员拒绝或成员变动（加入/离开/开局/解散）立即结束或作废本轮投票；
被踢出的玩家在本房间解散前不能再次加入。

`RoomCmd.client_msg_id` 为幂等键，见第 9 节。

`JoinRoomRequest.join_source` 标识进房来源：`JOIN_SOURCE_ROOM_ID`=输入房间号，`JOIN_SOURCE_INVITE_LINK`=邀请链接。
邀请链接进房时客户端在 `inviter_nickname` 填写邀请人昵称；服务端只做展示，并将其随
`RoomState.players[].join_source` / `inviter_nickname` 广播给全房。未上报（旧客户端）按房号处理；
玩家重连不会改写首次进房来源。

### 7.3 GameCmd（kind = 3，上行）

| oneof 字段 | 消息 | 说明 |
|---|---|---|
| `discard` | `DiscardRequest` | 打牌 |
| `self_draw_win` | `SelfDrawWinRequest` | 自摸 |
| `declare_quad` | `DeclareQuadRequest` | 招 / 垅 |
| `claim_hu` | `ClaimHuRequest` | 胡 |
| `claim_peng` | `ClaimPengRequest` | 碰 |
| `claim_chi` | `ClaimChiRequest` | 吃 |
| `claim_zhao` | `ClaimZhaoRequest` | 招 |
| `pass` | `PassRequest` | 过 |
| `declare_bao` | `DeclareBaoRequest` | 开局声明阶段爆牌（叫牌） |
| `voice` | `VoiceRequest` | 预设语音或录音语音（voice_key） |

规则判定、响应优先级、结算逻辑全部沿用 `internal/game`，协议只更换外壳。

### 7.4 RoomEvent（kind = 2/3，下行）

| oneof 字段 | 消息 | 可见性 | 说明 |
|---|---|---|---|
| `room` | `RoomState` | 公共 | 房间状态全量广播 |
| `start` | `GameStartEvent` | 公共 | 开局 |
| `state` | `GameState` | 私发 | 按座位裁剪，只含自己的手牌与可选操作；四人房醒家另含仅庄家的 `observed_hand` |
| `result` | `GameResult` | 私发 | 结算或血战中间胡 |
| `voice` | `VoiceEvent` | 公共 | 语音（预设 voice_id 或录音 voice_key + url） |
| `voice_revoked` | `VoiceRevokedEvent` | 公共 | 录音语音被撤回 |
| `location_conflict` | `LocationConflictEvent` | 公共 | 位置相近提示 |
| `snapshot` | `RoomSnapshot` | 私发 | 进房、重连、resync 兜底 |
| `closed` | `RoomClosed` | 公共 | 终态；带 `summary` 本场战绩，`reason` 见下 |
| `vote_result` | `DissolveVoteResult` | 公共 | 一轮解散投票结束；`passed=false` 时带 `rejector_seat` |
| `kick_vote_result` | `KickVoteResult` | 公共 | 一轮踢人投票结束；`passed=true` 时目标随后收到 `closed.reason=kicked` |
| `session_result` | `SessionResult` | 公共 | 场结算：打满设定局数或中途终止时广播 |

`RoomState` 新增投票与掉线字段：

| 字段 | 说明 |
|---|---|
| `players[].trustee` | 牌局进行中掉线超过 10 秒：行牌中由服务端代打，局间保留座位 |
| `players[].offline_deadline_ms` | 掉线宽限截止时间（Unix 毫秒）；到点后未开局移出、牌局中托管 |
| `dissolve_vote` | 当前投票：发起者座位、已同意座位、在线未表态座位 |
| `kick_vote` | 等待阶段的踢人投票：发起者/目标座位、目标 user_id、已同意与待表态座位（不含目标） |
| `vote_cooldown_until_ms` | 下一轮投票可发起时间（Unix 毫秒），冷却中为未来时间 |

匹配场（`matchmaking=true`，一场固定 1 局，参数全部由服务端设置）：

| 字段 | 说明 |
|---|---|
| `players[].left` | 玩家已主动退出但座位保留，本场由普通托管代打；本场结束前重新匹配可回原座，结算后座位释放 |
| `players[].join_source` | 该玩家首次进房来源：1=输入房间号，2=邀请链接；机器人/旧客户端为 0 |
| `players[].inviter_nickname` | 邀请人昵称，仅 `join_source=2` 时非空 |
| `wait_deadline_ms` | 结算后等待继续 / 换桌 / 退出的截止时间（Unix 毫秒）；到点或无真人时房间解散 |

- 匹配场行牌中退出不再返回 2009，座位保留并转普通托管；好友房仍返回 2009。
- `MatchRoomRequest` 的 `game_mode` / `rounds` / `rules` / `lat` / `lng` / `avoid_room_id`
  均为兼容旧客户端保留，客户端传值会被忽略；服务端固定 3 人、1 局、默认规则。

`closed.reason` 语义：

- `dissolved`：未开局时房主主动解散，或房主离开房间；
- `voted`：牌局进行中全员同意解散投票，或仅剩 1 名在线玩家直接解散；
- `owner_offline`：未开局时房主掉线超过 10 秒被移出，房间随之解散；牌局进行中房主掉线只转托管；
- `kicked`：等待阶段被房间投票踢出；仅私发给被踢者，其他成员继续留在房间；
- `timeout`：超过 30 分钟无有效行动或全员离线超时，服务端自动解散；
- `finished`：兼容旧客户端的保留取值，服务端不再下发；打满设定局数后房间回到 `waiting` 待准备阶段，所有人重新准备后在同一房间直接开始下一场。

`closed.summary` 为 `SessionSummary`：`session_id` / `completed_rounds` / `total_rounds` / `aborted` 与每位玩家的累计 `delta`。
行牌中解散时当前局不计分，`aborted=true` 且 `completed_rounds` 只统计已结算局；局间解散 `aborted=false`，
`completed_rounds` 为已结算局数。

### 7.5 场结算（`session_result`）

场 = 房间内从第 1 局打满设定局数的一段连续牌局。打满后房间**不关闭**，服务端按
`GameState(finished) → GameResult(final_round) → session_result → RoomState(waiting)` 的顺序广播，
随后清空本场累计分，所有人重新准备即可开始下一场。

| 字段 | 说明 |
|---|---|
| `room_id` / `session_id` | 房间号与本场唯一 ID（下一场重新生成） |
| `completed_rounds` / `total_rounds` | 已结算局数 / 本场设定局数 |
| `scores` | 每位玩家的本场累计净得分 |
| `aborted` / `end_reason` | 是否未打满即终止；`completed` / `dissolved` / `voted` / `banned` / `timeout` / `owner_offline` / `insufficient_players` |
| `started_at` / `finished_at` | 本场起止时间（Unix 秒） |
| `ranks` | 名次，下标为座位号，1 起，并列同名次，0 表示未参与 |

- 行牌中解散/封禁/超时时服务端只落库场记录并随 `RoomClosed.summary` 下发，不再单独广播
  `session_result`，避免重复弹窗。
- `RoomSnapshot` 新增 `has_last_session` / `last_session`：场结束后保留最近一场场结算直到下一场开始，
  供进房、重连与刷新恢复。
- 协议版本 6；旧客户端会忽略 `session_result` 与快照新字段，行为不变。

进入终态后房间快照会被删除，客户端不得再对该 `room_id` 发起 Join 或 Resume。

建房与进房的响应统一为 `RoomEvent.snapshot`（`room_id` 在 `RoomState` 内），
`CreateRoomResponse` / `JoinRoomResponse` 不再使用，M3 清理。

## 8. 错误码

| 码 | 名称 | 含义 | 可重试 |
|---|---|---|---|
| 1001 | `UNAUTHENTICATED` | 未登录、ticket 无效或已使用 | 否 |
| 1002 | `UNSUPPORTED_VERSION` | 协议版本不支持 | 否 |
| 1003 | `SESSION_EXPIRED` | access token 过期 | 刷新后重连 |
| 1004 | `SESSION_KICKED` | 被新连接顶替 | 否 |
| 1005 | `MALFORMED_FRAME` | 帧格式或 payload 解码失败 | 否 |
| 2001 | `ROOM_NOT_FOUND` | 房间不存在或已解散 | 否 |
| 2002 | `ROOM_FULL` | 房间已满（按 `max_players`，2/3/4 人） | 否 |
| 2003 | `ALREADY_IN_ROOM` | 已在其他房间 | 否 |
| 2004 | `SEAT_TAKEN` | 座位被占用（保留期内） | 稍后 |
| 2005 | `LOCATION_TOO_FAR` | 距牌桌超过 500 米 | 否 |
| 2006 | `ROOM_DISSOLVED` | 房间已解散 | 否 |
| 2007 | `ROOM_NOT_READY` | 当前状态不允许该操作 | 否 |
| 2008 | `DISSOLVE_VOTE_REQUIRED` | 牌局进行中房主不能单独解散，需发起投票 | 否 |
| 2009 | `CANNOT_LEAVE_DURING_ROUND` | 牌局进行中不能退出房间，请发起解散投票 | 否 |
| 2010 | `DISSOLVE_VOTE_COOLDOWN` | 两轮解散投票间隔不足 10 秒 | 稍后 |
| 3001 | `ILLEGAL_ACTION` | 当前状态不允许该操作 | 否 |
| 3002 | `NOT_YOUR_TURN` | 不是你的回合 | 否 |
| 3003 | `ACTION_EXPIRED` | 响应窗口已关闭 | 否 |
| 3004 | `DUPLICATE_REQUEST` | `client_msg_id` 重复 | 否 |
| 3005 | `INVALID_CARD` | 手牌不存在该牌或不满足规则 | 否 |
| 5001 | `SERVER_BUSY` | 有界队列已满 | 退避重试 |
| 5002 | `RATE_LIMITED` | 触发限流 | 退避重试 |
| 5003 | `INTERNAL` | 内部错误 | 视情况 |

客户端只按数字码分支，`WireError.message` 仅用于日志。

## 9. 幂等与重试

- 客户端为每个写操作生成 UUID v4 作为 `client_msg_id`，重试时**必须复用同一个值**。
- 服务端在房间内保留最近 256 个 `client_msg_id`（10 分钟窗口，Redis 持久化）。
- 重复请求不重新执行，直接重新下发与该操作对应的当前状态（`snapshot` 或最近结果）。
- 只有 `WireError.retryable=true` 且客户端未收到任何后续状态时才允许原样重发。
- 断线恢复顺序固定为：`Resume` → 等待 `snapshot` 或增量 → 重放未确认的写操作（最多一次）。

## 10. 编码约定

- protobuf3，字段名 `snake_case`，JSON 名不参与协议。
- 一个 payload 只放一条消息，不再套 Envelope。
- 未知字段保留（`unknownFields`），服务端新增字段不会导致旧客户端解码失败。
- 控制帧时间戳用 Unix 毫秒；业务消息沿用现有 `room.proto` / `game.proto` 的秒级时间戳，M3 统一时再改。
- 枚举新增只能追加，不复用编号；删除字段必须 `reserved`。

## 11. 示例帧

客户端发送 `Hello{protocol_version=1, client_version="1.0.0"}`，头部为
`version=1, kind=1(Control), epoch=0, seq=1`：

```
13                          len = 19（8 字节头 + 11 字节 payload）
01                          version = 1
01                          kind = control
00 00                       epoch = 0
00 00 00 01                 seq = 1
0a 09                       Control.hello，长度 9
   08 01                    Hello.protocol_version = 1
   12 05 31 2e 30 2e 30     Hello.client_version = "1.0.0"
```

该字节序列由 `internal/protocol/example_test.go` 的 `ExampleEncodeFrame` 固化，改动头部布局会直接让测试失败。

生成 protobuf 代码：

```bash
protoc --go_out=. --go_opt=module=github.com/muque777777/daer_code api/proto/*.proto
```

## 12. 版本演进

- 帧 `version` 只在大改头部布局时递增，当前为 1。
- 业务能力通过 `Hello.protocol_version` 协商；服务端同时支持当前版本与上一个版本，至少覆盖一个小程序审核周期。
- 新增字段、新增 oneof 分支属于兼容变更；修改字段语义或编号属于不兼容变更，必须升大版本。
- 灰度期间服务端保留「按版本分流」的开关，出问题可让旧版本客户端回落到旧逻辑。

## 13. M1 验收

```bash
go test ./internal/protocol/ -v
go test ./internal/protocol/ -run=XXX -fuzz=FuzzDecodeFrame -fuzztime=30s
go test ./internal/protocol/ -bench . -benchmem
```

通过标准：

1. 帧布局回归测试通过（`TestFrameLayout`、`ExampleEncodeFrame`）；
2. 逐字节读取（`iotest.OneByteReader`）与粘包、半包场景通过；
3. 模糊测试无 panic，且任意可解码输入都能被无损重新编码；
4. `go vet ./...` 与 `gofmt -l` 无输出。

## 14. 后续阶段

| 阶段 | 协议相关增量 |
|---|---|
| M2 | Meta 的登录 / 刷新 / ticket 接口定稿；JWT claims 与 `session_id` 绑定 |
| M3 | 裁剪 `GameState`、`GameResult`（去 Nakama 字段）；补 `snapshot` 的分座位裁剪规则 |
| M4 | 已实现：下行批量拼接（单 WS 消息最多 8 帧 / 32 KiB）、`RoomClosed` 的 `dissolved`/`voted`/`owner_offline`/`timeout`/`kicked` reason |
| M5 | 压测机器人协议实现、错误码覆盖统计 |
