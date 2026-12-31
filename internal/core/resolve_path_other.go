//go:build !windows

package core

import "path/filepath"

// ResolveExistingPath canonicalizes an existing path.
func ResolveExistingPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
