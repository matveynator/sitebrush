package crawler

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// ReferenceContext tells parser rules where a reference was found.
// Browsers do not resolve every string literal the same way: HTML attributes,
// CSS url(...) values, and JavaScript module manifests each have their own
// conventions. Keeping the context explicit makes new crawler quirks local to
// this package instead of spreading conditional URL handling through the app.
type ReferenceContext int

const (
	ReferenceDocument ReferenceContext = iota
	ReferenceJavaScript
)

// Parser rewrites references found in external pages.
//
// The package owns parsing rules. The application owns side effects: fetching,
// quota decisions, asset persistence, whole-site page routing, and progress.
// Add new site-specific or framework-specific parsing rules here by extending
// the relevant Rewrite* method or adding a narrow helper next to the rule it
// supports.
type Parser struct {
	SavedPageAssets                      bool
	NormalizeURL                         func(rawRef string, baseURL *url.URL, referenceContext ReferenceContext) (string, bool)
	RewriteResourceReference             func(rawRef string, baseURL *url.URL, depth int, referenceContext ReferenceContext) string
	RewriteDocumentResourceReference     func(rawRef string, baseURL *url.URL, depth int) string
	RewriteOpenGraphReference            func(propertyName, rawRef string, baseURL *url.URL, depth int) string
	DocumentURLRewriter                  func(normalizedURL string) (string, bool)
	ShouldBlankEmbeddedDocumentReference func(tagName, normalizedURL string) bool
	ShouldRewriteImageAltResource        func(rawRef string, baseURL *url.URL) bool
}

var (
	htmlResourcePattern            = regexp.MustCompile(`(?is)<(a|area|link|script|img|source|track|video|audio|image|use|iframe|embed|object|form)\b[^>]*?\s(href|xlink:href|src|poster|data|action)\s*=\s*["']([^"']+)["'][^>]*>`)
	htmlTagPattern                 = regexp.MustCompile(`(?is)<[a-z][^>]*>`)
	htmlLazyResourcePattern        = regexp.MustCompile(`(?is)\b(data-src|data-original|data-original-src|data-lazy-src|data-bg|data-background-image)\s*=\s*["']([^"']+)["']`)
	htmlImageAltPattern            = regexp.MustCompile(`(?is)<img\b[^>]*\balt\s*=\s*["']([^"']+)["'][^>]*>`)
	htmlSrcSetPattern              = regexp.MustCompile(`(?is)\b(srcset|imagesrcset|data-srcset|data-lazy-srcset)\s*=\s*["']([^"']+)["']`)
	htmlInlineScriptPattern        = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
	htmlInlineStylePattern         = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style\s*>`)
	htmlStyleAttributePattern      = regexp.MustCompile(`(?is)\sstyle\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	htmlScriptSrcPattern           = regexp.MustCompile(`(?is)(?:^|\s)src\s*=`)
	javascriptModuleSourcePattern  = regexp.MustCompile(`(?:^|[^\w$.])(?:import(?:\s*\()?|from)\s*$`)
	cssURLPattern                  = regexp.MustCompile(`(?is)url\(\s*['"]?([^'")]+)['"]?\s*\)`)
	cssImportPattern               = regexp.MustCompile(`(?is)@import\s+(?:url\(\s*)?['"]?([^'")\s;]+)['"]?`)
	staticURLPattern               = regexp.MustCompile(`(?is)https?://[^\s"'<>\\)]+`)
	linkManifestPattern            = regexp.MustCompile(`(?is)\brel\s*=\s*["'][^"']*\bmanifest\b[^"']*["']`)
	htmlDownloadAttributePattern   = regexp.MustCompile(`(?is)\sdownload(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?(?:\s|/?>)`)
	htmlMetaTagPattern             = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	htmlAttributePattern           = regexp.MustCompile(`(?is)\b([a-z_:][-a-z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	javascriptURLReferenceReplacer = strings.NewReplacer(
		`\/`, `/`,
		`\u002f`, `/`, `\u002F`, `/`, `\x2f`, `/`, `\x2F`, `/`,
		`\u003a`, `:`, `\u003A`, `:`, `\x3a`, `:`, `\x3A`, `:`,
		`\u003f`, `?`, `\u003F`, `?`, `\x3f`, `?`, `\x3F`, `?`,
		`\u0026`, `&`, `\x26`, `&`,
		`\u003d`, `=`, `\u003D`, `=`, `\x3d`, `=`, `\x3D`, `=`,
	)
)

func (parser Parser) RewriteTextReferences(source, baseRawURL string, depth int) string {
	baseURL, _ := url.Parse(baseRawURL)
	source = parser.rewriteOpenGraphReferences(source, baseURL, depth)
	preservedReferences := make(map[string]string)
	preserveReference := func(match, rawReference string) string {
		placeholder := "sitebrush-preserved-reference:" + base64.RawURLEncoding.EncodeToString([]byte(rawReference)) + ":"
		preservedReferences[placeholder] = rawReference
		return strings.Replace(match, rawReference, placeholder, 1)
	}
	source = htmlTagPattern.ReplaceAllStringFunc(source, func(tag string) string {
		if !strings.Contains(strings.ToLower(tag), "data-sitebrush-live-asset") {
			return tag
		}
		return htmlResourcePattern.ReplaceAllStringFunc(tag, func(match string) string {
			parts := htmlResourcePattern.FindStringSubmatch(match)
			if len(parts) != 4 || !isLiveSiteBrushAssetReference(parts[3]) {
				return match
			}
			placeholder := "sitebrush-live-asset:" + base64.RawURLEncoding.EncodeToString([]byte(parts[3])) + ":"
			preservedReferences[placeholder] = parts[3]
			return strings.Replace(match, parts[3], placeholder, 1)
		})
	})
	rewriteSingle := func(rawRef string) string {
		return parser.rewriteResource(rawRef, baseURL, depth, ReferenceDocument)
	}
	rewritten := htmlResourcePattern.ReplaceAllStringFunc(source, func(match string) string {
		parts := htmlResourcePattern.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match
		}
		if strings.HasPrefix(parts[3], "sitebrush-live-asset:") {
			return match
		}
		if strings.Contains(strings.ToLower(match), "data-sitebrush-live-asset") && isLiveSiteBrushAssetReference(parts[3]) {
			placeholder := "sitebrush-live-asset:" + base64.RawURLEncoding.EncodeToString([]byte(parts[3])) + ":"
			preservedReferences[placeholder] = parts[3]
			return strings.Replace(match, parts[3], placeholder, 1)
		}
		tagName := strings.ToLower(strings.TrimSpace(parts[1]))
		attributeName := strings.ToLower(strings.TrimSpace(parts[2]))
		if parser.SavedPageAssets && tagName == "video" {
			return htmlAttributePattern.ReplaceAllStringFunc(match, func(attribute string) string {
				fields := htmlAttributePattern.FindStringSubmatch(attribute)
				if !strings.EqualFold(fields[1], "src") && !strings.EqualFold(fields[1], "poster") {
					return attribute
				}
				reference := fields[2] + fields[3]
				if reference == "" {
					return attribute
				}
				return strings.Replace(attribute, reference, rewriteSingle(reference), 1)
			})
		}
		if parser.SavedPageAssets && tagName == "link" && nonAssetLink(match) {
			return preserveReference(match, parts[3])
		}
		if parser.SavedPageAssets && isNavigationDocumentAttribute(tagName, attributeName) {
			return match
		}
		if tagName == "link" && attributeName == "href" && isManifestLinkTag(match) {
			manifestReference := parser.rewriteDataManifestReference(parts[3], baseURL)
			if manifestReference != parts[3] {
				return strings.Replace(match, parts[3], manifestReference, 1)
			}
		}
		normalizedURL, blocked := parser.normalize(parts[3], baseURL, ReferenceDocument)
		if isNavigationDocumentAttribute(tagName, attributeName) && !isEmbeddedDocumentAttribute(tagName, attributeName) {
			if blocked {
				return preserveReference(match, parts[3])
			}
			if IsWholeSitePageURLString(normalizedURL) {
				if parser.DocumentURLRewriter != nil {
					if rewrittenURL, ok := parser.DocumentURLRewriter(normalizedURL); ok {
						return strings.Replace(match, parts[3], rewrittenURL, 1)
					}
				}
			}
			if isLinkedResourceDocumentAttribute(tagName, attributeName, match, normalizedURL) && parser.RewriteDocumentResourceReference != nil {
				rewrittenReference := parser.RewriteDocumentResourceReference(parts[3], baseURL, depth)
				if rewrittenReference != parts[3] && !strings.HasPrefix(rewrittenReference, "http://") && !strings.HasPrefix(rewrittenReference, "https://") {
					return strings.Replace(match, parts[3], rewrittenReference, 1)
				}
			}
			return preserveReference(match, parts[3])
		}
		if isEmbeddedDocumentAttribute(tagName, attributeName) {
			if parser.SavedPageAssets && !blocked && HasAllowedResourceExtension(normalizedURL) && !IsWholeSitePageURLString(normalizedURL) {
				return strings.Replace(match, parts[3], rewriteSingle(parts[3]), 1)
			}
			if !blocked && parser.ShouldBlankEmbeddedDocumentReference != nil && parser.ShouldBlankEmbeddedDocumentReference(tagName, normalizedURL) {
				return strings.Replace(match, parts[3], "about:blank", 1)
			}
			if !blocked && parser.DocumentURLRewriter != nil && IsWholeSitePageURLString(normalizedURL) {
				if rewrittenURL, ok := parser.DocumentURLRewriter(normalizedURL); ok {
					return strings.Replace(match, parts[3], rewrittenURL, 1)
				}
			}
			return match
		}
		return strings.Replace(match, parts[3], rewriteSingle(parts[3]), 1)
	})
	rewritten = rewriteLazyResourceReferences(rewritten, rewriteSingle)
	if !parser.SavedPageAssets {
		rewritten = htmlImageAltPattern.ReplaceAllStringFunc(rewritten, func(match string) string {
			parts := htmlImageAltPattern.FindStringSubmatch(match)
			if len(parts) != 2 || parser.ShouldRewriteImageAltResource == nil || !parser.ShouldRewriteImageAltResource(parts[1], baseURL) {
				return match
			}
			return strings.Replace(match, parts[1], rewriteSingle(parts[1]), 1)
		})
	}
	rewritten = RewriteSrcSetReferences(rewritten, rewriteSingle)
	if parser.SavedPageAssets {
		rewritten = rewriteSavedPageStyles(rewritten, rewriteSingle)
	} else {
		rewritten = RewriteCSSImportReferences(rewritten, rewriteSingle)
		rewritten = RewriteCSSURLReferences(rewritten, rewriteSingle)
	}
	rewritten = parser.rewriteInlineJavaScriptReferences(rewritten, baseRawURL, depth)
	if !parser.SavedPageAssets {
		rewritten = parser.RewriteStaticURLTextReferences(rewritten, baseURL, depth)
	}
	for placeholder, originalReference := range preservedReferences {
		rewritten = strings.ReplaceAll(rewritten, placeholder, originalReference)
	}
	return rewritten
}

func rewriteSavedPageStyles(source string, rewriteSingle func(string) string) string {
	source = htmlTagPattern.ReplaceAllStringFunc(source, func(tag string) string {
		return htmlStyleAttributePattern.ReplaceAllStringFunc(tag, func(attribute string) string {
			parts := htmlStyleAttributePattern.FindStringSubmatch(attribute)
			style := parts[1] + parts[2]
			return strings.Replace(attribute, style, RewriteCSSURLReferences(style, rewriteSingle), 1)
		})
	})
	return htmlInlineStylePattern.ReplaceAllStringFunc(source, func(element string) string {
		style := htmlInlineStylePattern.FindStringSubmatch(element)[1]
		return strings.Replace(element, style, RewriteCSSURLReferences(RewriteCSSImportReferences(style, rewriteSingle), rewriteSingle), 1)
	})
}

func (parser Parser) RewriteStylesheetReferences(source, baseRawURL string, depth int) string {
	baseURL, _ := url.Parse(baseRawURL)
	rewriteSingle := func(reference string) string {
		return parser.rewriteResource(reference, baseURL, depth, ReferenceDocument)
	}
	return RewriteCSSURLReferences(RewriteCSSImportReferences(source, rewriteSingle), rewriteSingle)
}

func nonAssetLink(tag string) bool {
	var relation, destination string
	for _, attribute := range htmlAttributePattern.FindAllStringSubmatch(tag, -1) {
		switch strings.ToLower(attribute[1]) {
		case "rel":
			relation = strings.ToLower(attribute[2] + attribute[3])
		case "as":
			destination = strings.ToLower(strings.TrimSpace(attribute[2] + attribute[3]))
		}
	}
	for _, relationType := range strings.Fields(relation) {
		switch relationType {
		case "stylesheet", "icon", "apple-touch-icon", "apple-touch-icon-precomposed", "mask-icon", "manifest", "modulepreload":
			return false
		case "preload":
			switch destination {
			case "audio", "font", "image", "script", "style", "track", "video":
				return false
			}
		}
	}
	return true
}

func isLiveSiteBrushAssetReference(rawReference string) bool {
	parsedReference, err := url.Parse(strings.TrimSpace(rawReference))
	if err != nil || parsedReference.IsAbs() || parsedReference.Host != "" {
		return false
	}
	return path.Clean("/"+strings.TrimSpace(parsedReference.Path)) == "/p/static/site_copy.js"
}

func (parser Parser) RewriteJavaScriptReferences(source, baseRawURL string, depth int) string {
	baseURL, _ := url.Parse(baseRawURL)
	var rewritten strings.Builder
	lastWrittenIndex := 0
	modulePrefixStart := 0
	var modulePrefix strings.Builder
	for currentIndex := 0; currentIndex < len(source); currentIndex++ {
		quote := source[currentIndex]
		if parser.SavedPageAssets && quote == '/' {
			if commentEnd := javascriptCommentEnd(source, currentIndex); commentEnd > currentIndex {
				// Replace comments with whitespace only for token recognition;
				// keep every byte of the original script in the output.
				modulePrefix.WriteString(source[modulePrefixStart:currentIndex])
				modulePrefix.WriteByte(' ')
				modulePrefixStart = commentEnd + 1
				currentIndex = commentEnd
			}
			continue
		}
		if quote != '\'' && quote != '"' && quote != '`' {
			continue
		}
		referenceStart := currentIndex + 1
		referenceEnd := referenceStart
		escaped := false
		for referenceEnd < len(source) {
			currentByte := source[referenceEnd]
			if escaped {
				escaped = false
				referenceEnd++
				continue
			}
			if currentByte == '\\' {
				escaped = true
				referenceEnd++
				continue
			}
			if currentByte == quote {
				break
			}
			referenceEnd++
		}
		if referenceEnd >= len(source) || source[referenceEnd] != quote {
			break
		}
		rawReference := source[referenceStart:referenceEnd]
		decodedReference := decodeJavaScriptResourceReference(rawReference)
		var shouldRewrite bool
		if parser.SavedPageAssets {
			// Bare specifiers may be defined by an import map. Leave resolution to
			// the browser and mirror only specifiers that explicitly name a URL.
			modulePrefix.WriteString(source[modulePrefixStart:currentIndex])
			shouldRewrite = javascriptModuleSourcePattern.MatchString(modulePrefix.String()) &&
				isSavedPageModuleSpecifier(decodedReference)
		} else {
			shouldRewrite = ShouldRewriteJSResourceReference(decodedReference)
		}
		modulePrefix.Reset()
		modulePrefixStart = referenceEnd + 1
		if !shouldRewrite {
			currentIndex = referenceEnd
			continue
		}
		normalizedURL, blocked := parser.normalize(decodedReference, baseURL, ReferenceJavaScript)
		if !blocked && (parser.SavedPageAssets || HasAllowedResourceExtension(normalizedURL)) {
			rewrittenReference := parser.rewriteResource(decodedReference, baseURL, depth, ReferenceJavaScript)
			if !parser.SavedPageAssets || rewrittenReference != decodedReference {
				rewritten.WriteString(source[lastWrittenIndex:referenceStart])
				rewritten.WriteString(rewrittenReference)
				lastWrittenIndex = referenceEnd
			}
		}
		currentIndex = referenceEnd
	}
	if lastWrittenIndex == 0 {
		return source
	}
	rewritten.WriteString(source[lastWrittenIndex:])
	return rewritten.String()
}

// Parse an explicit module specifier as a URL, not as a local redirect.
// Network-path references are allowed only with an actual HTTP(S) authority;
// root-relative paths must not be ambiguous after URL decoding. Bare specifiers
// remain the browser's responsibility (e.g. import maps).
func isSavedPageModuleSpecifier(raw string) bool {
	if strings.ContainsAny(raw, "\\\r\n\t") {
		return false
	}
	reference, err := url.Parse(raw)
	if err != nil || reference.User != nil || reference.Opaque != "" {
		return false
	}
	if reference.IsAbs() || reference.Host != "" {
		return reference.Hostname() != "" &&
			(reference.Scheme == "http" || reference.Scheme == "https" || reference.Scheme == "")
	}
	if strings.HasPrefix(raw, "//") || strings.HasPrefix(reference.Path, "//") ||
		strings.ContainsAny(reference.Path, "\\\r\n\t") {
		return false
	}
	// EscapedPath distinguishes a literal root slash from a bare specifier
	// beginning with %2f, which must not become root-relative on decoding.
	return path.IsAbs(reference.EscapedPath()) || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../")
}

// Skip quotes inside comments while recognizing a module specifier.
func javascriptCommentEnd(source string, start int) int {
	switch {
	case strings.HasPrefix(source[start:], "//"):
		if end := strings.IndexAny(source[start+2:], "\r\n"); end >= 0 {
			return start + 1 + end
		}
	case strings.HasPrefix(source[start:], "/*"):
		if end := strings.Index(source[start+2:], "*/"); end >= 0 {
			return start + 3 + end
		}
	default:
		return start
	}
	return len(source) - 1
}

func decodeJavaScriptResourceReference(rawReference string) string {
	// JavaScript and serialized JSON commonly escape URL delimiters. Decode only
	// delimiters that can form a URL so arbitrary script escapes remain untouched.
	return javascriptURLReferenceReplacer.Replace(strings.TrimSpace(rawReference))
}

func (parser Parser) rewriteInlineJavaScriptReferences(source, baseRawURL string, depth int) string {
	return htmlInlineScriptPattern.ReplaceAllStringFunc(source, func(scriptElement string) string {
		parts := htmlInlineScriptPattern.FindStringSubmatch(scriptElement)
		if len(parts) != 3 || htmlScriptSrcPattern.MatchString(parts[1]) {
			return scriptElement
		}
		rewrittenScript := parser.RewriteJavaScriptReferences(parts[2], baseRawURL, depth)
		return strings.Replace(scriptElement, parts[2], rewrittenScript, 1)
	})
}

func (parser Parser) RewriteStaticURLTextReferences(source string, baseURL *url.URL, depth int) string {
	preservedHTMLReferences := make(map[string]string)
	source = rewriteOpenGraphMetaReferences(source, func(_ string, rawReference string) string {
		placeholder := "sitebrush-meta-reference:" + base64.RawURLEncoding.EncodeToString([]byte(rawReference)) + ":"
		preservedHTMLReferences[placeholder] = rawReference
		return placeholder
	})
	source = htmlResourcePattern.ReplaceAllStringFunc(source, func(match string) string {
		parts := htmlResourcePattern.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match
		}
		placeholder := "sitebrush-html-reference:" + base64.RawURLEncoding.EncodeToString([]byte(parts[3])) + ":"
		preservedHTMLReferences[placeholder] = parts[3]
		return strings.Replace(match, parts[3], placeholder, 1)
	})
	rewritten := staticURLPattern.ReplaceAllStringFunc(source, func(rawURL string) string {
		resourceURL, trailingText := SplitStaticResourceURLTrailingText(rawURL)
		if !HasAllowedResourceExtension(resourceURL) {
			return rawURL
		}
		normalizedURL, blocked := parser.normalize(resourceURL, baseURL, ReferenceDocument)
		if blocked || normalizedURL == "" || !HasAllowedResourceExtension(normalizedURL) {
			return rawURL
		}
		rewrittenURL := parser.rewriteResource(resourceURL, baseURL, depth, ReferenceDocument)
		if rewrittenURL == "" || strings.HasPrefix(rewrittenURL, "http://") || strings.HasPrefix(rewrittenURL, "https://") {
			return rawURL
		}
		return rewrittenURL + trailingText
	})
	for placeholder, originalReference := range preservedHTMLReferences {
		rewritten = strings.ReplaceAll(rewritten, placeholder, originalReference)
	}
	return rewritten
}

func (parser Parser) rewriteOpenGraphReferences(source string, baseURL *url.URL, depth int) string {
	if parser.RewriteOpenGraphReference == nil {
		return source
	}
	return rewriteOpenGraphMetaReferences(source, func(propertyName, rawReference string) string {
		return parser.RewriteOpenGraphReference(propertyName, rawReference, baseURL, depth)
	})
}

func rewriteOpenGraphMetaReferences(source string, rewriteReference func(propertyName, rawReference string) string) string {
	return htmlMetaTagPattern.ReplaceAllStringFunc(source, func(metaTag string) string {
		propertyName := ""
		contentStart := -1
		contentEnd := -1
		for _, attributeIndexes := range htmlAttributePattern.FindAllStringSubmatchIndex(metaTag, -1) {
			if len(attributeIndexes) != 8 {
				continue
			}
			attributeName := strings.ToLower(metaTag[attributeIndexes[2]:attributeIndexes[3]])
			valueStart, valueEnd := attributeIndexes[4], attributeIndexes[5]
			if valueStart < 0 {
				valueStart, valueEnd = attributeIndexes[6], attributeIndexes[7]
			}
			if valueStart < 0 {
				continue
			}
			switch attributeName {
			case "property":
				propertyName = strings.ToLower(strings.TrimSpace(metaTag[valueStart:valueEnd]))
			case "content":
				contentStart, contentEnd = valueStart, valueEnd
			}
		}
		if propertyName != "og:url" && propertyName != "og:image" {
			return metaTag
		}
		if contentStart < 0 || contentEnd < contentStart {
			return metaTag
		}
		rawReference := metaTag[contentStart:contentEnd]
		rewrittenReference := rewriteReference(propertyName, rawReference)
		return metaTag[:contentStart] + rewrittenReference + metaTag[contentEnd:]
	})
}

func RewriteSrcSetReferences(source string, rewriteSingle func(string) string) string {
	return htmlSrcSetPattern.ReplaceAllStringFunc(source, func(match string) string {
		parts := htmlSrcSetPattern.FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		candidates := strings.Split(parts[2], ",")
		for index, candidate := range candidates {
			fields := strings.Fields(strings.TrimSpace(candidate))
			if len(fields) == 0 {
				continue
			}
			fields[0] = rewriteSingle(fields[0])
			candidates[index] = strings.Join(fields, " ")
		}
		return strings.Replace(match, parts[2], strings.Join(candidates, ", "), 1)
	})
}

func rewriteLazyResourceReferences(source string, rewriteSingle func(string) string) string {
	return htmlTagPattern.ReplaceAllStringFunc(source, func(tag string) string {
		return htmlLazyResourcePattern.ReplaceAllStringFunc(tag, func(match string) string {
			parts := htmlLazyResourcePattern.FindStringSubmatch(match)
			if len(parts) != 3 {
				return match
			}
			rewrittenReference := rewriteSingle(parts[2])
			if strings.Contains(strings.ToLower(parts[2]), "url(") {
				rewrittenReference = RewriteCSSURLReferences(parts[2], rewriteSingle)
			}
			return strings.Replace(match, parts[2], rewrittenReference, 1)
		})
	})
}

func RewriteCSSImportReferences(source string, rewriteSingle func(string) string) string {
	return cssImportPattern.ReplaceAllStringFunc(source, func(match string) string {
		parts := cssImportPattern.FindStringSubmatch(match)
		if len(parts) != 2 {
			return match
		}
		return strings.Replace(match, parts[1], rewriteSingle(parts[1]), 1)
	})
}

func RewriteDocumentResourceReferences(source string, rewriteSingle func(string) string) string {
	rewritten := htmlResourcePattern.ReplaceAllStringFunc(source, func(match string) string {
		parts := htmlResourcePattern.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match
		}
		return strings.Replace(match, parts[3], rewriteSingle(parts[3]), 1)
	})
	rewritten = rewriteLazyResourceReferences(rewritten, rewriteSingle)
	rewritten = RewriteSrcSetReferences(rewritten, rewriteSingle)
	rewritten = RewriteCSSImportReferences(rewritten, rewriteSingle)
	rewritten = RewriteCSSURLReferences(rewritten, rewriteSingle)
	return rewritten
}

func RewriteCSSURLReferences(source string, rewriteSingle func(string) string) string {
	matches := cssURLPattern.FindAllStringSubmatchIndex(source, -1)
	if len(matches) == 0 {
		return source
	}
	var rewritten strings.Builder
	lastEnd := 0
	for _, match := range matches {
		if len(match) != 4 {
			continue
		}
		matchStart := match[0]
		matchEnd := match[1]
		referenceStart := match[2]
		referenceEnd := match[3]
		rewritten.WriteString(source[lastEnd:matchStart])
		if isCSSImportURL(source, matchStart) {
			rewritten.WriteString(source[matchStart:matchEnd])
		} else {
			rewritten.WriteString(source[matchStart:referenceStart])
			rewritten.WriteString(rewriteSingle(source[referenceStart:referenceEnd]))
			rewritten.WriteString(source[referenceEnd:matchEnd])
		}
		lastEnd = matchEnd
	}
	rewritten.WriteString(source[lastEnd:])
	return rewritten.String()
}

func (parser Parser) rewriteResource(rawRef string, baseURL *url.URL, depth int, referenceContext ReferenceContext) string {
	if parser.RewriteResourceReference == nil {
		return rawRef
	}
	return parser.RewriteResourceReference(rawRef, baseURL, depth, referenceContext)
}

func (parser Parser) normalize(rawRef string, baseURL *url.URL, referenceContext ReferenceContext) (string, bool) {
	if parser.NormalizeURL == nil {
		return NormalizeURL(rawRef, baseURL, referenceContext)
	}
	return parser.NormalizeURL(rawRef, baseURL, referenceContext)
}

func SplitStaticResourceURLTrailingText(rawURL string) (string, string) {
	resourceURL := strings.TrimSpace(rawURL)
	trailingLength := 0
	for len(resourceURL) > 0 {
		lastByte := resourceURL[len(resourceURL)-1]
		if !strings.ContainsRune(".,;:", rune(lastByte)) {
			break
		}
		resourceURL = resourceURL[:len(resourceURL)-1]
		trailingLength++
	}
	if trailingLength == 0 {
		return resourceURL, ""
	}
	return resourceURL, rawURL[len(rawURL)-trailingLength:]
}

func NormalizeURL(rawRef string, baseURL *url.URL, referenceContext ReferenceContext) (string, bool) {
	trimmedRef := strings.TrimSpace(rawRef)
	if trimmedRef == "" || strings.HasPrefix(trimmedRef, "#") {
		return "", true
	}
	if IsSuspiciousReference(trimmedRef) {
		return "", true
	}
	loweredRef := strings.ToLower(trimmedRef)
	for _, blockedPrefix := range []string{"mailto:", "tel:", "javascript:", "data:", "blob:"} {
		if strings.HasPrefix(loweredRef, blockedPrefix) {
			return "", true
		}
	}
	parsedRef, err := url.Parse(trimmedRef)
	if err != nil {
		return "", true
	}
	resolutionBaseURL := baseURL
	if referenceContext == ReferenceJavaScript && shouldResolveJavaScriptReferenceAgainstOriginRoot(trimmedRef, baseURL) {
		resolutionBaseURL = OriginRootURL(baseURL)
	}
	resolved := resolutionBaseURL.ResolveReference(parsedRef)
	if resolved == nil || resolved.Scheme == "" {
		return "", true
	}
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", true
	}
	resolved.Fragment = ""
	resolved.ForceQuery = false
	return resolved.String(), false
}

func IsSuspiciousReference(rawRef string) bool {
	loweredRef := strings.ToLower(strings.TrimSpace(rawRef))
	if loweredRef == "" {
		return true
	}
	if strings.Contains(loweredRef, "${") || strings.ContainsAny(loweredRef, "+()[],") {
		return true
	}
	for _, blockedFragment := range []string{"this.", ".src", ".url", "params", "videoid", "void"} {
		if strings.Contains(loweredRef, blockedFragment) {
			return true
		}
	}
	return false
}

func ShouldRewriteJSResourceReference(rawReference string) bool {
	trimmedReference := strings.TrimSpace(rawReference)
	if trimmedReference == "" {
		return false
	}
	for _, rule := range []func(string) bool{
		isExplicitJSResourceReference,
		isRootRelativeJSResourceReference,
		isDotRelativeJSResourceReference,
		isBareStaticFileJSResourceReference,
	} {
		if rule(trimmedReference) {
			return true
		}
	}
	return false
}

func ResourceExtension(rawRef string) string {
	parsedRef, err := url.Parse(strings.TrimSpace(rawRef))
	if err == nil && parsedRef.Path != "" {
		return strings.ToLower(path.Ext(parsedRef.Path))
	}
	withoutFragment := strings.SplitN(rawRef, "#", 2)[0]
	withoutQuery := strings.SplitN(withoutFragment, "?", 2)[0]
	return strings.ToLower(path.Ext(withoutQuery))
}

func HasAllowedResourceExtension(resourceURL string) bool {
	_, found := knownResourceKindsByExtension[ResourceExtension(resourceURL)]
	return found
}

func ResourceKindFromURL(resourceURL string) string {
	extension := ResourceExtension(resourceURL)
	if resourceKind, found := knownResourceKindsByExtension[extension]; found {
		return resourceKind
	}
	return ""
}

var knownResourceKindsByExtension = map[string]string{
	".css":         "style",
	".js":          "script",
	".mjs":         "script",
	".cjs":         "script",
	".png":         "image",
	".jpg":         "image",
	".jpeg":        "image",
	".gif":         "image",
	".svg":         "image",
	".webp":        "image",
	".ico":         "image",
	".bmp":         "image",
	".tif":         "image",
	".tiff":        "image",
	".avif":        "image",
	".apng":        "image",
	".heic":        "image",
	".heif":        "image",
	".jfif":        "image",
	".pjpeg":       "image",
	".pjp":         "image",
	".woff":        "font",
	".woff2":       "font",
	".ttf":         "font",
	".eot":         "font",
	".otf":         "font",
	".mp4":         "video",
	".webm":        "video",
	".mov":         "video",
	".avi":         "video",
	".mkv":         "video",
	".m4v":         "video",
	".flv":         "video",
	".wmv":         "video",
	".mpg":         "video",
	".mpeg":        "video",
	".3gp":         "video",
	".3g2":         "video",
	".ts":          "video",
	".m2ts":        "video",
	".mts":         "video",
	".ogv":         "video",
	".m3u8":        "video",
	".mp3":         "audio",
	".ogg":         "audio",
	".oga":         "audio",
	".opus":        "audio",
	".wav":         "audio",
	".flac":        "audio",
	".aac":         "audio",
	".m4a":         "audio",
	".wma":         "audio",
	".aiff":        "audio",
	".mid":         "audio",
	".midi":        "audio",
	".amr":         "audio",
	".weba":        "audio",
	".pdf":         "file",
	".doc":         "file",
	".docx":        "file",
	".dot":         "file",
	".dotx":        "file",
	".xls":         "file",
	".xlsx":        "file",
	".xlsm":        "file",
	".csv":         "file",
	".tsv":         "file",
	".ods":         "file",
	".odt":         "file",
	".odp":         "file",
	".odg":         "file",
	".odf":         "file",
	".ppt":         "file",
	".pptx":        "file",
	".pps":         "file",
	".ppsx":        "file",
	".pot":         "file",
	".potx":        "file",
	".rtf":         "file",
	".txt":         "file",
	".text":        "file",
	".md":          "file",
	".markdown":    "file",
	".epub":        "file",
	".mobi":        "file",
	".azw":         "file",
	".azw3":        "file",
	".fb2":         "file",
	".djvu":        "file",
	".djv":         "file",
	".cbz":         "file",
	".cbr":         "file",
	".xml":         "file",
	".json":        "file",
	".map":         "file",
	".geojson":     "file",
	".yaml":        "file",
	".yml":         "file",
	".toml":        "file",
	".ini":         "file",
	".cfg":         "file",
	".conf":        "file",
	".log":         "file",
	".sql":         "file",
	".db":          "file",
	".sqlite":      "file",
	".sqlite3":     "file",
	".zip":         "file",
	".rar":         "file",
	".7z":          "file",
	".tar":         "file",
	".gz":          "file",
	".tgz":         "file",
	".bz2":         "file",
	".xz":          "file",
	".lz":          "file",
	".lzma":        "file",
	".zst":         "file",
	".cab":         "file",
	".jar":         "file",
	".war":         "file",
	".ear":         "file",
	".apk":         "file",
	".ipa":         "file",
	".exe":         "file",
	".msi":         "file",
	".msix":        "file",
	".dmg":         "file",
	".pkg":         "file",
	".deb":         "file",
	".rpm":         "file",
	".appimage":    "file",
	".bin":         "file",
	".iso":         "file",
	".img":         "file",
	".toast":       "file",
	".kmz":         "file",
	".kml":         "file",
	".gpx":         "file",
	".rctrk":       "file",
	".torrent":     "file",
	".webmanifest": "file",
}

func isWholeSiteDocumentAttribute(tagName, attributeName string) bool {
	return isNavigationDocumentAttribute(tagName, attributeName) || isEmbeddedDocumentAttribute(tagName, attributeName)
}

func isNavigationDocumentAttribute(tagName, attributeName string) bool {
	switch strings.ToLower(strings.TrimSpace(tagName)) {
	case "a", "area":
		return attributeName == "href" || attributeName == "xlink:href"
	case "form":
		return attributeName == "action"
	default:
		return false
	}
}

func isLinkedResourceDocumentAttribute(tagName, attributeName, tag, normalizedURL string) bool {
	switch strings.ToLower(strings.TrimSpace(tagName)) {
	case "a", "area":
		if attributeName != "href" && attributeName != "xlink:href" {
			return false
		}
		return HasAllowedResourceExtension(normalizedURL) || htmlDownloadAttributePattern.MatchString(tag)
	default:
		return false
	}
}

func isEmbeddedDocumentAttribute(tagName, attributeName string) bool {
	switch strings.ToLower(strings.TrimSpace(tagName)) {
	case "iframe", "embed":
		return attributeName == "src"
	case "object":
		return attributeName == "data"
	default:
		return false
	}
}

func IsWholeSitePageURLString(rawURL string) bool {
	parsedURL, err := url.Parse(rawURL)
	return err == nil && IsWholeSitePageURL(parsedURL)
}

func IsWholeSitePageURL(pageURL *url.URL) bool {
	if pageURL == nil {
		return false
	}
	extension := strings.ToLower(path.Ext(pageURL.Path))
	switch extension {
	case "", ".htm", ".html", ".xhtml", ".php", ".asp", ".aspx", ".jsp", ".cgi":
		return true
	default:
		return false
	}
}

func isExplicitJSResourceReference(rawReference string) bool {
	loweredReference := strings.ToLower(strings.TrimSpace(rawReference))
	return strings.HasPrefix(loweredReference, "http://") || strings.HasPrefix(loweredReference, "https://") || strings.HasPrefix(loweredReference, "//")
}

func isRootRelativeJSResourceReference(rawReference string) bool {
	trimmedReference := strings.TrimSpace(rawReference)
	return strings.HasPrefix(trimmedReference, "/") && isStaticLikeJSReference(trimmedReference)
}

func isDotRelativeJSResourceReference(rawReference string) bool {
	trimmedReference := strings.TrimSpace(rawReference)
	if strings.HasPrefix(trimmedReference, "./") || strings.HasPrefix(trimmedReference, "../") {
		return isStaticLikeJSReference(trimmedReference)
	}
	return false
}

func isBareStaticFileJSResourceReference(rawReference string) bool {
	trimmedReference := strings.TrimSpace(rawReference)
	if strings.Contains(trimmedReference, "://") || strings.HasPrefix(trimmedReference, "//") || strings.HasPrefix(trimmedReference, "/") || strings.HasPrefix(trimmedReference, "./") || strings.HasPrefix(trimmedReference, "../") {
		return false
	}
	return isStaticLikeJSReference(trimmedReference)
}

func isStaticLikeJSReference(rawReference string) bool {
	trimmedReference := strings.TrimSpace(rawReference)
	if trimmedReference == "" {
		return false
	}
	if strings.ContainsAny(trimmedReference, ` "'`+"`"+`*<>{}()[]|^$`) {
		return false
	}
	if strings.HasPrefix(trimmedReference, ".") && !strings.HasPrefix(trimmedReference, "./") && !strings.HasPrefix(trimmedReference, "../") {
		return false
	}
	return HasAllowedResourceExtension(trimmedReference)
}

func shouldResolveJavaScriptReferenceAgainstOriginRoot(rawRef string, baseURL *url.URL) bool {
	trimmedRef := strings.TrimSpace(rawRef)
	if trimmedRef == "" || baseURL == nil {
		return false
	}
	if strings.Contains(trimmedRef, "://") || strings.HasPrefix(trimmedRef, "//") || strings.HasPrefix(trimmedRef, "/") || strings.HasPrefix(trimmedRef, "./") || strings.HasPrefix(trimmedRef, "../") {
		return false
	}
	rawFirstSegment := FirstPathSegment(trimmedRef)
	baseFirstSegment := FirstPathSegment(strings.TrimPrefix(baseURL.Path, "/"))
	return rawFirstSegment != "" && strings.EqualFold(rawFirstSegment, baseFirstSegment)
}

func OriginRootURL(baseURL *url.URL) *url.URL {
	if baseURL == nil {
		return baseURL
	}
	rootURL := *baseURL
	rootURL.Path = "/"
	rootURL.RawPath = ""
	rootURL.RawQuery = ""
	rootURL.ForceQuery = false
	rootURL.Fragment = ""
	return &rootURL
}

func FirstPathSegment(rawPath string) string {
	trimmedPath := strings.TrimLeft(strings.TrimSpace(rawPath), "/")
	if trimmedPath == "" {
		return ""
	}
	segmentEnd := strings.IndexByte(trimmedPath, '/')
	if segmentEnd < 0 {
		return trimmedPath
	}
	return trimmedPath[:segmentEnd]
}

func isCSSImportURL(source string, urlStart int) bool {
	prefixStart := strings.LastIndexAny(source[:urlStart], ";{}>")
	statementPrefix := strings.ToLower(strings.TrimSpace(source[prefixStart+1 : urlStart]))
	return strings.HasPrefix(statementPrefix, "@import")
}

func isManifestLinkTag(rawTag string) bool {
	return linkManifestPattern.MatchString(rawTag)
}

func (parser Parser) rewriteDataManifestReference(rawRef string, baseURL *url.URL) string {
	header, payload, ok := SplitDataURL(rawRef)
	if !ok || !isManifestDataURLHeader(header) {
		return rawRef
	}
	manifestBytes, decodeErr := decodeDataURLPayload(header, payload)
	if decodeErr != nil {
		return rawRef
	}
	var manifest map[string]any
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return rawRef
	}
	changed := false
	for _, fieldName := range []string{"start_url", "scope", "id"} {
		if removeManifestURLStringField(manifest, fieldName) {
			changed = true
		}
	}
	for _, fieldName := range []string{"icons", "screenshots"} {
		if rewriteManifestURLObjectArrayField(manifest, fieldName, "src", parser, baseURL) {
			changed = true
		}
	}
	if rewriteManifestURLObjectArrayField(manifest, "related_applications", "url", parser, baseURL) {
		changed = true
	}
	if rewriteManifestShortcuts(manifest, parser, baseURL) {
		changed = true
	}
	if removeManifestShareTarget(manifest) {
		changed = true
	}
	if !changed {
		return rawRef
	}
	rewrittenBytes, marshalErr := json.Marshal(manifest)
	if marshalErr != nil {
		return rawRef
	}
	return manifestDataURLHeader(header) + "," + url.PathEscape(string(rewrittenBytes))
}

func SplitDataURL(rawRef string) (string, string, bool) {
	trimmedRef := strings.TrimSpace(rawRef)
	if !strings.HasPrefix(strings.ToLower(trimmedRef), "data:") {
		return "", "", false
	}
	commaIndex := strings.Index(trimmedRef, ",")
	if commaIndex < 0 {
		return "", "", false
	}
	return trimmedRef[:commaIndex], trimmedRef[commaIndex+1:], true
}

func isManifestDataURLHeader(header string) bool {
	loweredHeader := strings.ToLower(strings.TrimSpace(header))
	return strings.Contains(loweredHeader, "manifest+json") || strings.Contains(loweredHeader, "application/json")
}

func decodeDataURLPayload(header, payload string) ([]byte, error) {
	if strings.Contains(strings.ToLower(header), ";base64") {
		decodedBytes, err := base64.StdEncoding.DecodeString(payload)
		if err == nil {
			return decodedBytes, nil
		}
		return base64.RawStdEncoding.DecodeString(payload)
	}
	decodedPayload, err := url.PathUnescape(payload)
	return []byte(decodedPayload), err
}

func manifestDataURLHeader(header string) string {
	cleanHeader := strings.TrimSpace(header)
	if cleanHeader == "" || strings.EqualFold(cleanHeader, "data:") {
		return "data:application/manifest+json"
	}
	headerParts := strings.Split(cleanHeader, ";")
	filteredParts := headerParts[:0]
	for _, headerPart := range headerParts {
		if strings.EqualFold(strings.TrimSpace(headerPart), "base64") {
			continue
		}
		filteredParts = append(filteredParts, headerPart)
	}
	return strings.Join(filteredParts, ";")
}

func removeManifestURLStringField(manifest map[string]any, fieldName string) bool {
	if _, ok := manifest[fieldName].(string); !ok {
		return false
	}
	// Data URL manifests do not have the imported page as their own URL. Keeping
	// navigation fields from the source site makes browsers compare the source
	// origin with the local copy and reject the manifest. Let the browser use its
	// defaults instead of pinning imported pages to the source origin.
	delete(manifest, fieldName)
	return true
}

func rewriteManifestURLStringField(manifest map[string]any, fieldName string, parser Parser, baseURL *url.URL) bool {
	rawValue, ok := manifest[fieldName].(string)
	if !ok {
		return false
	}
	rewrittenValue := rewriteManifestURLString(rawValue, parser, baseURL)
	if rewrittenValue == rawValue {
		return false
	}
	manifest[fieldName] = rewrittenValue
	return true
}

func rewriteManifestURLObjectArrayField(manifest map[string]any, arrayFieldName, urlFieldName string, parser Parser, baseURL *url.URL) bool {
	rawEntries, ok := manifest[arrayFieldName].([]any)
	if !ok {
		return false
	}
	changed := false
	for _, rawEntry := range rawEntries {
		entryObject, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		if rewriteManifestURLStringField(entryObject, urlFieldName, parser, baseURL) {
			changed = true
		}
	}
	return changed
}

func rewriteManifestShortcuts(manifest map[string]any, parser Parser, baseURL *url.URL) bool {
	rawShortcuts, ok := manifest["shortcuts"].([]any)
	if !ok {
		return false
	}
	changed := false
	for _, rawShortcut := range rawShortcuts {
		shortcutObject, ok := rawShortcut.(map[string]any)
		if !ok {
			continue
		}
		if removeManifestURLStringField(shortcutObject, "url") {
			changed = true
		}
		if rewriteManifestURLObjectArrayField(shortcutObject, "icons", "src", parser, baseURL) {
			changed = true
		}
	}
	return changed
}

func removeManifestShareTarget(manifest map[string]any) bool {
	if _, ok := manifest["share_target"].(map[string]any); !ok {
		return false
	}
	delete(manifest, "share_target")
	return true
}

func rewriteManifestURLString(rawValue string, parser Parser, baseURL *url.URL) string {
	normalizedURL, blocked := parser.normalize(rawValue, baseURL, ReferenceDocument)
	if blocked || normalizedURL == "" {
		return rawValue
	}
	return normalizedURL
}
