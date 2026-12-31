//go:build windows

package runtime

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/eslzzyl/krkrgo/internal/core"
	"golang.org/x/sys/windows"
)

const canWatchImagePaths = true

type imagePathWatch []windows.Handle

func watchImagePaths(roots ...string) imagePathWatch {
	// Observe the trees for resource changes, and each containing directory
	// for renames or replacements of the directory being watched.
	paths := make(map[string]bool)
	for _, root := range roots {
		if root == "" {
			continue
		}
		volume := filepath.VolumeName(root)
		if len(volume) != 2 || !filepath.IsAbs(root) {
			return nil
		}
		volumeRoot := volume + `\`
		volumeName, err := windows.UTF16PtrFromString(volumeRoot)
		const driveFixed = 3
		if err != nil || windows.GetDriveType(volumeName) != driveFixed {
			return nil
		}
		canonical, err := core.ResolveExistingPath(root)
		if err != nil || !strings.EqualFold(canonical, root) {
			return nil
		}
		paths[root] = true
		for dir := root; dir != volumeRoot; {
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			if _, exists := paths[parent]; !exists {
				paths[parent] = false
			}
			dir = parent
		}
	}
	if len(paths) == 0 || len(paths) > 64 {
		return nil
	}
	order := make([]string, 0, len(paths))
	for path := range paths {
		order = append(order, path)
	}
	sort.Slice(order, func(i, j int) bool { return len(order[i]) < len(order[j]) })
	watch := make(imagePathWatch, 0, len(paths))
	for _, path := range order {
		tree := paths[path]
		filter := uint32(windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
			windows.FILE_NOTIFY_CHANGE_ATTRIBUTES | windows.FILE_NOTIFY_CHANGE_SECURITY)
		if tree {
			filter |= windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_CREATION
		}
		handle, err := windows.FindFirstChangeNotification(path, tree, filter)
		if err != nil {
			watch.close()
			return nil
		}
		watch = append(watch, handle)
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		canonical, err := core.ResolveExistingPath(root)
		if err != nil || !strings.EqualFold(canonical, root) {
			watch.close()
			return nil
		}
	}
	return watch
}

func (w imagePathWatch) unchanged() bool {
	event, err := windows.WaitForMultipleObjects(w, false, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

func (w imagePathWatch) close() {
	for _, handle := range w {
		_ = windows.FindCloseChangeNotification(handle)
	}
}

// imageOverlayDirectory gathers long names and their DOS aliases from one
// enumeration. A nil result leaves individual Lstat calls authoritative.
func imageOverlayDirectory(dir string) map[string]struct{} {
	name, err := windows.UTF16PtrFromString(filepath.Join(dir, "*"))
	if err != nil {
		return nil
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return nil
	}
	defer windows.FindClose(h)
	entries := make(map[string]struct{})
	for range 64 {
		for _, utf16 := range [2][]uint16{data.FileName[:], data.AlternateFileName[:]} {
			name := windows.UTF16ToString(utf16)
			if name == "" || name == "." || name == ".." {
				continue
			}
			if !plainImageOverlayBasename(name) {
				return nil
			}
			entries[strings.ToLower(name)] = struct{}{}
		}
		if err := windows.FindNextFile(h, &data); err != nil {
			if err == windows.ERROR_NO_MORE_FILES {
				return entries
			}
			return nil
		}
	}
	return nil // Large directories are cheaper to probe by name.
}

func plainImageOverlayBasename(name string) bool {
	// Win32 normalizes reserved names and trailing dots and spaces. Non-ASCII
	// files use the filesystem's case table, so leave all of these to Lstat.
	if name == "" || !filepath.IsLocal(name) || strings.ContainsAny(name, `\/:*?"<>|`) ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	for i := range len(name) {
		if name[i] < 32 || name[i] >= 127 {
			return false
		}
	}
	return true
}
