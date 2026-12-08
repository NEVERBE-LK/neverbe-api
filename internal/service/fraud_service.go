package service

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"

	"server/internal/repository"
)

// FraudService evaluates NEVERBE's multi-signal in-house fraud risk model:
// telecom carrier/pattern validation, email & random-handle analysis, keyboard-smash & n-gram perplexity,
// address Shannon entropy & Sri Lankan postal checks, and decrypted internal order/velocity/blacklist history.
type FraudService struct {
	orderRepo *repository.OrderRepository
}

// NewFraudService creates an in-house FraudService.
func NewFraudService(orderRepo *repository.OrderRepository) *FraudService {
	return &FraudService{orderRepo: orderRepo}
}

// CustomerFormData represents customer inputs sent to POST /web/fraud-check.
type CustomerFormData struct {
	Phone     string `json:"phone"`
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Address   string `json:"address"`
	City      string `json:"city"`
	Zip       string `json:"zip"`
}

var (
	disposableEmailDomains = map[string]bool{
		"mailinator.com": true, "10minutemail.com": true, "10minutemail.net": true, "tempmail.com": true,
		"guerrillamail.com": true, "guerrillamail.org": true, "throwawaymail.com": true, "yopmail.com": true,
		"yopmail.fr": true, "trashmail.com": true, "trashmail.net": true, "getnada.com": true,
		"dispostable.com": true, "mailnesia.com": true, "maildrop.cc": true, "sharklasers.com": true,
		"binkmail.com": true, "safetymail.info": true, "temp-mail.org": true, "temp-mail.io": true,
		"fakemailgenerator.com": true, "emailondeck.com": true, "mohmal.com": true, "emailfake.com": true,
		"mail.tm": true, "burnermail.io": true, "inboxkitten.com": true, "guerrillamailblock.com": true,
	}
	typoEmailDomains = map[string]string{
		"gmal.com": "gmail.com", "gamil.com": "gmail.com", "gmial.com": "gmail.com",
		"gmai.com": "gmail.com", "gmail.con": "gmail.com", "gnail.com": "gmail.com",
		"yaho.com": "yahoo.com", "yahooo.com": "yahoo.com", "yhoo.com": "yahoo.com",
		"hotmal.com": "hotmail.com", "hotmial.com": "hotmail.com", "outlok.com": "outlook.com",
		"iclod.com": "icloud.com",
	}
	junkWordSet = map[string]bool{
		"test": true, "testing": true, "tester": true, "asdf": true, "asdfg": true,
		"qwerty": true, "zxcv": true, "admin": true, "user": true, "fake": true,
		"dummy": true, "demo": true, "sample": true, "null": true, "undefined": true,
		"none": true, "nil": true, "na": true, "anonymous": true, "unknown": true,
		"aaa": true, "xxx": true, "abc": true,
	}
	keyboardWalkSequences = []string{
		"qwerty", "qwert", "werty", "ertyu", "rtyui", "tyuio", "yuiop",
		"asdfg", "asdf", "sdfgh", "dfghj", "fghjk", "ghjkl",
		"zxcvb", "zxcv", "xcvbn", "cvbnm",
		"12345", "23456", "34567", "45678", "56789", "98765", "87654", "76543", "65432", "54321",
	}
	junkNameRegexps = []*regexp.Regexp{
		regexp.MustCompile(`^\w$`),
		regexp.MustCompile(`^\d+$`),
		regexp.MustCompile(`[!@#$%^&*()_+={}\[\]:;<>?,]`),
	}
	dummyPhoneRegexps = []*regexp.Regexp{
		regexp.MustCompile(`07[0-8]1234567`),
		regexp.MustCompile(`07[0-8]7654321`),
		regexp.MustCompile(`07[0-8]0000000`),
		regexp.MustCompile(`07[0-8]1111111`),
		regexp.MustCompile(`07[0-8]9999999`),
		regexp.MustCompile(`07[0-8]1212121`),
		regexp.MustCompile(`07[0-8]0770770`),
	}
	slMobileCarriers = map[string]string{
		"070": "Mobitel",
		"071": "Mobitel",
		"072": "Hutch",
		"074": "Dialog",
		"075": "Airtel",
		"076": "Dialog",
		"077": "Dialog",
		"078": "Hutch",
	}
	nonAlphaRegexp      = regexp.MustCompile(`[^a-z]`)
	vowelRegexp         = regexp.MustCompile(`[aeiou]`)
	consonantRunRegexp  = regexp.MustCompile(`[bcdfghjklmnpqrstvwxyz]{5,}`)
	digitRegexp         = regexp.MustCompile(`\d+`)
	slZipRegexp         = regexp.MustCompile(`^\d{5}$`)
	addressKeywordRegex = regexp.MustCompile(`(?i)\b(no|house|flat|road|rd|street|st|lane|ln|mawatha|watte|place|pl|avenue|ave|garden|scheme|town|junction|villa|apartment|apt|floor)\b|#`)
)

// EvaluateFraudRisk executes NEVERBE's multi-signal in-house fraud analysis.
func (s *FraudService) EvaluateFraudRisk(ctx context.Context, data CustomerFormData, threshold int) map[string]any {
	if threshold <= 0 {
		threshold = 50
	}

	local := s.calculateLocalFraudRisk(ctx, data, threshold)

	scaled, _ := local["finalScore"].(int)
	prob, _ := local["probability"].(float64)
	isHighRisk, _ := local["isHighRisk"].(bool)
	reasons := extractStrings(local["reasons"])
	if reasons == nil {
		reasons = []string{}
	}
	sub, _ := local["subScores"].(map[string]int)

	normPhone := normalizeSLDigits(data.Phone)
	carrier, isMobile := slMobileCarriers[safePrefix3(normPhone)]
	isDummy := normPhone != "" && matchesDummyPhone(normPhone)
	isValidPhone := len(normPhone) == 10 && isMobile && !isDummy

	lineType := "Invalid"
	if len(normPhone) == 10 && !isDummy {
		if isMobile {
			lineType = "Mobile"
		} else {
			lineType = "Landline"
			carrier = "Fixed Line"
		}
	}

	isDisposable := false
	if parts := strings.SplitN(strings.ToLower(strings.TrimSpace(data.Email)), "@", 2); len(parts) == 2 {
		isDisposable = disposableEmailDomains[parts[1]]
	}
	isSpammer := sub["historyScore"] >= 75

	riskLevel := "LOW"
	if scaled >= 80 || isSpammer {
		riskLevel = "CRITICAL"
	} else if scaled >= 60 {
		riskLevel = "HIGH"
	} else if scaled >= 35 {
		riskLevel = "MEDIUM"
	}

	actionRequired := "NONE"
	noticeMessage := ""
	if isHighRisk {
		actionRequired = "PREPAY_DELIVERY_FEE"
		noticeMessage = "Due to high return/spam risk on past network activity, delivery fee prepayment is required for COD orders."
	}

	return map[string]any{
		"isHighRisk":      isHighRisk,
		"fraudScore":      scaled,
		"probability":     prob,
		"localScore":      scaled,
		"entropyScore":    local["entropyScore"],
		"subScores":       sub,
		"matchedFields":   local["matchedFields"],
		"recentOrders24h": local["recentOrders24h"],
		"riskLevel":       riskLevel,
		"isValid":         isValidPhone,
		"isActive":        isValidPhone,
		"isDisposable":    isDisposable,
		"isSpammer":       isSpammer,
		"lineType":        lineType,
		"carrier":         carrier,
		"reasons":         reasons,
		"actionRequired":  actionRequired,
		"noticeMessage":   noticeMessage,
		"algorithm":       "LOGISTIC_SIGMOID_SHANNON_ENTROPY_V2",
	}
}

func (s *FraudService) calculateLocalFraudRisk(ctx context.Context, data CustomerFormData, threshold int) map[string]any {
	var reasons []string

	normPhone := normalizeSLDigits(data.Phone)
	normEmail := strings.ToLower(strings.TrimSpace(data.Email))
	normAddr := strings.ToLower(strings.TrimSpace(data.Address))
	normCity := strings.ToLower(strings.TrimSpace(data.City))
	firstName := strings.TrimSpace(data.FirstName)
	lastName := strings.TrimSpace(data.LastName)
	fullName := strings.TrimSpace(firstName + " " + lastName)

	phoneScore, phoneReasons := analyzePhoneRisk(normPhone)
	reasons = append(reasons, phoneReasons...)

	emailScore, emailReasons := analyzeEmailRisk(normEmail)
	reasons = append(reasons, emailReasons...)

	nameScore, nameReasons := analyzeNameRisk(firstName, lastName, fullName)
	reasons = append(reasons, nameReasons...)

	addressScore, entropyPenalty, addrReasons := analyzeAddressRisk(normAddr, normCity, strings.TrimSpace(data.Zip))
	reasons = append(reasons, addrReasons...)

	historyScore, trustBonus, recentOrders24h := 0, 0, 0
	isBlacklisted := false
	var matchedFields any
	if s.orderRepo != nil {
		if hist, err := s.orderRepo.EvaluateCustomerRisk(ctx, normPhone, normEmail, fullName, normAddr); err == nil {
			matchedFields = hist["matchedFields"]
			if bl, _ := hist["isBlacklisted"].(bool); bl {
				isBlacklisted = true
				historyScore += 75
				blRsn, _ := hist["blacklistReason"].(string)
				if blRsn == "" {
					blRsn = "Manual Blacklist"
				}
				reasons = append(reasons, fmt.Sprintf("Flagged in NEVERBE Internal Spammer Blacklist (%s)", blRsn))
			}
			refused, _ := hist["refusedCodCount"].(int)
			succ, _ := hist["successfulOrders"].(int)
			cancelled, _ := hist["cancelledCount"].(int)
			pendingCod, _ := hist["pendingCodCount"].(int)
			recentOrders24h, _ = hist["recentOrders24h"].(int)
			addrMatch, _ := hist["addressMatch"].(bool)

			if refused > 0 {
				add := refused * 45
				if add > 90 {
					add = 90
				}
				historyScore += add
				reasons = append(reasons, fmt.Sprintf("Customer has %d past refused COD / uncollected parcel RTO record(s)", refused))
			}
			if addrMatch && refused > 0 {
				historyScore += 25
				reasons = append(reasons, "Street address matches past refused COD delivery location")
			}
			if pendingCod >= 2 {
				historyScore += 25
				reasons = append(reasons, fmt.Sprintf("Customer has %d concurrent unfulfilled orders", pendingCod))
			}
			if recentOrders24h >= 3 {
				historyScore += 35
				reasons = append(reasons, fmt.Sprintf("High 24-hour order velocity (%d orders in last 24h)", recentOrders24h))
			}
			if cancelled >= 3 && succ == 0 {
				historyScore += 25
				reasons = append(reasons, fmt.Sprintf("Repeated order cancellations (%d cancelled, 0 completed)", cancelled))
			}
			if !isBlacklisted && succ >= 2 && refused == 0 && recentOrders24h < 3 {
				trustBonus = succ * 20
				if trustBonus > 50 {
					trustBonus = 50
				}
				reasons = append(reasons, fmt.Sprintf("Verified repeat customer with %d successfully delivered orders", succ))
			}
		}
	}

	rawSum := phoneScore + emailScore + addressScore + nameScore + historyScore + entropyPenalty - trustBonus
	prob, scaled := logisticProbability(float64(rawSum))
	isHighRisk := scaled >= threshold || isBlacklisted || historyScore >= 75
	return map[string]any{
		"finalScore":      scaled,
		"isHighRisk":      isHighRisk,
		"probability":     prob,
		"entropyScore":    shannonEntropy(strings.TrimSpace(fullName + " " + normAddr + " " + normEmail)),
		"recentOrders24h": recentOrders24h,
		"matchedFields":   matchedFields,
		"subScores": map[string]int{
			"phoneScore":     phoneScore,
			"emailScore":     emailScore,
			"addressScore":   addressScore,
			"nameScore":      nameScore,
			"historyScore":   historyScore,
			"entropyPenalty": entropyPenalty,
			"trustBonus":     trustBonus,
		},
		"reasons": reasons,
	}
}

func analyzePhoneRisk(normPhone string) (int, []string) {
	if normPhone == "" {
		return 50, []string{"Missing customer phone number"}
	}
	var score int
	var reasons []string

	if len(normPhone) != 10 {
		score += 35
		reasons = append(reasons, "Invalid mobile number length")
	} else {
		prefix := normPhone[:3]
		if _, ok := slMobileCarriers[prefix]; !ok {
			score += 30
			reasons = append(reasons, fmt.Sprintf("Non-mobile / fixed landline prefix (%s) used for mobile delivery SMS", prefix))
		}
	}
	if matchesDummyPhone(normPhone) {
		score += 45
		reasons = append(reasons, "Sequential or low-diversity dummy phone number pattern")
	}
	return score, reasons
}

func analyzeEmailRisk(normEmail string) (int, []string) {
	if normEmail == "" {
		return 0, nil
	}
	var score int
	var reasons []string

	parts := strings.SplitN(normEmail, "@", 2)
	if len(parts) != 2 || parts[0] == "" || !strings.Contains(parts[1], ".") {
		return 35, []string{"Malformed customer email address"}
	}
	local, dom := parts[0], parts[1]

	if disposableEmailDomains[dom] {
		score += 40
		reasons = append(reasons, "Disposable or temporary burner email domain")
	}
	if corr, ok := typoEmailDomains[dom]; ok {
		score += 20
		reasons = append(reasons, fmt.Sprintf("Suspicious email domain typo (%s -> %s)", dom, corr))
	}
	cleanLocal := nonAlphaRegexp.ReplaceAllString(local, "")
	if junkWordSet[cleanLocal] || strings.HasPrefix(local, "test") || strings.HasPrefix(local, "fake") {
		score += 35
		reasons = append(reasons, "Test / placeholder email local part")
	}
	if strings.Contains(local, "+") {
		score += 15
		reasons = append(reasons, "Email sub-address (+alias) detected")
	}
	if len(local) >= 8 {
		digits := 0
		for _, ch := range local {
			if ch >= '0' && ch <= '9' {
				digits++
			}
		}
		if float64(digits)/float64(len(local)) >= 0.6 {
			score += 20
			reasons = append(reasons, "Auto-generated numeric email handle pattern")
		}
	}
	return score, reasons
}

func analyzeNameRisk(firstName, lastName, fullName string) (int, []string) {
	var score int
	var reasons []string

	if firstName == "" {
		score += 20
		reasons = append(reasons, "Missing first name")
	}
	if lastName == "" {
		score += 15
		reasons = append(reasons, "Single-word name provided (missing last name)")
	}
	if fullName == "" {
		return score, reasons
	}

	lowerFirst := strings.ToLower(firstName)
	lowerLast := strings.ToLower(lastName)
	if junkWordSet[lowerFirst] || junkWordSet[lowerLast] ||
		matchesAnyRegex(firstName, junkNameRegexps) || matchesAnyRegex(lastName, junkNameRegexps) {
		score += 35
		reasons = append(reasons, "Suspicious or fake name pattern detected")
	}

	if hasKeyboardWalk(fullName) {
		score += 30
		reasons = append(reasons, "Keyboard-smash / walk sequence detected in name")
	}
	if consonantRunRegexp.MatchString(nonAlphaRegexp.ReplaceAllString(strings.ToLower(fullName), "")) {
		score += 25
		reasons = append(reasons, "Unpronounceable consonant cluster in customer name")
	}
	if hasExcessiveCharRepeat(fullName, 4) {
		score += 25
		reasons = append(reasons, "Repeated character spamming in customer name")
	}
	if anom, rsn := textNaturalness(fullName); anom > 0 {
		score += int(math.Round(anom * 25))
		reasons = append(reasons, fmt.Sprintf("Name perplexity anomaly (%s)", rsn))
	}
	return score, reasons
}

func analyzeAddressRisk(normAddr, normCity, zip string) (int, int, []string) {
	if normAddr == "" {
		return 50, 0, []string{"Missing street address"}
	}

	var addrScore, entropyPenalty int
	var reasons []string

	if len(normAddr) < 12 {
		addrScore += 35
		reasons = append(reasons, "Extremely short or incomplete street address (< 12 characters)")
	} else if !digitRegexp.MatchString(normAddr) && !addressKeywordRegex.MatchString(normAddr) {
		addrScore += 20
		reasons = append(reasons, "Street address missing house number or landmark identifier")
	}

	if normCity != "" && normAddr == normCity {
		addrScore += 30
		reasons = append(reasons, "City name duplicated as street address")
	}

	if hasKeyboardWalk(normAddr) || hasExcessiveCharRepeat(normAddr, 4) {
		entropyPenalty += 30
		reasons = append(reasons, "Synthetic keyboard-smash or repeated characters in address")
	}

	h := shannonEntropy(normAddr)
	if h < 2.0 && len(normAddr) > 15 {
		entropyPenalty += 30
		reasons = append(reasons, fmt.Sprintf("Low information entropy in street address (H=%.3f)", h))
	}

	fields := strings.Fields(normAddr)
	if len(fields) == 1 && junkWordSet[fields[0]] {
		addrScore += 40
		reasons = append(reasons, "Placeholder junk keyword used as address")
	} else if len(fields) >= 4 {
		uniq := make(map[string]struct{}, len(fields))
		for _, w := range fields {
			uniq[w] = struct{}{}
		}
		if float64(len(uniq))/float64(len(fields)) < 0.5 {
			entropyPenalty += 25
			reasons = append(reasons, "Excessive duplicate word repetition in street address")
		}
	}

	if zip != "" {
		if !slZipRegexp.MatchString(zip) {
			addrScore += 15
			reasons = append(reasons, "Invalid 5-digit Sri Lankan postal code format")
		} else if zip == "00000" || zip == "11111" || zip == "12345" || zip == "99999" || zip == "55555" {
			addrScore += 20
			reasons = append(reasons, "Dummy sequential or repeating postal code")
		}
	}

	return addrScore, entropyPenalty, reasons
}

func logisticProbability(raw float64) (float64, int) {
	z := (raw - 40.0) / 14.0
	prob := math.Round((1.0/(1.0+math.Exp(-z)))*10000) / 10000
	scaled := int(math.Round(prob * 100))
	if scaled < 0 {
		scaled = 0
	}
	if scaled > 100 {
		scaled = 100
	}
	return prob, scaled
}

func shannonEntropy(s string) float64 {
	s = strings.ReplaceAll(strings.ToLower(s), " ", "")
	if len(s) == 0 {
		return 0
	}
	freq := make(map[rune]int)
	n := 0
	for _, r := range s {
		freq[r]++
		n++
	}
	var ent float64
	for _, c := range freq {
		p := float64(c) / float64(n)
		ent -= p * math.Log2(p)
	}
	return math.Round(ent*1000) / 1000
}

func textNaturalness(text string) (float64, string) {
	if text == "" {
		return 0.8, "Empty input string"
	}
	clean := nonAlphaRegexp.ReplaceAllString(strings.ToLower(text), "")
	if len(clean) < 3 {
		return 0.6, "Input string too short (< 3 letters)"
	}
	vowels := len(vowelRegexp.FindAllString(clean, -1))
	ratio := float64(vowels) / float64(len(clean))
	if ratio < 0.15 || ratio > 0.70 {
		return 0.75, fmt.Sprintf("Unusual vowel distribution (%.0f%% vowels)", ratio*100)
	}
	return 0, ""
}

func safePrefix3(s string) string {
	if len(s) < 3 {
		return ""
	}
	return s[:3]
}

func normalizeSLDigits(phone string) string {
	d := NormalizePhone(phone)
	if strings.HasPrefix(d, "94") && len(d) >= 11 {
		return "0" + d[2:]
	}
	return d
}

func hasKeyboardWalk(s string) bool {
	lower := strings.ToLower(s)
	for _, seq := range keyboardWalkSequences {
		if strings.Contains(lower, seq) {
			return true
		}
	}
	return false
}

func hasExcessiveCharRepeat(s string, minRun int) bool {
	lower := strings.ToLower(s)
	var prev rune
	run := 0
	for _, ch := range lower {
		if ch == ' ' {
			run = 0
			prev = 0
			continue
		}
		if ch == prev {
			run++
			if run >= minRun {
				return true
			}
		} else {
			prev = ch
			run = 1
		}
	}
	return false
}

func matchesDummyPhone(normPhone string) bool {
	for _, re := range dummyPhoneRegexps {
		if re.MatchString(normPhone) {
			return true
		}
	}
	if len(normPhone) == 10 {
		sub := normPhone[3:] // 7-digit subscriber number
		// Same digit >= 5 consecutive times or <= 2 distinct digits in 7-digit subscriber portion
		run := 1
		distinct := map[byte]struct{}{sub[0]: {}}
		for i := 1; i < len(sub); i++ {
			distinct[sub[i]] = struct{}{}
			if sub[i] == sub[i-1] {
				run++
				if run >= 5 {
					return true
				}
			} else {
				run = 1
			}
		}
		if len(distinct) <= 2 {
			return true
		}
		// Sequential ascending or descending 6+ digit subscriber runs
		if strings.Contains("0123456789", sub[:6]) || strings.Contains("9876543210", sub[:6]) {
			return true
		}
	}
	return false
}

func matchesAnyRegex(s string, list []*regexp.Regexp) bool {
	for _, re := range list {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func extractStrings(v any) []string {
	list, _ := v.([]string)
	return list
}
