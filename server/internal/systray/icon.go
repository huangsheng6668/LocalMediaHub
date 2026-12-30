package systray

import "encoding/binary"

// Windows LoadImage requires an ICO directory, even for a PNG image.
// Wrap the Web UI's 32×32 favicon to keep one source for the application icon.
func windowsIcon(png []byte) []byte {
	const offset = 6 + 16 // ICONDIR followed by a single ICONDIRENTRY
	icon := make([]byte, offset, offset+len(png))
	icon[2] = 1 // ICO
	icon[4] = 1 // one image
	icon[6], icon[7] = 32, 32
	icon[10], icon[12] = 1, 32 // one plane, 32 bits per pixel
	binary.LittleEndian.PutUint32(icon[14:], uint32(len(png)))
	binary.LittleEndian.PutUint32(icon[18:], offset)
	return append(icon, png...)
}
