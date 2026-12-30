package systray

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"

	"github.com/localmediahub/server/internal/web"
)

func TestWindowsIconWrapsFavicon(t *testing.T) {
	icon := windowsIcon(web.FaviconPNG)
	if !bytes.Equal(icon[:6], []byte{0, 0, 1, 0, 1, 0}) {
		t.Fatal("expected one ICO image")
	}
	size := binary.LittleEndian.Uint32(icon[14:])
	offset := binary.LittleEndian.Uint32(icon[18:])
	if offset != 22 || int(offset+size) != len(icon) {
		t.Fatalf("invalid image offset %d or size %d", offset, size)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(icon[offset:]))
	if err != nil || cfg.Width != int(icon[6]) || cfg.Height != int(icon[7]) {
		t.Fatalf("ICO directory does not match PNG: %+v, %v", cfg, err)
	}
}
