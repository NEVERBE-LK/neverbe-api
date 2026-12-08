package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"server/internal/apperror"
	"server/internal/domain"
	"strings"
)

// ==================== AI (Gemini REST API) ====================

type geminiRequest struct {
	Contents []geminiContent `json:"contents"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (s *AnalyticsService) callGemini(ctx context.Context, model, prompt string) (string, error) {
	apiKey := strings.TrimSpace(s.cfg.GeminiAPIKey)
	if apiKey == "" {
		return "", apperror.Internal("GEMINI_API_KEY is not configured", nil)
	}
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", model, apiKey)
	bodyBytes, err := json.Marshal(geminiRequest{
		Contents: []geminiContent{{Parts: []geminiPart{{Text: prompt}}}},
	})
	if err != nil {
		return "", apperror.Internal("failed to encode Gemini request", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", apperror.Internal("failed to create Gemini request", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", apperror.Internal("Gemini API request failed", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", apperror.Internal("failed to read Gemini response", err)
	}
	var parsed geminiResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", apperror.Internal("invalid Gemini response JSON", err)
	}
	if resp.StatusCode >= 400 {
		msg := fmt.Sprintf("Gemini API returned status %d", resp.StatusCode)
		if parsed.Error != nil && parsed.Error.Message != "" {
			msg = parsed.Error.Message
		}
		return "", apperror.Internal(msg, nil)
	}
	if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return "", apperror.Internal("Gemini returned empty candidates", nil)
	}
	return strings.TrimSpace(parsed.Candidates[0].Content.Parts[0].Text), nil
}

func (s *AnalyticsService) GenerateDescription(ctx context.Context, input domain.GenerateDescriptionInput) (string, error) {
	if strings.TrimSpace(input.Name) == "" {
		return "", apperror.BadRequest("Product name is required")
	}
	isPromotion := strings.EqualFold(strings.TrimSpace(input.Category), "Promotion")
	maxLen := input.MaxLength
	if isPromotion && (maxLen <= 0 || maxLen > MaxPromotionDescriptionLength) {
		maxLen = MaxPromotionDescriptionLength
	}

	var details []string
	if isPromotion {
		details = append(details, "Campaign: "+strings.TrimSpace(input.Name))
	} else {
		details = append(details, "Product: "+strings.TrimSpace(input.Name))
	}
	if strings.TrimSpace(input.Brand) != "" {
		details = append(details, "Brand: "+strings.TrimSpace(input.Brand))
	}
	if strings.TrimSpace(input.Category) != "" {
		details = append(details, "Category: "+strings.TrimSpace(input.Category))
	}
	if len(input.Gender) > 0 {
		details = append(details, "Target audience: "+strings.Join(input.Gender, ", "))
	}
	if len(input.Tags) > 0 {
		details = append(details, "Tags/Keywords: "+strings.Join(input.Tags, ", "))
	}

	var prompt string
	if isPromotion {
		prompt = fmt.Sprintf(`You are a copywriter for a Sri Lankan footwear & apparel store called NeverBe.

Write a short, punchy campaign description based on:
%s

Requirements:
- Plain text only (no markdown, no headings, no bullet lists, no quotes)
- 1-2 short sentences highlighting the offer clearly
- Strictly %d characters or fewer including spaces
- Output ONLY the description text`, strings.Join(details, "\n"), maxLen)
	} else {
		prompt = fmt.Sprintf(`You are a professional e-commerce copywriter for a Sri Lankan fashion/lifestyle brand called NeverBe.

Write a compelling, SEO-friendly product description in Markdown format based on these details:
%s

Requirements:
- 2-3 short paragraphs (no headings)
- Use **bold** for key features or selling points
- Include a bullet list (using -) of 3-5 key features/benefits at the end
- Keep it concise, engaging, and conversion-optimized
- Tone: modern, premium, slightly aspirational
- Do NOT include the product name as a heading at the top
- Output ONLY the markdown description, nothing else`, strings.Join(details, "\n"))
	}

	desc, err := s.callGemini(ctx, "gemini-2.5-flash", prompt)
	if err != nil {
		return "", err
	}
	if maxLen > 0 {
		desc = trimToMaxRunes(desc, maxLen)
	}
	return desc, nil
}

func trimToMaxRunes(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if maxLen <= 0 || len(runes) <= maxLen {
		return s
	}
	if maxLen == 1 {
		return string(runes[:1])
	}
	clipped := string(runes[:maxLen-1])
	if idx := strings.LastIndexAny(clipped, " .!;"); idx > maxLen/2 {
		clipped = clipped[:idx]
	}
	clipped = strings.TrimRight(strings.TrimSpace(clipped), ",;:-.")
	if clipped == "" {
		return string(runes[:maxLen])
	}
	return clipped + "."
}

func (s *AnalyticsService) SuggestAttributes(ctx context.Context, input domain.SuggestAttributesInput) (*domain.SuggestAttributesOutput, error) {
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Product name is required for AI auto select")
	}
	var details []string
	details = append(details, "Product Name: "+strings.TrimSpace(input.Name))
	if strings.TrimSpace(input.Brand) != "" {
		details = append(details, "Brand: "+strings.TrimSpace(input.Brand))
	}
	if strings.TrimSpace(input.Category) != "" {
		details = append(details, "Category: "+strings.TrimSpace(input.Category))
	}
	if strings.TrimSpace(input.Description) != "" {
		details = append(details, "Description: "+strings.TrimSpace(input.Description))
	}

	prompt := fmt.Sprintf(`You are a professional e-commerce product categorization AI for a premium Sri Lankan fashion brand called NeverBe.

Based on the product details below, predict the best fitting attributes from the allowed option values.

Product Details:
%s

Allowed Options (Use exactly these values):
- gender (subset of): ["men", "women", "kids", "unisex"]
- occasion (subset of): ["casual", "formal", "business-casual", "sport", "party", "office", "beach", "lounge", "travel", "gym"]
- style (subset of): ["modern", "vintage", "streetwear", "minimalist", "boho", "athleisure", "classic", "grunge", "chic", "casual", "high-fashion"]
- season (subset of): ["summer", "winter", "spring", "autumn", "monsoon", "all-season"]
- fit (one of): ["regular", "slim", "oversized", "loose", "skinny", "relaxed", "athletic", "tailored", "boxy"]
- material (one of): ["cotton", "polyester", "linen", "nylon", "spandex", "viscose", "rayon", "satin", "velvet", "fleece", "knitwear", "leather", "suede", "canvas", "chiffon", "silk", "wool"]

Return ONLY a raw JSON object with the keys "gender", "occasion", "style", "season", "fit", and "material". 
Your output must be parseable JSON and nothing else. No markdown wrapping, no backticks.`, strings.Join(details, "\n"))

	text, err := s.callGemini(ctx, "gemini-2.5-flash", prompt)
	if err != nil {
		return nil, err
	}
	cleaned := strings.TrimSpace(text)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)

	var out domain.SuggestAttributesOutput
	if err := json.Unmarshal([]byte(cleaned), &out); err != nil {
		return nil, apperror.Internal("AI returned malformed JSON attributes", err)
	}
	if out.Gender == nil {
		out.Gender = []string{}
	}
	if out.Occasion == nil {
		out.Occasion = []string{}
	}
	if out.Style == nil {
		out.Style = []string{}
	}
	if out.Season == nil {
		out.Season = []string{}
	}
	return &out, nil
}
