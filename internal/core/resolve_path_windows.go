//go:build windows

package core

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// ResolveExistingPath canonicalizes an existing path. For an ordinary local
// Windows path, asking the open handle for its final path avoids a separate
// symlink and case query for every component.
func ResolveExistingPath(path string) (string, error) {
	if len(path) >= 3 && path[1] == ':' && path[2] == '\\' {
		if native, err := windows.UTF16PtrFromString(path); err == nil {
			if file, err := windows.CreateFile(native, windows.FILE_READ_ATTRIBUTES,
				windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
				nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0); err == nil {
				var buf [windows.MAX_PATH]uint16
				n, err := windows.GetFinalPathNameByHandle(file, &buf[0], uint32(len(buf)), 0)
				_ = windows.CloseHandle(file)
				if err == nil && n < uint32(len(buf)) {
					const prefix = `\\?\`
					if final, ok := strings.CutPrefix(windows.UTF16ToString(buf[:n]), prefix); ok &&
						len(final) >= 3 && final[1] == ':' && final[2] == '\\' {
						return final, nil
					}
				}
			}
		}
	}
	return filepath.EvalSymlinks(path)
}
