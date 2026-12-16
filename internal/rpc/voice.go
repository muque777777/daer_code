package rpc

import (
	"context"
	"strings"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
)

// handleVoiceUpload 上传一段录音语音，返回 voice_key 用于房间广播。
func (s *Server) handleVoiceUpload(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	if s.voice == nil {
		return nil, apperr.New(apperr.CodeInternal, "voice service is disabled")
	}
	var req daerapi.VoiceUploadRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	// 语音必须绑定房间，否则无法在广播前校验归属。
	roomID := strings.TrimSpace(req.GetRoomId())
	if roomID == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "room_id is required")
	}
	result, err := s.voice.Upload(ctx, userID, roomID, req.GetAudio(),
		req.GetDurationMs(), req.GetContentType())
	if err != nil {
		return nil, err
	}
	return &daerapi.VoiceUploadResponse{
		VoiceKey:   result.VoiceKey,
		DurationMs: result.DurationMS,
		ExpiresAt:  result.ExpiresAt.Unix(),
	}, nil
}

// handleVoiceReport 举报一条录音语音；举报后立即撤回并删除音频。
func (s *Server) handleVoiceReport(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	if s.voice == nil {
		return nil, apperr.New(apperr.CodeInternal, "voice service is disabled")
	}
	var req daerapi.VoiceReportRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	revoked, err := s.voice.Report(ctx, userID, req.GetVoiceKey(), req.GetReason())
	if err != nil {
		return nil, err
	}
	return &daerapi.VoiceReportResponse{Revoked: revoked}, nil
}
