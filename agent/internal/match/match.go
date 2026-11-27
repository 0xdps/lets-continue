package match

import (
	"path"
	"path/filepath"
	"strings"
)

// Any reports whether path matches any glob. Patterns use slash separators.
// A leading ** / matches that suffix anywhere in the path.
func Any(filePath string, globs []string) bool {
	if filePath == "" || len(globs) == 0 {
		return false
	}
	cleaned := filepath.ToSlash(filepath.Clean(filePath))
	base := path.Base(cleaned)
	for _, glob := range globs {
		if globMatch(cleaned, base, filepath.ToSlash(glob)) {
			return true
		}
	}
	return false
}

func globMatch(cleaned, base, glob string) bool {
	if glob == "" {
		return false
	}
	if ok, _ := path.Match(glob, cleaned); ok {
		return true
	}
	if ok, _ := path.Match(glob, base); ok {
		return true
	}
	if strings.HasPrefix(glob, "**/") {
		suffix := strings.TrimPrefix(glob, "**/")
		if strings.HasSuffix(suffix, "/**") {
			dir := strings.TrimSuffix(suffix, "/**")
			return cleaned == dir || strings.Contains(cleaned, "/"+dir+"/") || strings.HasSuffix(cleaned, "/"+dir)
		}
		if cleaned == suffix || strings.HasSuffix(cleaned, "/"+suffix) {
			return true
		}
		if ok, _ := path.Match(suffix, base); ok {
			return true
		}
	}
	return false
}
