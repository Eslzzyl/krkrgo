//go:build !windows

package ffmpeg

import "syscall"

const avErrorAgain = -int32(syscall.EAGAIN)
