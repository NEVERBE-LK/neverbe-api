package router_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStorefrontMediaLifecycle(t *testing.T) {
	env := newTestEnv(t)

	// 1. Reject invalid slot
	wBad := env.authedJSON(http.MethodPost, "/api/v1/erp/settings/ecom-web/media", map[string]any{
		"slot":     "invalid_slot",
		"title":    "Bad Slot",
		"imageUrl": "https://test-storage.neverbe.lk/website/bad.jpg",
	})
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid slot, got %d (%s)", wBad.Code, wBad.Body.String())
	}

	// 2. Create hero_slide record cleanly via ERP endpoint
	wCreate := env.authedJSON(http.MethodPost, "/api/v1/erp/settings/ecom-web/media", map[string]any{
		"slot":              "hero_slide",
		"eyebrow":           "TEST CAMPAIGN",
		"title":             "Integration Hero",
		"subtitle":          "Testing DB storefront media",
		"ctaLabel":          "Shop Now",
		"ctaHref":           "/collections/products",
		"secondaryCtaLabel": "New Arrivals",
		"secondaryCtaHref":  "/collections/new-arrivals",
		"imageUrl":          "https://test-storage.neverbe.lk/website/test-hero.jpg",
		"altText":           "Test Hero",
		"order":             99,
		"isActive":          true,
	})
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating storefront media, got %d (%s)", wCreate.Code, wCreate.Body.String())
	}
	var created struct {
		ID       string `json:"id"`
		Slot     string `json:"slot"`
		Title    string `json:"title"`
		IsActive bool   `json:"isActive"`
	}
	if err := json.Unmarshal(wCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created media: %v", err)
	}
	if created.ID == "" || created.Slot != "hero_slide" || !created.IsActive {
		t.Fatalf("unexpected created payload: %+v", created)
	}
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM storefront_media WHERE ref = ?`, created.ID)
	})

	// 3. Public endpoint includes active hero_slide
	wPub := env.doReq(http.MethodGet, "/api/v1/web/storefront-media?slot=hero_slide", "", nil, "")
	if wPub.Code != http.StatusOK {
		t.Fatalf("expected 200 public storefront-media, got %d (%s)", wPub.Code, wPub.Body.String())
	}
	var pubList []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(wPub.Body.Bytes(), &pubList); err != nil {
		t.Fatalf("decode public list: %v", err)
	}
	found := false
	for _, it := range pubList {
		if it.ID == created.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected created media %s in public storefront-media list", created.ID)
	}

	// 4. Deactivate via PUT -> excluded from public, kept in ERP admin list
	wUpd := env.authedJSON(http.MethodPut, "/api/v1/erp/settings/ecom-web/media/"+created.ID, map[string]any{
		"slot":     "hero_slide",
		"title":    "Updated Hero Title",
		"isActive": false,
		"order":    100,
	})
	if wUpd.Code != http.StatusOK {
		t.Fatalf("expected 200 updating storefront media, got %d (%s)", wUpd.Code, wUpd.Body.String())
	}
	wPub2 := env.doReq(http.MethodGet, "/api/v1/web/storefront-media?slot=hero_slide", "", nil, "")
	var pubList2 []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(wPub2.Body.Bytes(), &pubList2)
	for _, it := range pubList2 {
		if it.ID == created.ID {
			t.Fatalf("inactive media %s leaked into public list", created.ID)
		}
	}

	wAdm := env.authedGet("/api/v1/erp/settings/ecom-web/media?slot=hero_slide")
	if wAdm.Code != http.StatusOK {
		t.Fatalf("expected 200 admin list, got %d", wAdm.Code)
	}
	var admList []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	_ = json.Unmarshal(wAdm.Body.Bytes(), &admList)
	foundAdmin := false
	for _, it := range admList {
		if it.ID == created.ID && it.Title == "Updated Hero Title" {
			foundAdmin = true
		}
	}
	if !foundAdmin {
		t.Fatalf("updated inactive item missing from ERP list")
	}

	// 5. Reject oversized storefront media uploads (> 200 KB)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("data", `{"slot":"hero_slide","title":"Too Large"}`)
	fw, _ := mw.CreateFormFile("image", "oversized.jpg")
	_, _ = fw.Write(bytes.Repeat([]byte("A"), 205*1024))
	_ = mw.Close()
	oversizedReq := httptest.NewRequest(http.MethodPost, "/api/v1/erp/settings/ecom-web/media", &mpBuf)
	oversizedReq.Header.Set("Content-Type", mw.FormDataContentType())
	oversizedReq.Header.Set("Authorization", "Bearer "+env.AdminToken)
	oversizedW := httptest.NewRecorder()
	env.Engine.ServeHTTP(oversizedW, oversizedReq)
	if oversizedW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >200KB upload, got %d (%s)", oversizedW.Code, oversizedW.Body.String())
	}

	// 6. Legacy sliders endpoint is removed
	if wSliders := env.doReq(http.MethodGet, "/api/v1/web/sliders", "", nil, ""); wSliders.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after removing /api/v1/web/sliders, got %d", wSliders.Code)
	}

	// 7. Delete via ERP endpoint
	wDel := env.doReq(http.MethodDelete, "/api/v1/erp/settings/ecom-web/media/"+created.ID, env.AdminToken, nil, "")
	if wDel.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting storefront media, got %d (%s)", wDel.Code, wDel.Body.String())
	}
}
