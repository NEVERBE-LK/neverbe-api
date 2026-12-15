package handler

import (
	"encoding/base64"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/httputil"
)

const maxSearchImageBytes int64 = 6 << 20 // 6 MB

type imageSearchJSONPayload struct {
	ImageBase64 string `json:"imageBase64"`
	StockID     string `json:"stockId"`
	Limit       int    `json:"limit"`
}

func extractImageSearchPayload(c *gin.Context) (imageBytes []byte, stockID string, limit int, err error) {
	ct := strings.ToLower(c.ContentType())
	if strings.Contains(ct, "multipart/form-data") {
		file, upErr := httputil.ReadUpload(c, "image", maxSearchImageBytes)
		if upErr != nil {
			return nil, "", 0, upErr
		}
		if file == nil || len(file.Data) == 0 {
			return nil, "", 0, apperror.BadRequest("image file is required")
		}
		stockID = strings.TrimSpace(c.PostForm("stockId"))
		if stockID == "" {
			stockID = strings.TrimSpace(c.Query("stockId"))
		}
		rawLimit := strings.TrimSpace(c.PostForm("limit"))
		if rawLimit == "" {
			rawLimit = strings.TrimSpace(c.Query("limit"))
		}
		if parsed, convErr := strconv.Atoi(rawLimit); convErr == nil && parsed > 0 {
			limit = parsed
		}
		return file.Data, stockID, limit, nil
	}

	var body imageSearchJSONPayload
	if bindErr := httputil.BindPayload(c, &body); bindErr != nil {
		return nil, "", 0, bindErr
	}
	rawB64 := strings.TrimSpace(body.ImageBase64)
	if rawB64 == "" {
		return nil, "", 0, apperror.BadRequest("imageBase64 or multipart image is required")
	}
	if commaIdx := strings.Index(rawB64, ","); commaIdx >= 0 && strings.HasPrefix(rawB64[:commaIdx], "data:") {
		rawB64 = rawB64[commaIdx+1:]
	}
	decoded, decErr := base64.StdEncoding.DecodeString(rawB64)
	if decErr != nil {
		return nil, "", 0, apperror.BadRequest("invalid base64 image payload")
	}
	if int64(len(decoded)) > maxSearchImageBytes {
		return nil, "", 0, apperror.BadRequest("image exceeds 6MB limit")
	}
	return decoded, strings.TrimSpace(body.StockID), body.Limit, nil
}
