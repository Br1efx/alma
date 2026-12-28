//go:build !windows

package app

func qwNtWindowClickThrough(uintptr) (bool, bool) { return false, false }
