// Package readability implements a simplified Go port of @mozilla/readability
// for extracting primary article content, metadata, and clean text from HTML.
package readability

import (
	"bytes"
	"errors"
	"io"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const (
	defaultCharThreshold = 500
	minScoreTextLen      = 25
	maxParagraphBonus    = 3
)

// Article holds the extracted primary content and metadata of an HTML document.
type Article struct {
	Title       string
	Byline      string
	Excerpt     string
	SiteName    string
	Content     string
	TextContent string
	Length      int
}

// Options configures extraction behavior. Zero values use sensible defaults.
type Options struct {
	CharThreshold int
	KeepClasses   bool
	BaseURL       string
}

var (
	reUnlikelyCandidates = regexp.MustCompile(`(?i)-ad-|ai2html|banner|breadcrumbs|combx|comment|community|cover-wrap|disqus|extra|footer|gdpr|header|legends|menu|related|remark|replies|rss|shoutbox|sidebar|skyscraper|social|sponsor|supplemental|ad-break|agegate|pagination|pager|popup|yom-remote|nav|navbar|topbar|cookie|newsletter|recommend|widget|toolbar`)
	reOkMaybeCandidate   = regexp.MustCompile(`(?i)and|article|body|column|content|main|shadow`)
	rePositive           = regexp.MustCompile(`(?i)article|body|content|entry|hentry|h-entry|main|page|pagination|post|text|blog|story`)
	reNegative           = regexp.MustCompile(`(?i)-ad-|hidden|banner|combx|comment|com-|contact|foot|footer|footnote|gdpr|masthead|media|meta|outbrain|promo|related|scroll|share|shoutbox|sidebar|skyscraper|sponsor|shopping|tags|tool|widget|nav|menu|breadcrumb|copyright`)
	reHiddenStyle        = regexp.MustCompile(`(?i)display\s*:\s*none|visibility\s*:\s*hidden`)
	reSentenceEnd        = regexp.MustCompile(`[.!?。！？](\s|$)`)
	reTitleSeparator     = regexp.MustCompile(`\s+[\|\-–—•·»/]\s+`)
	reMultiSpace         = regexp.MustCompile(`[ \t\f\r]+`)
)

var (
	alwaysDropTags = map[string]bool{
		"script": true, "style": true, "noscript": true, "template": true,
		"svg": true, "iframe": true, "object": true, "embed": true,
		"applet": true, "canvas": true, "math": true,
	}
	cleanDropTags = map[string]bool{
		"form": true, "fieldset": true, "nav": true, "aside": true,
		"footer": true, "button": true, "input": true, "select": true,
		"textarea": true, "link": true, "meta": true,
	}
	blockTags = map[string]bool{
		"address": true, "article": true, "aside": true, "blockquote": true,
		"div": true, "dl": true, "dd": true, "dt": true, "fieldset": true,
		"figcaption": true, "figure": true, "footer": true, "form": true,
		"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
		"header": true, "hr": true, "li": true, "main": true, "nav": true,
		"ol": true, "p": true, "pre": true, "section": true, "table": true,
		"tbody": true, "td": true, "tfoot": true, "th": true, "thead": true,
		"tr": true, "ul": true, "br": true,
	}
	inlineContainerTags = map[string]bool{
		"p": true, "span": true, "a": true, "b": true, "i": true, "em": true,
		"strong": true, "code": true, "small": true, "mark": true, "sub": true,
		"sup": true, "abbr": true, "time": true, "label": true,
	}
	keepAttrs = map[string]bool{
		"href": true, "src": true, "alt": true, "title": true,
		"colspan": true, "rowspan": true,
	}
)

// Parse extracts an Article from an HTML stream.
func Parse(r io.Reader, opts ...Options) (*Article, error) {
	if r == nil {
		return nil, errors.New("readability: nil reader")
	}
	doc, err := html.Parse(r)
	if err != nil {
		return nil, err
	}
	return FromNode(doc, opts...)
}

// ParseHTML extracts an Article from a raw HTML string.
func ParseHTML(rawHTML string, opts ...Options) (*Article, error) {
	return Parse(strings.NewReader(rawHTML), opts...)
}

// FromNode extracts an Article from a parsed HTML document tree.
// The original document is cloned internally so callers' trees are not mutated.
func FromNode(doc *html.Node, opts ...Options) (*Article, error) {
	if doc == nil {
		return nil, errors.New("readability: nil node")
	}
	opt := Options{CharThreshold: defaultCharThreshold}
	if len(opts) > 0 {
		opt = opts[0]
		if opt.CharThreshold <= 0 {
			opt.CharThreshold = defaultCharThreshold
		}
	}
	var baseURL *url.URL
	if opt.BaseURL != "" {
		baseURL, _ = url.Parse(opt.BaseURL)
	}

	meta := extractMetadata(doc)

	// First pass: strict (with unlikely-candidate pruning).
	article := runPass(cloneNode(doc), meta, opt, baseURL, true)
	if article.Length >= opt.CharThreshold {
		return article, nil
	}

	// Second pass: lenient fallback (skip unlikely-candidate pruning).
	fallback := runPass(cloneNode(doc), meta, opt, baseURL, false)
	if fallback.Length > article.Length {
		return fallback, nil
	}
	return article, nil
}

func runPass(doc *html.Node, meta Article, opt Options, baseURL *url.URL, stripUnlikely bool) *Article {
	prepDocument(doc, stripUnlikely)

	body := findElement(doc, "body")
	if body == nil {
		body = doc
	}

	scores := map[*html.Node]float64{}
	scoreCandidates(body, scores)

	topCandidate := pickTopCandidate(body, scores)
	if topCandidate == nil {
		topCandidate = body
	}

	container := gatherSiblings(topCandidate, scores)
	cleanArticle(container, baseURL, opt.KeepClasses)

	var htmlBuf bytes.Buffer
	for child := container.FirstChild; child != nil; child = child.NextSibling {
		_ = html.Render(&htmlBuf, child)
	}
	text := extractText(container)
	length := utf8.RuneCountInString(text)

	excerpt := meta.Excerpt
	if excerpt == "" {
		excerpt = firstParagraphExcerpt(container, 200)
	}

	return &Article{
		Title:       meta.Title,
		Byline:      meta.Byline,
		Excerpt:     excerpt,
		SiteName:    meta.SiteName,
		Content:     strings.TrimSpace(htmlBuf.String()),
		TextContent: text,
		Length:      length,
	}
}

func extractMetadata(doc *html.Node) Article {
	var art Article
	var pageTitle string

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			switch tag {
			case "title":
				if pageTitle == "" {
					pageTitle = collapseSpaces(nodeText(n))
				}
			case "meta":
				key := strings.ToLower(strings.TrimSpace(getAttr(n, "property")))
				if key == "" {
					key = strings.ToLower(strings.TrimSpace(getAttr(n, "name")))
				}
				val := collapseSpaces(getAttr(n, "content"))
				if val == "" {
					return
				}
				switch key {
				case "og:title", "twitter:title":
					if art.Title == "" {
						art.Title = val
					}
				case "og:description", "description", "twitter:description":
					if art.Excerpt == "" {
						art.Excerpt = val
					}
				case "og:site_name":
					if art.SiteName == "" {
						art.SiteName = val
					}
				case "author", "article:author", "dc.creator", "byline":
					if art.Byline == "" {
						art.Byline = val
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	if art.Title == "" && pageTitle != "" {
		art.Title = cleanTitle(pageTitle, art.SiteName)
	}
	return art
}

func cleanTitle(raw, siteName string) string {
	raw = collapseSpaces(raw)
	if siteName != "" {
		parts := reTitleSeparator.Split(raw, -1)
		if len(parts) > 1 {
			last := strings.TrimSpace(parts[len(parts)-1])
			if strings.EqualFold(last, siteName) {
				return strings.TrimSpace(strings.Join(parts[:len(parts)-1], " - "))
			}
		}
	}
	parts := reTitleSeparator.Split(raw, -1)
	if len(parts) == 2 {
		a, b := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if utf8.RuneCountInString(a) > 3 && utf8.RuneCountInString(b) <= 30 {
			return a
		}
	}
	return raw
}

func prepDocument(root *html.Node, stripUnlikely bool) {
	var toRemove []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.CommentNode {
			toRemove = append(toRemove, n)
			return
		}
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			if alwaysDropTags[tag] || isHidden(n) {
				toRemove = append(toRemove, n)
				return
			}
			if stripUnlikely && tag != "html" && tag != "body" && tag != "article" && tag != "main" {
				matchStr := getAttr(n, "class") + " " + getAttr(n, "id")
				if strings.TrimSpace(matchStr) != "" &&
					reUnlikelyCandidates.MatchString(matchStr) &&
					!reOkMaybeCandidate.MatchString(matchStr) {
					toRemove = append(toRemove, n)
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	for _, n := range toRemove {
		removeNode(n)
	}
}

func isHidden(n *html.Node) bool {
	if hasAttr(n, "hidden") {
		return true
	}
	if strings.EqualFold(getAttr(n, "aria-hidden"), "true") {
		return true
	}
	style := getAttr(n, "style")
	return style != "" && reHiddenStyle.MatchString(style)
}

func scoreCandidates(body *html.Node, scores map[*html.Node]float64) {
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		tag := strings.ToLower(n.Data)
		if isScorable(n, tag) {
			text := collapseSpaces(nodeText(n))
			textLen := utf8.RuneCountInString(text)
			if textLen >= minScoreTextLen {
				contentScore := 1.0
				contentScore += float64(strings.Count(text, ",") + strings.Count(text, "，"))
				contentScore += math.Min(math.Floor(float64(textLen)/100.0), maxParagraphBonus)

				if parent := n.Parent; parent != nil && parent.Type == html.ElementNode {
					initScore(parent, scores)
					scores[parent] += contentScore
					if grandParent := parent.Parent; grandParent != nil && grandParent.Type == html.ElementNode {
						initScore(grandParent, scores)
						scores[grandParent] += contentScore / 2.0
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(body)

	// Scale each candidate's score by (1 - linkDensity).
	for node, score := range scores {
		ld := getLinkDensity(node)
		scores[node] = score * (1.0 - ld)
	}
}

func isScorable(n *html.Node, tag string) bool {
	switch tag {
	case "p", "td", "pre", "blockquote":
		return true
	case "div":
		// Score divs that act like paragraphs (no nested block elements).
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && blockTags[strings.ToLower(c.Data)] {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func initScore(n *html.Node, scores map[*html.Node]float64) {
	if _, exists := scores[n]; exists {
		return
	}
	score := getClassWeight(n)
	switch strings.ToLower(n.Data) {
	case "article", "main", "section", "div":
		score += 5
	case "pre", "td", "blockquote":
		score += 3
	case "address", "ol", "ul", "dl", "dd", "dt", "li", "form":
		score -= 3
	case "h1", "h2", "h3", "h4", "h5", "h6", "th":
		score -= 5
	}
	scores[n] = score
}

func getClassWeight(n *html.Node) float64 {
	var weight float64
	className := getAttr(n, "class")
	if className != "" {
		if reNegative.MatchString(className) {
			weight -= 25
		}
		if rePositive.MatchString(className) {
			weight += 25
		}
	}
	id := getAttr(n, "id")
	if id != "" {
		if reNegative.MatchString(id) {
			weight -= 25
		}
		if rePositive.MatchString(id) {
			weight += 25
		}
	}
	return weight
}

func pickTopCandidate(body *html.Node, scores map[*html.Node]float64) *html.Node {
	var top *html.Node
	bestScore := math.Inf(-1)
	for n, score := range scores {
		if score > bestScore && n.Data != "html" {
			bestScore = score
			top = n
		}
	}
	if top == nil {
		return body
	}
	// If the top candidate is still very low scored or is a single tiny leaf,
	// prefer its parent if available.
	if top.Data == "p" && top.Parent != nil && top.Parent.Type == html.ElementNode {
		return top.Parent
	}
	return top
}

func gatherSiblings(top *html.Node, scores map[*html.Node]float64) *html.Node {
	container := &html.Node{
		Type: html.ElementNode,
		Data: "div",
		Attr: []html.Attribute{{Key: "id", Val: "readability-content"}},
	}
	parent := top.Parent
	if parent == nil {
		container.AppendChild(cloneNode(top))
		return container
	}

	topScore := scores[top]
	threshold := math.Max(10.0, topScore*0.2)
	topClass := getAttr(top, "class")

	for sib := parent.FirstChild; sib != nil; sib = sib.NextSibling {
		if sib.Type != html.ElementNode {
			continue
		}
		appendIt := false
		if sib == top {
			appendIt = true
		} else {
			bonus := 0.0
			if topClass != "" && getAttr(sib, "class") == topClass {
				bonus = topScore * 0.2
			}
			if scores[sib]+bonus >= threshold {
				appendIt = true
			} else if strings.EqualFold(sib.Data, "p") {
				text := collapseSpaces(nodeText(sib))
				textLen := utf8.RuneCountInString(text)
				ld := getLinkDensity(sib)
				if textLen >= 80 && ld < 0.25 {
					appendIt = true
				} else if textLen > 0 && ld == 0 && reSentenceEnd.MatchString(text) {
					appendIt = true
				}
			}
		}
		if appendIt {
			container.AppendChild(cloneNode(sib))
		}
	}
	return container
}

func cleanArticle(root *html.Node, baseURL *url.URL, keepClasses bool) {
	// Drop explicitly noisy tags.
	var toDrop []*html.Node
	var walkDrop func(*html.Node)
	walkDrop = func(n *html.Node) {
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			if cleanDropTags[tag] || alwaysDropTags[tag] {
				toDrop = append(toDrop, n)
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkDrop(c)
		}
	}
	walkDrop(root)
	for _, n := range toDrop {
		removeNode(n)
	}

	// Conditionally clean noisy sections/lists/tables/divs by link density & weight.
	cleanConditionally(root)

	// Remove empty non-media containers and strip unwanted attributes.
	pruneEmptyAndAttrs(root, baseURL, keepClasses)
}

func cleanConditionally(root *html.Node) {
	var toDrop []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		// Post-order so nested noise is removed before checking parents.
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n == root || n.Type != html.ElementNode {
			return
		}
		tag := strings.ToLower(n.Data)
		if tag != "div" && tag != "section" && tag != "ul" && tag != "ol" && tag != "table" {
			return
		}
		weight := getClassWeight(n)
		if weight < 0 {
			toDrop = append(toDrop, n)
			return
		}
		text := collapseSpaces(nodeText(n))
		textLen := utf8.RuneCountInString(text)
		commas := strings.Count(text, ",") + strings.Count(text, "，")
		if commas < 10 {
			ld := getLinkDensity(n)
			imgCount := countTag(n, "img")
			if (tag == "ul" || tag == "ol") && ld > 0.5 {
				toDrop = append(toDrop, n)
				return
			}
			if tag == "div" && textLen < 250 && ld > 0.5 && imgCount == 0 {
				toDrop = append(toDrop, n)
				return
			}
			if tag == "section" && textLen < 200 && ld > 0.6 {
				toDrop = append(toDrop, n)
				return
			}
		}
	}
	walk(root)
	for _, n := range toDrop {
		removeNode(n)
	}
}

func pruneEmptyAndAttrs(root *html.Node, baseURL *url.URL, keepClasses bool) {
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			walk(c)
			c = next
		}
		if n == root || n.Type != html.ElementNode {
			return
		}
		tag := strings.ToLower(n.Data)
		if isEmptyContainer(n, tag) {
			removeNode(n)
			return
		}
		if len(n.Attr) > 0 {
			filtered := n.Attr[:0]
			for _, attr := range n.Attr {
				key := strings.ToLower(attr.Key)
				if keepClasses && key == "class" {
					filtered = append(filtered, attr)
					continue
				}
				if !keepAttrs[key] {
					continue
				}
				if (key == "href" || key == "src") && baseURL != nil {
					if resolved, err := resolveURL(baseURL, attr.Val); err == nil {
						attr.Val = resolved
					}
				}
				filtered = append(filtered, attr)
			}
			n.Attr = filtered
		}
	}
	walk(root)
}

func isEmptyContainer(n *html.Node, tag string) bool {
	if !blockTags[tag] || tag == "br" || tag == "hr" || tag == "td" || tag == "th" {
		return false
	}
	if strings.TrimSpace(nodeText(n)) != "" {
		return false
	}
	return countTag(n, "img") == 0 && countTag(n, "video") == 0 && countTag(n, "audio") == 0
}

func resolveURL(base *url.URL, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(strings.ToLower(raw), "javascript:") || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return raw, nil
	}
	u, err := base.Parse(raw)
	if err != nil {
		return raw, err
	}
	return u.String(), nil
}

func getLinkDensity(n *html.Node) float64 {
	totalLen := utf8.RuneCountInString(collapseSpaces(nodeText(n)))
	if totalLen == 0 {
		return 0
	}
	var linkLen int
	var walk func(*html.Node, bool)
	walk = func(cur *html.Node, inLink bool) {
		if cur.Type == html.ElementNode && strings.EqualFold(cur.Data, "a") {
			inLink = true
		}
		if cur.Type == html.TextNode && inLink {
			linkLen += utf8.RuneCountInString(collapseSpaces(cur.Data))
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inLink)
		}
	}
	walk(n, false)
	return float64(linkLen) / float64(totalLen)
}

func extractText(root *html.Node) string {
	var lines []string
	var cur strings.Builder
	flush := func() {
		for _, part := range strings.Split(cur.String(), "\n") {
			if cleaned := collapseSpaces(part); cleaned != "" {
				lines = append(lines, cleaned)
			}
		}
		cur.Reset()
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			cur.WriteString(n.Data)
			return
		}
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			if tag == "br" {
				cur.WriteByte('\n')
				return
			}
			if tag == "td" || tag == "th" {
				cur.WriteString(" | ")
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			if blockTags[tag] || inlineContainerTags[tag] && tag == "p" {
				flush()
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	flush()
	return strings.Join(lines, "\n")
}

func firstParagraphExcerpt(root *html.Node, maxRunes int) string {
	var excerpt string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if excerpt != "" {
			return
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "p") {
			text := collapseSpaces(nodeText(n))
			if utf8.RuneCountInString(text) >= 20 {
				excerpt = truncateRunes(text, maxRunes)
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return excerpt
}

// DOM helpers

func findElement(root *html.Node, tag string) *html.Node {
	if root.Type == html.ElementNode && strings.EqualFold(root.Data, tag) {
		return root
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

func countTag(root *html.Node, tag string) int {
	count := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, tag) {
			count++
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return count
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func removeNode(n *html.Node) {
	if n != nil && n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
}

func cloneNode(n *html.Node) *html.Node {
	dup := &html.Node{
		Type:      n.Type,
		DataAtom:  n.DataAtom,
		Data:      n.Data,
		Namespace: n.Namespace,
		Attr:      append([]html.Attribute(nil), n.Attr...),
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		dup.AppendChild(cloneNode(c))
	}
	return dup
}

func collapseSpaces(s string) string {
	s = reMultiSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
