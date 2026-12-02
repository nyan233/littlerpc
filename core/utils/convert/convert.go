package convert

import "unsafe"

// StringToBytes returns a read-only view of str.
func StringToBytes(str string) []byte {
	data := *(**byte)(unsafe.Pointer(&str))
	return unsafe.Slice(data, len(str))
}

func BytesToString(p []byte) string {
	return *(*string)(unsafe.Pointer(&p))
}
