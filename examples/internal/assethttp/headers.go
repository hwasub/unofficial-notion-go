package assethttp

import (
	"bytes"
	"encoding/xml"
	"net/http"
	"strings"
)

// SetHeaders permits inline media and serves SVG icons in a scriptless sandbox.
// Other files are downloads, even when the upstream claims they are images.
func SetHeaders(h http.Header, data []byte) {
	h.Set("X-Content-Type-Options", "nosniff")
	detected := http.DetectContentType(data)
	switch {
	case isSVG(data):
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		h.Set("Content-Type", "image/svg+xml")
	case strings.HasPrefix(detected, "image/") && detected != "image/svg+xml", strings.HasPrefix(detected, "audio/"), strings.HasPrefix(detected, "video/"):
		h.Set("Content-Type", detected)
	default:
		if detected != "application/pdf" {
			detected = "application/octet-stream"
		}
		h.Set("Content-Type", detected)
		h.Set("Content-Disposition", "attachment")
	}
}

func isSVG(data []byte) bool {
	prefix := data[:min(len(data), 8192)]
	prefix = bytes.TrimPrefix(prefix, []byte("\xef\xbb\xbf"))
	decoder := xml.NewDecoder(bytes.NewReader(prefix))
	for {
		tok, err := decoder.Token()
		if err != nil {
			return false
		}
		switch v := tok.(type) {
		case xml.StartElement:
			return v.Name.Local == "svg" && v.Name.Space == "http://www.w3.org/2000/svg"
		case xml.CharData:
			if len(bytes.TrimSpace(v)) != 0 {
				return false
			}
		}
	}
}
