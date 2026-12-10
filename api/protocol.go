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
const ProtocolVersion int32 = 6
