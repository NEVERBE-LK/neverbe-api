package httputil

import (
	"encoding/json"
	"io"
	"mime/multipart"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
)

// Pagination holds standardized page/limit query parameters.
type Pagination struct {
	Page   int
	Size   int
	Offset int
	Search string
	Status string
}

// ParsePagination parses `page`, `size` (or `limit`), `search`, and `status` query params safely.
func ParsePagination(c *gin.Context, defaultSize, maxSize int) Pagination {
	page := 1
	if raw := strings.TrimSpace(c.Query("page")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 {
			page = p
		}
	}

	size := defaultSize
	rawSize := strings.TrimSpace(c.Query("size"))
	if rawSize == "" {
		rawSize = strings.TrimSpace(c.Query("limit"))
	}
	if rawSize != "" {
		if s, err := strconv.Atoi(rawSize); err == nil && s > 0 {
			size = s
		}
	}
	if maxSize > 0 && size > maxSize {
		size = maxSize
	}

	status := strings.TrimSpace(strings.ToLower(c.Query("status")))
	search := strings.TrimSpace(c.Query("search"))

	return Pagination{
		Page:   page,
		Size:   size,
		Offset: (page - 1) * size,
		Search: search,
		Status: status,
	}
}

// BindPayload unifies JSON and multipart/form-data (`data` JSON field) request bodies.
func BindPayload(c *gin.Context, dst any) error {
	ct := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.Contains(ct, "multipart/form-data") || strings.Contains(ct, "application/x-www-form-urlencoded") {
		if raw := strings.TrimSpace(c.PostForm("data")); raw != "" {
			if err := json.Unmarshal([]byte(raw), dst); err != nil {
				return apperror.BadRequest("Invalid JSON in 'data' form field")
			}
			return nil
		}
		if err := c.ShouldBind(dst); err != nil {
			return apperror.BadRequest("Invalid form payload")
		}
		return nil
	}

	if err := c.ShouldBindJSON(dst); err != nil {
		return apperror.BadRequest("Invalid JSON request body")
	}
	return nil
}

// UploadedFile holds buffered file bytes read from a multipart upload field.
type UploadedFile struct {
	Filename    string
	ContentType string
	Data        []byte
}

// ReadUpload reads an optional multipart file field into memory (maxBytes <= 0 defaults to 10 MiB).
func ReadUpload(c *gin.Context, field string, maxBytes int64) (*UploadedFile, error) {
	fh, err := c.FormFile(field)
	if err != nil {
		return nil, nil
	}
	return readFileHeader(fh, maxBytes)
}

// ReadUploads reads all multipart files for a field name (e.g. `images` or `thumbnail`).
func ReadUploads(c *gin.Context, field string, maxBytes int64) ([]*UploadedFile, error) {
	form, err := c.MultipartForm()
	if err != nil || form == nil {
		return nil, nil
	}
	headers := form.File[field]
	if len(headers) == 0 {
		return nil, nil
	}
	out := make([]*UploadedFile, 0, len(headers))
	for _, fh := range headers {
		f, err := readFileHeader(fh, maxBytes)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

func readFileHeader(fh *multipart.FileHeader, maxBytes int64) (*UploadedFile, error) {
	if maxBytes <= 0 {
		maxBytes = 10 << 20
	}
	if fh.Size > maxBytes {
		return nil, apperror.BadRequest("Uploaded file exceeds size limit")
	}
	src, err := fh.Open()
	if err != nil {
		return nil, apperror.BadRequest("Failed to open uploaded file")
	}
	defer src.Close()

	data, err := io.ReadAll(io.LimitReader(src, maxBytes+1))
	if err != nil {
		return nil, apperror.Internal("Failed to read uploaded file", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, apperror.BadRequest("Uploaded file exceeds size limit")
	}
	return &UploadedFile{
		Filename:    fh.Filename,
		ContentType: fh.Header.Get("Content-Type"),
		Data:        data,
	}, nil
}
