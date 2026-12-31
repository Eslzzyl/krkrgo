//go:build !darwin && !linux && !windows

package host

import runtime "github.com/eslzzyl/krkrgo/internal/runtime"

type unsupportedCursorDevice struct{}

func newCursorDevice() runtime.CursorDevice { return unsupportedCursorDevice{} }

func (unsupportedCursorDevice) SetPosition(int32, int32) error {
	return runtime.UnsupportedDevice("cursor positioning")
}

func (unsupportedCursorDevice) cursorPosition() (float64, float64, bool) { return 0, 0, false }
func nativeCursorPixelScale(float64) float64                             { return 1 }
