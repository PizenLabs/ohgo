package tools

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
)

// sniffImageMediaType validates the bytes a reference names. A path extension
// is a hint, not proof: a text file named .png must not be sent to a model as
// an image. Supported transports are PNG, JPEG, GIF, and WebP.
func sniffImageMediaType(data []byte) (mediaType, kind string, ok bool) {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png", "PNG", true
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg", "JPEG", true
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return "image/gif", "GIF", true
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp", "WebP", true
	}
	return "", "", false
}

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

// imageInputRefusal is the one message the read path gives for a raster image.
//
// The read tool is text-only, but the turn pipeline can attach a user's "@"
// reference as image input. The refusal must separate those capabilities: it
// must not claim the model saw the image, and it must not send the model on an
// OCR or conversion detour that cannot produce an observation.
func imageInputRefusal(display, kind string, bytes int) string {
	size := ""
	if bytes > 0 {
		size = fmt.Sprintf(", %d bytes", bytes)
	}
	return fmt.Sprintf(
		"%s is a %s image%s. The read tool returns text only, so it cannot return image pixels. "+
			"If the user referenced this image with @, it is attached to the request as image input when the active model accepts images. "+
			"Otherwise use the verify tool's browser and geometry checks for rendered evidence. "+
			"Do not attempt OCR, image conversion, or pixel inspection through read.",
		display, kind, size)
}
