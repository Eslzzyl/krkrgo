//go:build !windows

package runtime

const canWatchImagePaths = false

type imagePathWatch []struct{}

func watchImagePaths(...string) imagePathWatch { return nil }
func (imagePathWatch) unchanged() bool         { return false }
func (imagePathWatch) close()                  {}

func imageOverlayDirectory(string) map[string]struct{} { return nil }
func plainImageOverlayBasename(string) bool            { return false }
