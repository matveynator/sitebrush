package dirprotect

import (
	"bytes"
	"errors"
	"io"
	"net/url"

	"golang.org/x/net/html"
)

// Keep the author's bytes for visible content. The server independently checks
// every destination, including clients which never render this navigation.
func WriteNavigation(dst io.Writer, src io.Reader, page url.URL, visible func(*url.URL) bool) error {
	tokens := html.NewTokenizer(src)
	base := page
	suppressed := false
	for {
		kind := tokens.Next()
		if kind == html.ErrorToken {
			if errors.Is(tokens.Err(), io.EOF) {
				return nil
			}
			return tokens.Err()
		}
		raw := tokens.Raw()
		if kind == html.StartTagToken || kind == html.SelfClosingTagToken || kind == html.EndTagToken {
			raw = bytes.Clone(raw)
			name, more := tokens.TagName()
			if string(name) == "a" && kind == html.EndTagToken && suppressed {
				suppressed = false
				continue
			}
			if kind != html.EndTagToken && (string(name) == "base" || string(name) == "a") {
				isBase := string(name) == "base"
				for more {
					var key, attribute []byte
					key, attribute, more = tokens.TagAttr()
					if string(key) != "href" {
						continue
					}
					destination, err := base.Parse(string(attribute))
					if err == nil {
						if isBase {
							base = *destination
						} else {
							suppressed = !visible(destination)
						}
					}
					break
				}
			}
		}
		if !suppressed {
			if _, err := dst.Write(raw); err != nil {
				return err
			}
		}
	}
}
