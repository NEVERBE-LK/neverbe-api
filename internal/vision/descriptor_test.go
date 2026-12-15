package vision

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"server/internal/domain"
)

func encodeTestPNG(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// makeShoeLikeImage renders a synthetic asymmetric shoe silhouette on a studio background
// so color, spatial layout, and edge orientation are distinct per palette/shape.
func makeShoeLikeImage(bg, upper, sole color.RGBA, flip bool) []byte {
	w, h := 128, 128
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := bg
			sx := x
			if flip {
				sx = w - 1 - x
			}
			// Sole bar
			if y >= 82 && y <= 98 && sx >= 22 && sx <= 106 {
				c = sole
			}
			// Upper body + taller heel collar on the left
			if y >= 56 && y < 82 && sx >= 24 && sx <= 100 {
				if sx <= 58 || y >= 68 {
					c = upper
				}
			}
			if y >= 42 && y < 56 && sx >= 24 && sx <= 52 {
				c = upper
			}
			img.SetRGBA(x, y, c)
		}
	}
	return encodeTestPNG(img)
}

func TestComputeQueryViewsAndSimilarityMatchesColorShapeAndMirror(t *testing.T) {
	whiteBg := color.RGBA{248, 248, 248, 255}
	grayTable := color.RGBA{185, 178, 170, 255}

	redBlackTarget := makeShoeLikeImage(whiteBg, color.RGBA{200, 24, 24, 255}, color.RGBA{240, 240, 240, 255}, false)
	blueWhiteOther := makeShoeLikeImage(whiteBg, color.RGBA{22, 65, 195, 255}, color.RGBA{20, 20, 20, 255}, false)

	// Query is the red/white sneaker photographed on a gray table and flipped horizontally
	flippedRedQuery := makeShoeLikeImage(grayTable, color.RGBA{210, 30, 30, 255}, color.RGBA{235, 235, 235, 255}, true)

	targetDesc, err := ComputeDescriptor(redBlackTarget)
	if err != nil {
		t.Fatalf("ComputeDescriptor target failed: %v", err)
	}
	otherDesc, err := ComputeDescriptor(blueWhiteOther)
	if err != nil {
		t.Fatalf("ComputeDescriptor other failed: %v", err)
	}
	views, err := ComputeQueryViews(flippedRedQuery)
	if err != nil {
		t.Fatalf("ComputeQueryViews failed: %v", err)
	}

	simMatch := BestSimilarity(views, targetDesc)
	simOther := BestSimilarity(views, otherDesc)
	if simMatch <= simOther {
		t.Fatalf("expected matching mirrored red sneaker (%0.3f) > different blue sneaker (%0.3f)", simMatch, simOther)
	}
}

func TestIndexSearchRanksVisualMatchFirstOverHTTP(t *testing.T) {
	whiteBg := color.RGBA{250, 250, 250, 255}
	greenSneaker := makeShoeLikeImage(whiteBg, color.RGBA{24, 100, 52, 255}, color.RGBA{245, 242, 232, 255}, false)
	purpleSneaker := makeShoeLikeImage(whiteBg, color.RGBA{125, 40, 175, 255}, color.RGBA{30, 30, 30, 255}, false)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		switch r.URL.Path {
		case "/green.png":
			_, _ = w.Write(greenSneaker)
		case "/purple.png":
			_, _ = w.Write(purpleSneaker)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	products := []domain.Product{
		{
			ProductID: "ITM00001",
			Name:      "Purple Runner",
			Thumbnail: domain.ImageInfo{URL: srv.URL + "/purple.png"},
		},
		{
			ProductID: "ITM00002",
			Name:      "Forest Green Classic",
			Thumbnail: domain.ImageInfo{URL: srv.URL + "/green.png"},
		},
	}

	idx := NewIndex(nil)
	query := makeShoeLikeImage(color.RGBA{210, 210, 210, 255}, color.RGBA{28, 105, 55, 255}, color.RGBA{240, 238, 228, 255}, true)

	matches, err := idx.Search(context.Background(), products, query, 5)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %d", len(matches))
	}
	if matches[0].ProductID != "ITM00002" {
		t.Fatalf("expected ITM00002 (green sneaker) ranked #1, got %+v", matches)
	}
}
