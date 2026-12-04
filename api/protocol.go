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
const ProtocolVersion int32 = 3
