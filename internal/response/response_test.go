package response

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
)

func TestResponseEnvelopesAndErrorMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	Success(c1, http.StatusCreated, map[string]string{"id": "br-1"}, "Created")
	if w1.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", w1.Code)
	}
	var env1 Envelope
	if err := json.Unmarshal(w1.Body.Bytes(), &env1); err != nil || !env1.Success || env1.Message != "Created" {
		t.Fatalf("unexpected success envelope: %+v (err=%v)", env1, err)
	}

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	HandleError(c2, apperror.NotFound("Item not found"))
	if w2.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w2.Code)
	}
	var env2 Envelope
	_ = json.Unmarshal(w2.Body.Bytes(), &env2)
	if env2.Success || env2.Message != "Item not found" {
		t.Fatalf("unexpected AppError envelope: %+v", env2)
	}

	// Unexpected raw error must map cleanly to 500 without leaking raw internal error text to client
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	HandleError(c3, errors.New("sensitive sql stack trace"))
	if w3.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w3.Code)
	}
	var env3 Envelope
	_ = json.Unmarshal(w3.Body.Bytes(), &env3)
	if env3.Message != "Internal Server Error" {
		t.Fatalf("expected sanitized 500 message, got %q", env3.Message)
	}
}
