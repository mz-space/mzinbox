// Package qr renders QR codes as inline SVG server-side so pages need no
// third-party scripts.
package qr

import (
	"fmt"
	"strings"

	qrlib "rsc.io/qr"
)

// SVG renders text as a square SVG with a 4-module quiet zone.
func SVG(text string) (string, error) {
	c, err := qrlib.Encode(text, qrlib.M)
	if err != nil {
		return "", err
	}
	const quiet = 4
	n := c.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, n, n)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/><path fill="#111827" d="`, n, n)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}
