package admin

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/media"
	"github.com/muque777777/daer_code/pkg/database"
)

type mediaAssetView struct {
	database.MediaAsset
	PreviewURL string `json:"preview_url"`
	AccessURL  string `json:"access_url"`
}

func (s *Server) mediaView(asset database.MediaAsset, r *http.Request) mediaAssetView {
	return mediaAssetView{
		MediaAsset: asset,
		PreviewURL: s.cfg.Media.SignedURL(asset.ID),
		AccessURL:  mediaAccessURL(r, asset.ID),
	}
}

// mediaAccessURL 按后台当前访问入口生成稳定的绝对地址，局域网与后续域名部署均无需改库。
func mediaAccessURL(r *http.Request, id string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); forwarded == "http" || forwarded == "https" {
		scheme = forwarded
	}
	return scheme + "://" + r.Host + "/media/" + url.PathEscape(id)
}

// handleMediaUpload 接收单个 multipart 文件；前端多选时逐个调用。
func (s *Server) handleMediaUpload(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Media == nil {
		writeError(w, http.StatusServiceUnavailable, "media service unavailable")
		return
	}
	// 额外空间仅用于 multipart 边界与字段头；文件内容上限仍由素材服务按类型校验。
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.Media.MaxUploadBytes()+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "uploaded file is too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid multipart upload")
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file field is required")
		return
	}
	defer file.Close()

	asset, err := s.cfg.Media.Upload(r.Context(), header.Filename, file, header.Size)
	if err != nil {
		s.writeMediaError(w, "upload media", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"asset": s.mediaView(asset, r)})
}

func (s *Server) handleMediaList(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Media == nil {
		writeError(w, http.StatusServiceUnavailable, "media service unavailable")
		return
	}
	query := r.URL.Query()
	page, _ := strconv.Atoi(query.Get("page"))
	pageSize, _ := strconv.Atoi(query.Get("page_size"))
	items, total, err := s.cfg.Media.List(r.Context(), query.Get("type"), page, pageSize)
	if err != nil {
		s.writeMediaError(w, "list media", err)
		return
	}
	views := make([]mediaAssetView, 0, len(items))
	for _, asset := range items {
		views = append(views, s.mediaView(asset, r))
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": views, "total": total, "page": page, "page_size": pageSize,
	})
}

func (s *Server) handleMediaDetail(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Media == nil {
		writeError(w, http.StatusServiceUnavailable, "media service unavailable")
		return
	}
	asset, err := s.cfg.Media.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeMediaError(w, "get media", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"asset": s.mediaView(asset, r)})
}

func (s *Server) handleMediaDelete(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Media == nil {
		writeError(w, http.StatusServiceUnavailable, "media service unavailable")
		return
	}
	if err := s.cfg.Media.Delete(r.Context(), r.PathValue("id")); err != nil {
		s.writeMediaError(w, "delete media", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// handleMediaContent 使用短期签名而非 Admin Token，供 img/video 标签直接加载。
func (s *Server) handleMediaContent(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Media == nil {
		writeError(w, http.StatusServiceUnavailable, "media service unavailable")
		return
	}
	id := r.PathValue("id")
	query := r.URL.Query()
	if !s.cfg.Media.VerifySignedURL(id, query.Get("exp"), query.Get("sig")) {
		writeError(w, http.StatusForbidden, "invalid or expired signature")
		return
	}
	s.serveMediaAsset(w, r, id)
}

// handlePublicMedia 提供长期稳定的公开只读地址；删除素材后立即返回 404。
func (s *Server) handlePublicMedia(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Media == nil {
		writeError(w, http.StatusServiceUnavailable, "media service unavailable")
		return
	}
	s.serveMediaAsset(w, r, r.PathValue("id"))
}

func (s *Server) serveMediaAsset(w http.ResponseWriter, r *http.Request, id string) {
	asset, err := s.cfg.Media.Get(r.Context(), id)
	if err != nil {
		s.writeMediaError(w, "get media content", err)
		return
	}
	if asset.StorageKind == "cos" {
		signed, presignErr := s.cfg.Media.Presign(r.Context(), asset)
		if presignErr != nil {
			s.logError("presign media", presignErr)
			writeError(w, http.StatusBadGateway, "storage unavailable")
			return
		}
		http.Redirect(w, r, signed, http.StatusFound)
		return
	}

	reader, _, err := s.cfg.Media.Open(r.Context(), asset)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "media object not found")
		return
	}
	if err != nil {
		s.logError("open media", err)
		writeError(w, http.StatusBadGateway, "storage unavailable")
		return
	}
	defer reader.Close()
	seeker, ok := reader.(io.ReadSeeker)
	if !ok {
		writeError(w, http.StatusInternalServerError, "local media does not support seeking")
		return
	}
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// ServeContent 支持 HEAD 与 Range，视频可直接拖动进度。
	http.ServeContent(w, r, "", asset.CreatedAt, seeker)
}

func (s *Server) writeMediaError(w http.ResponseWriter, action string, err error) {
	switch {
	case errors.Is(err, media.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, database.ErrMediaNotFound):
		writeError(w, http.StatusNotFound, "media not found")
	default:
		var appErr *apperr.Error
		if errors.As(err, &appErr) && appErr.Code == apperr.CodeInvalidArgument {
			writeError(w, http.StatusBadRequest, appErr.Message)
			return
		}
		s.logError(action, err)
		writeError(w, http.StatusInternalServerError, "media operation failed")
	}
}
