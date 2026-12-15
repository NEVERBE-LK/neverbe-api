package vision

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"server/internal/domain"
	"server/internal/storage"
)

const (
	defaultIndexTTL     = 5 * time.Minute
	maxImagesPerProduct = 4
	maxDownloadBytes    = 8 << 20
	fetchWorkers        = 4
)

func productKey(p domain.Product) string {
	if p.ProductID != "" {
		return p.ProductID
	}
	return p.ID
}

// MatchResult represents a visually matched product ordered by similarity score [0..1].
type MatchResult struct {
	ProductID string  `json:"productId"`
	Score     float64 `json:"score"`
}

type indexedEntry struct {
	descriptors []Descriptor
	sourceKey   string
	indexedAt   time.Time
}

// Index caches compact pure-Go visual descriptors for products in memory.
type Index struct {
	r2         *storage.R2Client
	httpClient *http.Client
	ttl        time.Duration

	mu      sync.RWMutex
	entries map[string]indexedEntry
}

// NewIndex creates a visual product index using optional R2 direct reads + HTTP fallback.
func NewIndex(r2 *storage.R2Client) *Index {
	return &Index{
		r2: r2,
		httpClient: &http.Client{
			Timeout: 6 * time.Second,
		},
		ttl:     defaultIndexTTL,
		entries: make(map[string]indexedEntry),
	}
}

// Invalidate removes cached descriptors for a product (or clears all when productID is empty).
func (idx *Index) Invalidate(productID string) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if productID == "" {
		idx.entries = make(map[string]indexedEntry)
		return
	}
	delete(idx.entries, productID)
}

// EnsureProducts ensures all supplied products have fresh cached descriptors.
func (idx *Index) EnsureProducts(ctx context.Context, products []domain.Product) {
	if idx == nil || len(products) == 0 {
		return
	}

	type workItem struct {
		productID string
		sourceKey string
		urls      []string
	}

	now := time.Now()
	var todo []workItem

	idx.mu.RLock()
	for _, p := range products {
		pid := productKey(p)
		if pid == "" {
			continue
		}
		urls := collectCandidateURLs(p)
		if len(urls) == 0 {
			continue
		}
		sig := strings.Join(urls, "|")
		if existing, ok := idx.entries[pid]; ok && existing.sourceKey == sig && now.Sub(existing.indexedAt) < idx.ttl {
			continue
		}
		todo = append(todo, workItem{
			productID: pid,
			sourceKey: sig,
			urls:      urls,
		})
	}
	idx.mu.RUnlock()

	if len(todo) == 0 {
		return
	}

	ch := make(chan workItem)
	var wg sync.WaitGroup
	workers := fetchWorkers
	if len(todo) < workers {
		workers = len(todo)
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range ch {
				descs := make([]Descriptor, 0, len(item.urls))
				for _, u := range item.urls {
					raw, err := idx.fetchImageBytes(ctx, u)
					if err != nil {
						continue
					}
					d, err := ComputeDescriptor(raw)
					if err != nil {
						continue
					}
					descs = append(descs, d)
				}
				idx.mu.Lock()
				idx.entries[item.productID] = indexedEntry{
					descriptors: descs,
					sourceKey:   item.sourceKey,
					indexedAt:   time.Now(),
				}
				idx.mu.Unlock()
			}
		}()
	}

	for _, item := range todo {
		select {
		case <-ctx.Done():
			break
		case ch <- item:
		}
	}
	close(ch)
	wg.Wait()
}

// Search matches raw query image bytes against cached descriptors for allowedProducts.
func (idx *Index) Search(ctx context.Context, products []domain.Product, queryBytes []byte, limit int) ([]MatchResult, error) {
	if idx == nil {
		return nil, fmt.Errorf("visual index is not initialized")
	}
	if limit <= 0 {
		limit = 12
	}

	views, err := ComputeQueryViews(queryBytes)
	if err != nil {
		return nil, err
	}

	idx.EnsureProducts(ctx, products)

	allowed := make(map[string]struct{}, len(products))
	for _, p := range products {
		if pid := productKey(p); pid != "" {
			allowed[pid] = struct{}{}
		}
	}

	idx.mu.RLock()
	results := make([]MatchResult, 0, len(allowed))
	for pid := range allowed {
		entry, ok := idx.entries[pid]
		if !ok || len(entry.descriptors) == 0 {
			continue
		}
		best := 0.0
		for _, desc := range entry.descriptors {
			if s := BestSimilarity(views, desc); s > best {
				best = s
			}
		}
		if best > 0 {
			results = append(results, MatchResult{
				ProductID: pid,
				Score:     best,
			})
		}
	}
	idx.mu.RUnlock()

	sort.Slice(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		return results[i].ProductID < results[j].ProductID
	})

	if len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

// RankProducts matches queryBytes against products and returns the matched products sorted by similarity.
func (idx *Index) RankProducts(ctx context.Context, products []domain.Product, queryBytes []byte, limit int) ([]domain.Product, error) {
	matches, err := idx.Search(ctx, products, queryBytes, limit)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]domain.Product, len(products))
	for _, p := range products {
		if pid := productKey(p); pid != "" {
			byID[pid] = p
		}
	}
	out := make([]domain.Product, 0, len(matches))
	for _, m := range matches {
		if p, ok := byID[m.ProductID]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (idx *Index) fetchImageBytes(ctx context.Context, rawURL string) ([]byte, error) {
	if idx.r2 != nil {
		if data, matched, err := idx.r2.DownloadByURL(ctx, rawURL, maxDownloadBytes); matched && err == nil && len(data) > 0 {
			return data, nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := idx.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("image fetch status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxDownloadBytes))
}

func collectCandidateURLs(p domain.Product) []string {
	seen := make(map[string]struct{})
	urls := make([]string, 0, maxImagesPerProduct)

	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" || len(urls) >= maxImagesPerProduct {
			return
		}
		lower := strings.ToLower(u)
		// Pure-Go decoders handle JPEG/PNG/GIF/WebP; skip .avif so variant JPEG/WebP images are used instead
		if strings.Contains(lower, ".avif") {
			return
		}
		if _, dup := seen[u]; dup {
			return
		}
		seen[u] = struct{}{}
		urls = append(urls, u)
	}

	add(p.Thumbnail.URL)
	for _, v := range p.Variants {
		for _, img := range v.Images {
			add(img.URL)
		}
	}
	return urls
}
