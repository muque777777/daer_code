package admin

import (
	"net/http"
	"strconv"
)

// handleAntiCheatEvents 返回最近的风控提示记录（仅提示，不代表处置）。
// 支持 min_score 与 limit 查询参数。
func (s *Server) handleAntiCheatEvents(w http.ResponseWriter, r *http.Request) {
	minScore, _ := strconv.Atoi(r.URL.Query().Get("min_score"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := s.cfg.Store.ListAntiCheatEvents(r.Context(), minScore, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "days": 7})
}
