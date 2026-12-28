package api

// ProtocolVersion 是当前服务端下发的协议版本号，随 RoomState / GameStartEvent /
// GameState / GameResult / RoomSnapshot 一起下发，供客户端判断服务端能力。
//
// 版本历史：
//
//	1  初始版本（无 version 字段，客户端按 1 处理）。
//	2  增加 protocol_version 字段；标记 base_score 等重复字段为兼容保留。
//	3  公共牌河/副露/翻牌移入 GameState.table 统一下发；
//	   GamePlayerState 的 melds/discards/exposed_draws/discard_tags 与
//	   GameResult.hands 停止填充（字段编号保留，兼容旧客户端）。
//	4  开局声明阶段同时处理爆牌与起手垅示众：declaring 阶段下发 self_quad_cards，
//	   庄家首牌前所有垅必须示众；双垅在声明结束时补摸 1 张。
//	5  RoomPlayer 增加 avatar_url，进房/重连时下发玩家头像。
//	6  新增场结算 SessionResult（RoomEvent.session_result）；
//	   RoomSnapshot 携带最近一场场结算；SessionSummary 与场历史补齐 session_id。
//	7  新增匹配模式（match / matchmaking）、场后换桌（change_table）与
//	   服务端托管模式（set_trustee / RoomPlayer.trustee_mode）。
//	8  新增训练房（training）与历史记录玩家头像（GameHistoryPlayer / GameSessionPlayer.avatar_url）。
//	9  新增风控提示事件（AntiCheatAlert）与匹配房位置风控字段。
//	10 新增录音语音：VoiceRequest/VoiceEvent 扩展 voice_key、duration_ms、url；
//	   RoomEvent 新增 voice_revoked（VoiceRevokedEvent）。
//	11 匹配场调整：一场固定 1 局、MatchRoomRequest 参数全部由服务端设置；
//	   行牌中可退出并由服务端托管保留座位（RoomPlayer.left）；
//	   RoomState 新增结算后等待截止时间 wait_deadline_ms。
//	12 新增等待阶段投票踢人：RoomCmd.vote_kick、RoomState.kick_vote、
//	   RoomEvent.kick_vote_result 与 closed.reason=kicked。
//	13 新增四人轮庄房：rules.max_players 支持 4，每局庄家及其下两家上桌、
//	   庄家对家轮空；轮空玩家 GameState.self_seat=-1 且无手牌，
//	   结算 deltas/total_deltas 按房间座位长度下发（泸州轮空座位为 0）。
//	14 兴文四人房新增醒家结算（胡牌由胡牌者支付、荒庄三名上桌者各付）；
//	   兴文开放无限归（枚举 17）与红底/堂底归，归与无限归互斥。
//	15 标准建房规则选项按截图口径调整：兴文无限归改为归的延伸子选项并开放二维码；
//	   泸州新增独立水上漂（枚举 18）、固定海底捞/海底炮；红堂底合并 UI 并保留 10/11。
//	16 四人房醒家行牌中可通过 GameState.observed_hand 查看本局庄家暗手；
//	   其他玩家无该字段，players[].hand 仍仅在结束态公示。
const ProtocolVersion int32 = 16
