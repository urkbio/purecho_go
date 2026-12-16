package markdown

import (
	"bytes"
	"html"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	htmlrenderer "github.com/yuin/goldmark/renderer/html"
)

var parser = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough), goldmark.WithRendererOptions(htmlrenderer.WithHardWraps()))

var tags = regexp.MustCompile(`<[^>]*>`)
var policy = func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("h1", "h2", "h3", "h4", "h5", "h6", "p", "br", "hr", "blockquote", "strong", "em", "del", "ul", "ol", "li", "pre", "code", "table", "thead", "tbody", "tr", "th", "td", "a", "img")
	p.AllowAttrs("href", "title").OnElements("a")
	p.AllowAttrs("src", "alt", "title").OnElements("img")
	// Goldmark emits compact CSS (text-align:center); the original renderer
	// emits the same alignment with a space after the colon.
	p.AllowAttrs("style").Matching(regexp.MustCompile(`^text-align:\s*(left|center|right)$`)).OnElements("th", "td")
	p.AllowURLSchemes("http", "https", "mailto")
	return p
}()

func Render(source string) string {
	var b bytes.Buffer
	if err := parser.Convert([]byte(source), &b); err != nil {
		return ""
	}
	return policy.Sanitize(b.String())
}
func Plain(source string) string {
	v := tags.ReplaceAllString(policy.Sanitize(Render(source)), " ")
	v = html.UnescapeString(v)
	v = strings.Join(strings.Fields(v), " ")
	return v
}
