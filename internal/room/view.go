package room

import "sort"

// RoomView 是供管理后台展示的房间快照。
type RoomView struct {
	RoomID   string `json:"room_id"`
	OwnerID  string `json:"owner_id"`
	Status   string `json:"status"`
	GameMode string `json:"game_mode"`
	Round    int    `json:"round"`
	Rounds   int    `json:"rounds"`
	Players  int    `json:"players"`
	Online   int    `json:"online"`
	Epoch    uint16 `json:"epoch"`
}

func (r *Room) viewLocked() RoomView {
	online := 0
	for _, m := range r.members {
		if m.conn != nil {
			online++
		}
	}
	return RoomView{
		RoomID:   r.id,
		OwnerID:  r.ownerID,
		Status:   r.status,
		GameMode: r.gameMode,
		Round:    r.round,
		Rounds:   r.rounds,
		Players:  len(r.members),
		Online:   online,
		Epoch:    r.epoch,
	}
}

// SnapshotRooms 依次进入各房间 actor 读取一致快照，按房号排序返回。
func (m *Manager) SnapshotRooms() []RoomView {
	m.mu.Lock()
	rooms := make([]*Room, 0, len(m.rooms))
	for _, r := range m.rooms {
		rooms = append(rooms, r)
	}
	m.mu.Unlock()

	views := make([]RoomView, 0, len(rooms))
	for _, r := range rooms {
		var view RoomView
		if err := r.do(func() { view = r.viewLocked() }); err != nil {
			continue
		}
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].RoomID < views[j].RoomID })
	return views
}

// CountRooms 返回本节点当前承载的房间数。
func (m *Manager) CountRooms() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rooms)
}
