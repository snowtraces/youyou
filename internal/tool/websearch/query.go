package websearch

import (
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// queryCandidates keeps the original query first. Only shorten queries when
// the remaining terms still express the same request; explicit operators,
// quoted phrases and exclusions are passed through without rewriting.
func queryCandidates(query string) []string {
	base := strings.Join(strings.Fields(query), " ")
	candidates := make([]string, 0, 4)
	seen := map[string]struct{}{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if value == "" {
			return
		}
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, value)
	}
	add(base)
	if hasExplicitSearchSyntax(base) {
		return candidates
	}

	normalized := strings.Join(strings.Fields(splitEnumerationClauses(stripLeadingQuestionWords(base))), " ")
	terms := splitQueryTerms(normalized)
	content := make([]string, 0, len(terms))
	for _, term := range terms {
		if !isQueryNoise(term) {
			content = append(content, term)
		}
	}
	if len(content) == 0 {
		return candidates
	}
	if len(content) > maxFallbackTerms {
		add(strings.Join(shortQueryTerms(content, maxFallbackTerms), " "))
	}
	core := strings.Join(content, " ")
	if core != base && len(content) <= maxFallbackTerms {
		add(core)
	}
	// A short CJK lead clause is usually the topic itself (for example
	// "2026年河南高考分数线"); ordinary English lead words are never used alone.
	// Candidates that would drop an explicit source preference are not safe.
	if len(content) > 1 && !containsSourceQualifier(content) && isCJKCoreTerm(content[0]) {
		add(content[0])
	}
	return candidates
}

var sourceQualifierTerms = map[string]struct{}{
	"官方": {}, "官网": {}, "权威": {}, "政府": {}, "教育厅": {}, "教育局": {},
	"教育考试院": {}, "招生考试院": {}, "official": {}, "government": {},
	"authority": {}, "authoritative": {},
}

func isSourceQualifier(term string) bool {
	_, ok := sourceQualifierTerms[strings.ToLower(strings.TrimSpace(term))]
	return ok
}

func containsSourceQualifier(terms []string) bool {
	for _, term := range terms {
		if isSourceQualifier(term) {
			return true
		}
	}
	return false
}

// shortQueryTerms keeps up to limit terms without dropping explicit source
// preferences. Non-qualifier terms retain their original relative order, while
// the qualifiers are appended so providers still see the user's constraint.
func shortQueryTerms(terms []string, limit int) []string {
	var qualifiers, topics []string
	for _, term := range terms {
		if isSourceQualifier(term) {
			qualifiers = append(qualifiers, term)
		} else {
			topics = append(topics, term)
		}
	}
	if len(qualifiers) == 0 {
		return terms[:limit]
	}
	slots := limit - len(qualifiers)
	if slots < 0 {
		slots = 0
	}
	if slots > len(topics) {
		slots = len(topics)
	}
	selected := make([]string, 0, slots+len(qualifiers))
	selected = append(selected, topics[:slots]...)
	selected = append(selected, qualifiers...)
	return selected
}

func splitQueryTerms(query string) []string {
	raw := strings.FieldsFunc(query, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",，。;；、!！?？|｜/\\()（）[]【】{}<>《》", r)
	})
	terms := make([]string, 0, len(raw))
	seen := map[string]struct{}{}
	for _, term := range raw {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		key := strings.ToLower(term)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		terms = append(terms, term)
	}
	return terms
}

var leadingQuestionWords = []string{
	"帮我查一下", "请问", "帮我", "查一下", "最新", "如何", "怎么", "什么是", "什么", "哪些", "为什么", "是否",
}

func stripLeadingQuestionWords(query string) string {
	value := strings.TrimSpace(query)
	for {
		changed := false
		for _, prefix := range leadingQuestionWords {
			if strings.HasPrefix(value, prefix) && len([]rune(value)) > len([]rune(prefix))+1 {
				value = strings.TrimSpace(strings.TrimPrefix(value, prefix))
				changed = true
				break
			}
		}
		if !changed {
			return value
		}
	}
}

// splitEnumerationClauses handles common no-space Chinese lists such as
// "录取控制分数线及一分一段表". A connector is only split when the left clause
// is long enough and the right side starts with a number or Chinese numeral.
func splitEnumerationClauses(query string) string {
	runes := []rune(query)
	start := 0
	out := make([]rune, 0, len(runes)+2)
	for i, r := range runes {
		if !strings.ContainsRune("及和与或", r) || i-start < 6 || i+1 >= len(runes) || !isEnumerationStart(runes[i+1]) {
			continue
		}
		out = append(out, runes[start:i]...)
		out = append(out, ' ')
		start = i + 1
	}
	if start == 0 {
		return query
	}
	out = append(out, runes[start:]...)
	return string(out)
}

func isEnumerationStart(r rune) bool {
	return unicode.IsDigit(r) || strings.ContainsRune("一二三四五六七八九十百千万零两", r)
}

func isCJKCoreTerm(term string) bool {
	hasCJK := false
	for _, r := range term {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			return false
		}
		if isCJK(r) {
			hasCJK = true
		}
	}
	return hasCJK && len([]rune(term)) >= 4
}

func hasExplicitSearchSyntax(query string) bool {
	if strings.ContainsAny(query, `"'“”‘’()[]{}`) {
		return true
	}
	for _, field := range strings.Fields(query) {
		if isSearchOperatorField(field) {
			return true
		}
	}
	return false
}

func isSearchOperatorField(field string) bool {
	field = strings.ToLower(strings.Trim(field, "()[]{},，。;；\"'“”‘’"))
	if field == "or" || field == "and" || field == "not" {
		return true
	}
	if (strings.HasPrefix(field, "-") || strings.HasPrefix(field, "+")) && len([]rune(field)) > 1 {
		return true
	}
	if colon := strings.IndexByte(field, ':'); colon > 0 {
		prefix := field[:colon]
		for _, r := range prefix {
			if r < 'a' || r > 'z' {
				return false
			}
		}
		return prefix != ""
	}
	return false
}

func stripSearchOperatorTerms(query string) string {
	fields := strings.Fields(query)
	kept := make([]string, 0, len(fields))
	for _, field := range fields {
		if !isSearchOperatorField(field) {
			kept = append(kept, strings.Trim(field, "()[]{}\"'“”‘’"))
		}
	}
	return strings.Join(kept, " ")
}

var queryStopwords = map[string]struct{}{
	"a": {}, "an": {}, "and": {}, "are": {}, "as": {}, "at": {}, "be": {}, "by": {},
	"for": {}, "from": {}, "how": {}, "in": {}, "is": {}, "it": {}, "of": {}, "on": {},
	"or": {}, "that": {}, "the": {}, "this": {}, "to": {}, "was": {}, "were": {},
	"what": {}, "when": {}, "where": {}, "which": {}, "who": {}, "with": {},
}

var queryNoiseWords = map[string]struct{}{
	"latest": {}, "newest": {}, "new": {}, "top": {}, "best": {},
	"info": {}, "information": {}, "news": {}, "update": {}, "updates": {},
	"fix": {}, "fixes": {}, "fixing": {}, "solve": {}, "solving": {},
	"use": {}, "using": {}, "install": {}, "installing": {}, "download": {}, "downloading": {},
	"最新": {}, "目前": {}, "现在": {}, "请问": {}, "帮我": {}, "查一下": {},
	"怎么": {}, "如何": {}, "什么": {}, "哪些": {}, "为什么": {}, "是否": {}, "可以": {},
	"以及": {}, "还有": {}, "或者": {},
}

func isQueryNoise(token string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	if _, stop := queryStopwords[token]; stop {
		return true
	}
	_, noise := queryNoiseWords[token]
	return noise
}

// resultsMatchQuery rejects provider fallback pages that share little with the
// current query. Latin identifiers use word boundaries, CJK uses bigrams, and
// non-year numbers/mixed identifiers must retain their exact value. The first
// substantive token is the topic anchor; four-digit years alone cannot make an
// unrelated batch pass.
func resultsMatchQuery(query string, results []searchResult) bool {
	tokens := queryTokens(query)
	if len(tokens) == 0 {
		return true
	}
	usable := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if !isYearToken(token) {
			usable = append(usable, token)
		}
	}
	if len(usable) == 0 {
		usable = tokens
	}
	var haystack strings.Builder
	for _, result := range results {
		haystack.WriteString(strings.ToLower(result.Title))
		haystack.WriteByte(' ')
		haystack.WriteString(strings.ToLower(result.Snippet))
		haystack.WriteByte(' ')
	}
	text := haystack.String()
	matched := make([]bool, len(usable))
	matchedCount := 0
	for i, token := range usable {
		matched[i] = tokenAppearsInText(text, token)
		if matched[i] {
			matchedCount++
		}
	}
	if !matched[0] {
		return false
	}
	for i, token := range usable {
		if strings.IndexFunc(token, unicode.IsDigit) >= 0 && !matched[i] {
			return false
		}
	}
	return matchedCount*100 >= len(usable)*minQueryCoveragePct
}

func isYearToken(token string) bool {
	if len(token) != 4 {
		return false
	}
	year := 0
	for _, r := range token {
		if r < '0' || r > '9' {
			return false
		}
		year = year*10 + int(r-'0')
	}
	return year >= 1900 && year <= 2099
}

func tokenAppearsInText(text, token string) bool {
	if hasCJK(token) {
		return strings.Contains(text, token)
	}
	offset := 0
	for offset < len(text) {
		index := strings.Index(text[offset:], token)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(token)
		beforeOK := start == 0 || !isWordContinuation(lastRune(text[:start]))
		afterOK := end == len(text) || !isWordContinuation(firstRune(text[end:]))
		if beforeOK && afterOK {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		if size < 1 {
			size = 1
		}
		offset = start + size
	}
	return false
}

func lastRune(text string) rune {
	r, _ := utf8.DecodeLastRuneInString(text)
	return r
}

func firstRune(text string) rune {
	r, _ := utf8.DecodeRuneInString(text)
	return r
}

func isWordContinuation(r rune) bool {
	return !isCJK(r) && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_')
}

func hasCJK(value string) bool {
	for _, r := range value {
		if isCJK(r) {
			return true
		}
	}
	return false
}

func queryTokens(query string) []string {
	query = strings.ToLower(stripLeadingQuestionWords(stripSearchOperatorTerms(query)))
	query = separateDateUnits(query)
	tokens := make([]string, 0, 12)
	seen := map[string]struct{}{}
	add := func(token string) {
		if token == "" {
			return
		}
		if _, exists := seen[token]; exists {
			return
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	latin := make([]rune, 0, 16)
	cjk := make([]rune, 0, 16)
	flushLatin := func() {
		if len(latin) >= 2 {
			token := string(latin)
			if !isQueryNoise(token) {
				add(token)
			}
		}
		latin = latin[:0]
	}
	flushCJK := func() {
		// Single CJK characters such as 年/月/日 match almost every default
		// page; only bigrams are distinctive enough to count.
		for i := 0; i+1 < len(cjk); i++ {
			add(string(cjk[i : i+2]))
		}
		cjk = cjk[:0]
	}
	for _, r := range query {
		switch {
		case isCJK(r):
			flushLatin()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			if len(latin) > 0 && unicode.IsDigit(latin[len(latin)-1]) && unicode.IsLetter(r) {
				// Keep compact versions such as ipv6/gpt4o intact, but split
				// "10月LPR" / "10LPR" into "10" and "lpr".
				trailingDigits := 0
				for i := len(latin) - 1; i >= 0 && unicode.IsDigit(latin[i]); i-- {
					trailingDigits++
				}
				if trailingDigits > 1 {
					flushLatin()
				}
			}
			latin = append(latin, r)
		default:
			flushLatin()
			flushCJK()
		}
	}
	flushLatin()
	flushCJK()
	if len(tokens) == 0 {
		// Very short technical queries such as "C++" or a single CJK term
		// cannot be segmented; match the compact query as one token instead.
		compact := strings.TrimSpace(query)
		if runes := []rune(compact); len(runes) > 0 && len(runes) <= 5 {
			for _, r := range runes {
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					return []string{compact}
				}
			}
		}
	}
	return tokens
}

func separateDateUnits(query string) string {
	var out strings.Builder
	previousWasDigit := false
	for _, r := range query {
		if unicode.IsSpace(r) {
			out.WriteRune(r)
			continue
		}
		if previousWasDigit && strings.ContainsRune("年月日号", r) {
			out.WriteByte(' ')
			out.WriteRune(r)
			out.WriteByte(' ')
			previousWasDigit = false
			continue
		}
		out.WriteRune(r)
		previousWasDigit = unicode.IsDigit(r)
	}
	return out.String()
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func filterResultsByQueryConstraints(query string, results []searchResult) []searchResult {
	sites := querySiteConstraints(query)
	if len(sites) == 0 {
		return results
	}
	filtered := make([]searchResult, 0, len(results))
	for _, result := range results {
		parsed, err := url.Parse(result.URL)
		if err != nil {
			continue
		}
		host := strings.ToLower(parsed.Hostname())
		for _, site := range sites {
			if host == site || strings.HasSuffix(host, "."+site) {
				filtered = append(filtered, result)
				break
			}
		}
	}
	return filtered
}

func querySiteConstraints(query string) []string {
	var sites []string
	for _, field := range strings.Fields(strings.ToLower(query)) {
		field = strings.Trim(field, "()[]{},，。;；\"'“”‘’")
		if !strings.HasPrefix(field, "site:") {
			continue
		}
		domain := strings.TrimPrefix(field, "site:")
		domain = strings.TrimPrefix(domain, "*.")
		if slash := strings.IndexByte(domain, '/'); slash >= 0 {
			domain = domain[:slash]
		}
		if domain == "" {
			continue
		}
		if parsed, err := url.Parse("//" + domain); err == nil && parsed.Hostname() != "" {
			sites = append(sites, strings.ToLower(parsed.Hostname()))
		}
	}
	return sites
}

func engineBudget(engine string) time.Duration {
	switch engine {
	case "bing":
		return 12 * time.Second
	case "anysearch", "exa":
		return 7 * time.Second
	case "keenable", "firecrawl":
		return 5 * time.Second
	case "duckduckgo":
		return 4 * time.Second
	default:
		return defaultSearchTimeout
	}
}
