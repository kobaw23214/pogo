package web

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	"net/http"
	"time"
)

func serveReviewImage(w http.ResponseWriter, r *http.Request, data []byte) {
	mime := reviewImageMIME(data)
	if mime == "" {
		writeErr(w, http.StatusUnsupportedMediaType, errors.New("snapshot is not a supported raster image"))
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// Neither the extension nor a Git binary classification identifies an
// image. Check the captured bytes and never serve SVG or arbitrary content.
func reviewImageMIME(data []byte) string {
	mime := http.DetectContentType(data)
	le := binary.LittleEndian
	switch mime {
	case "image/jpeg", "image/png", "image/gif":
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
			return mime
		}
	case "image/webp":
		if len(data) >= 20 && int64(le.Uint32(data[4:]))+8 == int64(len(data)) && int64(le.Uint32(data[16:]))+20 <= int64(len(data)) {
			switch string(data[12:16]) {
			case "VP8 ", "VP8L", "VP8X":
				return mime
			}
		}
	case "image/bmp":
		// net/http checks only the letters BM. Require a bitmap header and
		// a valid pixel offset so a text file starting with BM cannot pass.
		if len(data) >= 26 {
			dib, offset := int64(le.Uint32(data[14:])), int64(le.Uint32(data[10:]))
			if dib >= 12 && 14+dib <= offset && offset < int64(len(data)) && int64(le.Uint32(data[2:])) == int64(len(data)) {
				return mime
			}
		}
	case "image/x-icon":
		// DetectContentType includes Windows cursor files. Accept only ICO.
		if len(data) >= 22 && data[2] == 1 {
			count := int64(le.Uint16(data[4:]))
			size, offset := int64(le.Uint32(data[14:])), int64(le.Uint32(data[18:]))
			if count > 0 && offset >= 6+count*16 && size > 0 && offset+size <= int64(len(data)) {
				return mime
			}
		}
	}
	// AVIF uses a BMFF file type box. Only the major brand and the list of
	// compatible brands count. Skip the minor version and all later boxes.
	if len(data) >= 16 && string(data[4:8]) == "ftyp" {
		end := int(binary.BigEndian.Uint32(data))
		if end >= 16 && end%4 == 0 && end < len(data) {
			for i := 8; i < end; i += 4 {
				if i != 12 && (string(data[i:i+4]) == "avif" || string(data[i:i+4]) == "avis") {
					return "image/avif"
				}
			}
		}
	}
	return ""
}
