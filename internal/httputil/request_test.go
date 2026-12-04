package httputil

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestParsePagination(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/items?page=3&limit=500&search=%20Nike%20&status=%20ACTIVE%20", nil)

	pg := ParsePagination(c, 20, 100)
	if pg.Page != 3 || pg.Size != 100 || pg.Offset != 200 {
		t.Fatalf("unexpected clamped pagination: %+v", pg)
	}
	if pg.Search != "Nike" || pg.Status != "active" {
		t.Fatalf("expected trimmed search and lowercase status, got %+v", pg)
	}

	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodGet, "/items?page=-1&size=0", nil)
	pg2 := ParsePagination(c2, 15, 200)
	if pg2.Page != 1 || pg2.Size != 15 || pg2.Offset != 0 {
		t.Fatalf("expected safe defaults on invalid params, got %+v", pg2)
	}
}

func TestBindPayloadJSONAndMultipart(t *testing.T) {
	gin.SetMode(gin.TestMode)

	type samplePayload struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}

	// 1. JSON body
	c1, _ := gin.CreateTestContext(httptest.NewRecorder())
	c1.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"name":"Air Max","count":4}`))
	c1.Request.Header.Set("Content-Type", "application/json")
	var out1 samplePayload
	if err := BindPayload(c1, &out1); err != nil {
		t.Fatalf("JSON BindPayload failed: %v", err)
	}
	if out1.Name != "Air Max" || out1.Count != 4 {
		t.Fatalf("unexpected JSON decode result: %+v", out1)
	}

	// 2. Multipart/form-data `data` JSON field
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("data", `{"name":"Dunk Low","count":2}`)
	_ = mw.Close()

	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "/", &buf)
	c2.Request.Header.Set("Content-Type", mw.FormDataContentType())
	var out2 samplePayload
	if err := BindPayload(c2, &out2); err != nil {
		t.Fatalf("Multipart BindPayload failed: %v", err)
	}
	if out2.Name != "Dunk Low" || out2.Count != 2 {
		t.Fatalf("unexpected multipart decode result: %+v", out2)
	}

	// 3. Malformed multipart `data` returns 400 AppError
	var badBuf bytes.Buffer
	mwBad := multipart.NewWriter(&badBuf)
	_ = mwBad.WriteField("data", `{not-valid-json`)
	_ = mwBad.Close()
	c3, _ := gin.CreateTestContext(httptest.NewRecorder())
	c3.Request = httptest.NewRequest(http.MethodPost, "/", &badBuf)
	c3.Request.Header.Set("Content-Type", mwBad.FormDataContentType())
	var out3 samplePayload
	if err := BindPayload(c3, &out3); err == nil {
		t.Fatalf("expected error for invalid JSON in multipart data field")
	}
}
