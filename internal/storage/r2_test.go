package storage

import "testing"

func TestResolveKeyAndPublicURL(t *testing.T) {
	prod := &R2Client{
		publicURL: "https://storage.neverbe.lk",
		keyPrefix: "",
	}
	if got := prod.PublicURL("/products/shoe.webp"); got != "https://storage.neverbe.lk/products/shoe.webp" {
		t.Fatalf("unexpected prod PublicURL: %q", got)
	}

	testingClient := &R2Client{
		publicURL: "https://storage.neverbe.lk",
		keyPrefix: "testing",
	}
	if got := testingClient.PublicURL("products/shoe.webp"); got != "https://storage.neverbe.lk/testing/products/shoe.webp" {
		t.Fatalf("unexpected testing PublicURL: %q", got)
	}
	if got := testingClient.PublicURL("testing/products/shoe.webp"); got != "https://storage.neverbe.lk/testing/products/shoe.webp" {
		t.Fatalf("unexpected double-prefixed PublicURL: %q", got)
	}
}
