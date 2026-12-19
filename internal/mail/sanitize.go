package mail

import (
	"encoding/base64"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// SanitizeInput menampung HTML mentah email beserta konfigurasi gambar inline dan jarak jauh
type SanitizeInput struct {
	HTML   string
	Inline map[string]string
	Mode   ImageMode
	Proxy  func(raw string) string
}

// Atribut yang dapat memuat resource remote atau menyebabkan DOM clobbering; dibuang total sebelum bluemonday
var droppedAttrs = map[string]bool{
	"srcset": true, "background": true, "poster": true, "lowsrc": true, "dynsrc": true,
	"ping": true, "formaction": true, "xlink:href": true, "action": true,
	"cite": true, "usemap": true, "id": true,
}

var (
	// Hanya izinkan data URI gambar raster base64 (menolak SVG dan format aktif lainnya)
	rasterDataPrefixRe = regexp.MustCompile(`(?i)^image/(png|jpeg|gif|webp);base64,`)
	colorAttrRe        = regexp.MustCompile(`^(?i)(#[0-9a-f]{3,6}|[a-z]{3,20})$`)
	fontFaceRe         = regexp.MustCompile(`^[a-zA-Z0-9 ,'-]{1,80}$`)
	fontSizeRe         = regexp.MustCompile(`^[+-]?[1-7]$`)
)

// Properti CSS inline yang diizinkan (tanpa background/background-image/position agar tidak ada url() & overlay)
var mailCSSProps = []string{
	"color", "background-color", "font-family", "font-size", "font-weight", "font-style", "text-align",
	"text-decoration", "text-transform", "line-height", "letter-spacing", "white-space", "word-break",
	"vertical-align", "display", "float", "list-style-type",
	"padding", "padding-top", "padding-right", "padding-bottom", "padding-left",
	"margin", "margin-top", "margin-right", "margin-bottom", "margin-left",
	"border", "border-top", "border-right", "border-bottom", "border-left", "border-color", "border-width",
	"border-style", "border-radius", "border-collapse",
	"width", "min-width", "max-width", "height", "max-height",
}

// mailPolicy dibangun sekali; bluemonday aman dipakai konkuren setelah selesai dikonfigurasi
var mailPolicy = sync.OnceValue(func() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowElements("center", "font", "span", "div", "hr", "u", "s", "strike", "small", "big", "sub", "sup")

	// Batasi nilai atribut font dan tata letak dengan regex ketat agar tidak menimpa perlindungan UGCPolicy
	layoutEls := []string{"table", "thead", "tbody", "tfoot", "tr", "td", "th", "div", "p", "img", "center", "hr"}
	alignEls := []string{"table", "thead", "tbody", "tfoot", "tr", "td", "th", "div", "p", "center", "hr"}
	tableEls := []string{"table", "thead", "tbody", "tfoot", "tr", "td", "th"}
	p.AllowAttrs("color").Matching(colorAttrRe).OnElements("font")
	p.AllowAttrs("face").Matching(fontFaceRe).OnElements("font")
	p.AllowAttrs("size").Matching(fontSizeRe).OnElements("font")
	p.AllowAttrs("align").Matching(bluemonday.CellAlign).OnElements(alignEls...)
	p.AllowAttrs("valign").Matching(bluemonday.CellVerticalAlign).OnElements(tableEls...)
	p.AllowAttrs("width", "height").Matching(bluemonday.NumberOrPercent).OnElements(layoutEls...)
	p.AllowAttrs("bgcolor").Matching(colorAttrRe).OnElements(layoutEls...)
	p.AllowAttrs("cellpadding", "cellspacing", "border", "colspan", "rowspan").
		Matching(bluemonday.Integer).OnElements(tableEls...)

	p.AllowStyles(mailCSSProps...).Globally()
	p.RequireParseableURLs(true)
	p.AllowURLSchemeWithCustomPolicy("data", isSafeRasterDataURL)
	p.AllowRelativeURLs(true) // hanya untuk path proxy /api/mail/img; href relatif & cite sudah dibuang di pre-pass
	p.AllowURLSchemes("http", "https", "mailto")
	p.RequireNoFollowOnLinks(true)
	p.RequireNoReferrerOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	return p
})

// SanitizeHTML menulis ulang resource lalu menyaring dengan allowlist; bluemonday selalu menjadi gerbang terakhir
func SanitizeHTML(in SanitizeInput) (string, int) {
	if strings.TrimSpace(in.HTML) == "" {
		return "", 0
	}
	rewritten, blocked := rewriteResources(in)
	return mailPolicy().Sanitize(rewritten), blocked
}

// rewriteResources: cid → data URI, gambar remote → proxy/blokir, buang atribut resource berbahaya & href non-absolut
func rewriteResources(in SanitizeInput) (string, int) {
	z := html.NewTokenizer(strings.NewReader(in.HTML))
	var b strings.Builder
	b.Grow(len(in.HTML))
	blocked := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return b.String(), blocked
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			keep := true
			attrs := tok.Attr[:0]
			for _, a := range tok.Attr {
				key := strings.ToLower(a.Key)
				if droppedAttrs[key] {
					if (key == "srcset" || key == "background") && strings.TrimSpace(a.Val) != "" {
						blocked++
					}
					continue
				}
				switch {
				case tok.DataAtom == atom.Img && key == "src":
					val, ok, isBlocked := resolveImageSrc(a.Val, in)
					if isBlocked {
						blocked++
					}
					if !ok {
						keep = false
						continue
					}
					a.Val = val
				case key == "href":
					if !isAllowedLink(a.Val) {
						continue
					}
				}
				attrs = append(attrs, a)
			}
			if !keep {
				continue // buang <img> tanpa sumber yang sah
			}
			tok.Attr = attrs
			b.WriteString(tok.String())
		default:
			b.Write(z.Raw())
		}
	}
}

// resolveImageSrc mengembalikan (nilai baru, dipertahankan?, dihitung sebagai diblokir?)
func resolveImageSrc(raw string, in SanitizeInput) (string, bool, bool) {
	v := strings.TrimSpace(raw)
	lower := strings.ToLower(v)
	switch {
	case strings.HasPrefix(lower, "cid:"):
		cid := strings.Trim(v[4:], "<> ")
		if u, err := url.PathUnescape(cid); err == nil {
			cid = u
		}
		if d, ok := in.Inline[strings.ToLower(cid)]; ok {
			if norm, ok := normalizeRasterDataURI(d); ok {
				return norm, true, false
			}
		}
		return "", false, false
	case strings.HasPrefix(lower, "data:"):
		if norm, ok := normalizeRasterDataURI(v); ok {
			return norm, true, false
		}
		return "", false, false
	case strings.HasPrefix(lower, "https://"), strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "//"):
		if strings.HasPrefix(lower, "//") {
			v = "https:" + v
		}
		if in.Mode == ImagesProxy && in.Proxy != nil {
			if u, err := url.Parse(v); err == nil && u.Host != "" && u.User == nil {
				return in.Proxy(u.String()), true, false
			}
		}
		return "", false, true
	}
	return "", false, false
}

// isSafeRasterDataURL memvalidasi *url.URL agar hanya menerima data URI gambar raster base64
func isSafeRasterDataURL(u *url.URL) bool {
	if u == nil || strings.ToLower(u.Scheme) != "data" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	loc := rasterDataPrefixRe.FindStringIndex(u.Opaque)
	if loc == nil {
		return false
	}
	payload := u.Opaque[loc[1]:]
	if payload == "" {
		return false
	}
	_, err := base64.StdEncoding.DecodeString(payload)
	return err == nil
}

// normalizeRasterDataURI memvalidasi dan menormalkan prefix data URI gambar raster ke huruf kecil
func normalizeRasterDataURI(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !isSafeRasterDataURL(u) {
		return "", false
	}
	loc := rasterDataPrefixRe.FindStringIndex(u.Opaque)
	return "data:" + strings.ToLower(u.Opaque[:loc[1]]) + u.Opaque[loc[1]:], true
}

// isAllowedLink hanya menerima tautan absolut http/https atau mailto
func isAllowedLink(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	}
	return false
}
