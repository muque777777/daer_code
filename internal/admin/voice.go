package admin

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/muque777777/daer_code/pkg/database"
)

// handleVoices 返回语音元数据列表，供内容审计。
// 支持 status / limit / offset 查询参数；音频本体 24 小时后已删除，这里只查元数据。
func (s *Server) handleVoices(w http.ResponseWriter, r *http.Request) {
	if s.cfg.VoiceStore == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "voice store is not configured"})
		return
	}
	query := r.URL.Query()
	status := query.Get("status")
	limit, _ := strconv.Atoi(query.Get("limit"))
	offset, _ := strconv.Atoi(query.Get("offset"))

	items, total, err := s.cfg.VoiceStore.ListVoiceMessages(r.Context(), status, limit, offset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if items == nil {
		items = []database.VoiceMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// handleVoiceDetail 返回单条语音元数据。
func (s *Server) handleVoiceDetail(w http.ResponseWriter, r *http.Request) {
	if s.cfg.VoiceStore == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "voice store is not configured"})
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "voice key is required"})
		return
	}
	msg, err := s.cfg.VoiceStore.GetVoiceMessage(r.Context(), id)
	if errors.Is(err, database.ErrVoiceNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "voice not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"voice": msg})
}
