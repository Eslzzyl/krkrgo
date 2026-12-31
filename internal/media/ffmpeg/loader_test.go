package ffmpeg

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestLibraryNamesMatchPlatformPackages(t *testing.T) {
	for _, tc := range []struct {
		goos string
		want []string
	}{
		{"ios", []string{filepath.Join("libavcodec.framework", "libavcodec"), "libavcodec.63.dylib", "libavcodec.dylib"}},
		{"darwin", []string{"libavcodec.63.dylib", "libavcodec.dylib"}},
		{"windows", []string{"avcodec-63.dll", "avcodec.dll"}},
		{"linux", []string{"libavcodec.so.63", "libavcodec.so"}},
		{"android", []string{"libavcodec.so.63", "libavcodec.so"}},
	} {
		if got := libraryNames("avcodec", tc.goos); !slices.Equal(got, tc.want) {
			t.Errorf("%s: decoder candidates %v, want %v", tc.goos, got, tc.want)
		}
	}
}
