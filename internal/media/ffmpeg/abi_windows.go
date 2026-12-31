//go:build windows

package ffmpeg

// The FFmpeg sidecar uses the C runtime's EAGAIN (11). Go's Windows
// syscall.EAGAIN is a synthetic errno with a different value.
const avErrorAgain int32 = -11
