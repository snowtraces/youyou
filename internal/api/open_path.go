package api

import (
	"net/url"
	"path/filepath"
)

func OpenPath(path string, reveal bool) error {
	return openPlatformPath(path, reveal)
}

func fileURL(path string) string {
	path = filepath.ToSlash(path)
	if len(path) >= 2 && path[1] == ':' {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}
