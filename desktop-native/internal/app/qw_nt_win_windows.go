//go:build windows

package app

const qwNtWSExTransparent = 0x00000020

// qwNtWindowClickThrough reads the real WS_EX_TRANSPARENT flag from hwnd so
// the notification pointer poll can recover if the native window's style
// ever disagrees with the cached click-through flag.
func qwNtWindowClickThrough(hwnd uintptr) (bool, bool) {
	if hwnd == 0 || slwCall(slwIsWindow, hwnd) == 0 {
		return false, false
	}
	ex := slwCall(slwGetWindowLongPtrW, hwnd, slwIndex(slwGWLExStyle))
	return ex&qwNtWSExTransparent != 0, true
}
