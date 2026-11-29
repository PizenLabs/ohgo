package tools

import (
	"fmt"
	"path/filepath"
	"strings"
)

// rasterImageKind reports the image format named by a path's extension.
//
// Only raster formats are named. An SVG is text and stays readable as source,
// which is also the useful observation for a logo or icon change.
func rasterImageKind(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "PNG", true
	case ".jpg", ".jpeg":
		return "JPEG", true
	case ".gif":
		return "GIF", true
	case ".webp":
		return "WebP", true
	case ".avif":
		return "AVIF", true
	case ".heic", ".heif":
		return "HEIF", true
	case ".bmp":
		return "BMP", true
	case ".tif", ".tiff":
		return "TIFF", true
	case ".ico":
		return "icon", true
	}
	return "", false
}

// imageInputRefusal is the one message the runtime gives for a raster image the
// model cannot see.
//
// A generic "binary file" or "over the context limit" error stated the
// limitation but not the alternative, so a model spent a whole run on sips,
// raw PNG decoding, and Vision OCR trying to read a screenshot. The image is
// symptom evidence: the target and its behaviour come from source and the
// browser geometry check, and the refusal must say so and name what not to do.
func imageInputRefusal(display, kind string, bytes int) string {
	size := ""
	if bytes > 0 {
		size = fmt.Sprintf(", %d bytes", bytes)
	}
	return fmt.Sprintf(
		"%s is a %s image%s. The runtime cannot decode images, so it is not attached as context. "+
			"Do not attempt OCR, image conversion, or pixel inspection: those calls cannot establish the target and waste the run. "+
			"Treat the image as a symptom report, identify the behaviour from the source, and prove the change with the verify tool's browser check and geometry assertions. "+
			"State plainly that the image itself was not read.",
		display, kind, size)
}
