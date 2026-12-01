package ai

import (
	"path/filepath"
	"strings"
)

// ImageMediaTypeForPath returns the provider media type for a path whose
// extension is a format every supported image transport accepts.
//
// The extension names a candidate only. A caller that sends bytes must still
// validate their magic; this helper exists so the composer can route an "@"
// reference to image input without importing the execution tools.
func ImageMediaTypeForPath(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	}
	return "", false
}
