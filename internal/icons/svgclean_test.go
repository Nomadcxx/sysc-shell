package icons

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Every document here is one oksvg alone refuses or paints wrongly; at names
// a pixel that shows the difference.
func TestSVGsFromRealEditorsDraw(t *testing.T) {
	const open = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" xmlns:sodipodi="http://sodipodi.sourceforge.net/DTD/sodipodi-0.dtd" viewBox="0 0 24 24">`
	red, clear := [4]byte{0, 0, 255, 255}, [4]byte{}
	for name, tc := range map[string]struct {
		body string
		x, y int
		want [4]byte
	}{
		"editor metadata":               {`<sodipodi:namedview/><metadata><x/></metadata><rect width="24" height="24" fill="#f00"/>`, 12, 12, red},
		"inherited gradient":            {`<defs><linearGradient id="b" xlink:href="#a"/><linearGradient id="a"><stop offset="0" style="stop-color:#f00"/><stop offset="1" style="stop-color:#f00"/></linearGradient></defs><rect width="24" height="24" fill="url(#b)"/>`, 12, 12, red},
		"gradient defined after use":    {`<rect width="24" height="24" fill="url(#a)"/><linearGradient id="a"><stop offset="0" stop-color="#f00"/><stop offset="1" stop-color="#f00"/></linearGradient>`, 12, 12, red},
		"rect with one radius":          {`<rect width="24" height="24" ry="12" fill="#f00"/>`, 1, 1, clear},
		"gradient on a scaled shape":    {`<linearGradient id="a" gradientUnits="userSpaceOnUse" x1="0" x2="240"><stop offset=".6" stop-color="#f00"/><stop offset=".6" stop-color="#00f"/></linearGradient><rect width="240" height="240" transform="scale(.1)" fill="url(#a)"/>`, 6, 12, red},
		"rotated about a point":         {`<rect x="0" y="0" width="12" height="4" transform="rotate(90 12 12)" fill="#f00"/>`, 22, 4, red},
		"rotated about the origin":      {`<rect x="12" y="-12" width="12" height="4" transform="rotate(90)" fill="#f00"/>`, 10, 18, red},
		"skewed":                        {`<path d="M0 0H4V24H0z" transform="skewX(45) skewY(0)" fill="#f00"/>`, 14, 12, red},
		"scaled unevenly":               {`<path d="M0 0H4V24H0z" transform="scale(5 1)" fill="#f00"/>`, 18, 12, red},
		"moved one way":                 {`<path d="M0 0H4V24H0z" transform="translate(12)" fill="#f00"/>`, 14, 12, red},
		"stylesheet class":              {`<style>.a{fill:#f00}</style><rect class="a" width="24" height="24"/>`, 12, 12, red},
		"hidden shape":                  {`<rect width="24" height="24" fill="#f00" display="none"/>`, 12, 12, clear},
		"rect with only rx":             {`<rect width="24" height="24" rx="12" fill="#f00"/>`, 1, 1, clear},
		"gradient of one stop":          {`<linearGradient id="a"><stop style="stop-color:#f00;stop-opacity:1"/></linearGradient><rect width="24" height="24" fill="url(#a)"/>`, 12, 12, red},
		"gradient inherited by a group": {`<linearGradient id="a" gradientUnits="userSpaceOnUse" gradientTransform="scale(1)" x2="24"><stop stop-color="#f00"/><stop offset="1" stop-color="#f00"/></linearGradient><g fill="url(#a)"><rect width="24" height="24"/></g>`, 12, 12, red},
		"dashed stroke":                 {`<path stroke="#f00" stroke-width="4" stroke-dasharray="12 12" d="M0 12H24"/>`, 4, 12, red},
		"packed transform":              {`<path fill="#f00" transform="translate(12-12)scale(.5 1)" d="M0 12h24v24h-24z"/>`, 20, 12, red},
		"packed arc flags":              {`<path fill="#f00" d="M2 12a10 10 0 0120 0 10 10 0 01-20 0"/>`, 12, 18, red},
		"thin stroke scales":            {`<g transform="scale(.1)"><path stroke="#f00" fill="none" stroke-width="60" d="M0 120H240"/></g>`, 12, 14, red},
	} {
		img := decodeSVG([]byte(open+tc.body+`</svg>`), 24, 24)
		if img == nil {
			t.Errorf("%s: refused", name)
			continue
		}
		i := tc.y*img.Stride + tc.x*4
		if got := [4]byte(img.Pix[i : i+4]); got != tc.want {
			t.Errorf("%s: pixel %d,%d = %v, want %v", name, tc.x, tc.y, got, tc.want)
		}
	}
	for name, body := range map[string]string{
		"filtered shape":         `<filter id="f"/><rect width="9" height="9" filter="url(#f)"/>`,
		"unknown transform":      `<rect width="9" height="9" transform="spin(1)"/>`,
		"broken transform":       `<rect width="9" height="9" transform="scale(x)"/>`,
		"broken root transform":  `<linearGradient id="a" gradientTransform="scale(x)"><stop/></linearGradient><rect width="9" height="9"/>`,
		"broken arc flag":        `<path d="M0 0a1 1 0 5 5 1 1"/>`,
		"broken path number":     `<path d="M0 0L?"/>`,
		"unclosed skipped child": `<metadata><x>`,
		"unclosed shape":         `<g>`,
	} {
		if decodeSVG([]byte(open+body+`</svg>`), 24, 24) != nil {
			t.Errorf("%s was drawn", name)
		}
	}
	for name, doc := range map[string]string{
		"empty":             ``,
		"no size":           `<svg xmlns="http://www.w3.org/2000/svg"/>`,
		"hidden everything": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9" display="none"/>`,
	} {
		if decodeSVG([]byte(doc), 24, 24) != nil {
			t.Errorf("%s was drawn", name)
		}
	}
	// A size with units and no view box, and one that starts away from 0,0.
	for _, root := range []string{`width="24px" height="24px"`, `viewBox="100 100 24 24"`} {
		x := "0"
		if strings.HasPrefix(root, "view") {
			x = "100"
		}
		img := decodeSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" `+root+`><rect x="`+x+`" y="`+x+`" width="48" height="48" fill="#f00"/></svg>`), 48, 48)
		if img == nil || [4]byte(img.Pix[:4]) != red {
			t.Errorf("%s: corner is not painted", root)
		}
	}
}

// An app whose only icon uses a mask still gets one where librsvg is present.
func TestMaskedSVGWithoutARasterUsesLibrsvg(t *testing.T) {
	if _, err := exec.LookPath("rsvg-convert"); err != nil {
		t.Skip("rsvg-convert is not installed")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "Adwaita", "scalable", "apps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><mask id="m"><rect width="24" height="24" fill="#fff"/></mask><rect width="24" height="24" fill="#f00" mask="url(#m)"/></svg>`
	if err := os.WriteFile(filepath.Join(dir, "chat.svg"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	worker, _ := startWorkerAt(t, root)
	key := Square("chat", 24)
	if _, _, err := worker.Request(key); err != nil {
		t.Fatal(err)
	}
	img := awaitImage(t, worker, key)
	if img == nil || img.Width != 24 || img.Pix[12*img.Stride+12*4+2] != 255 {
		t.Fatalf("masked icon = %v", img)
	}
}

// One gradient of many stops placed on many shapes would otherwise multiply
// into gigabytes; a gradient that inherits from itself would not end.
func TestCraftedGradientsAreBounded(t *testing.T) {
	const open = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">`
	var b strings.Builder
	b.WriteString(open + `<linearGradient id="a" gradientUnits="userSpaceOnUse">` + strings.Repeat(`<stop/>`, 20000) + `</linearGradient>`)
	for i := range 2000 {
		b.WriteString(`<rect width="1" height="1" fill="url(#a)" transform="scale(1.` + strings.Repeat("1", i%9+1) + strings.Repeat("2", i/9%99+1) + `)"/>`)
	}
	if out, _, ok := cleanSVG([]byte(b.String()+`</svg>`), 24, 24); ok {
		t.Errorf("a multiplying document was accepted at %d bytes", len(out))
	}
	cleanSVG([]byte(open+`<linearGradient id="a" href="#a"/><rect width="9" height="9" fill="url(#a)"/></svg>`), 24, 24)
}

// The external renderer is another program: its absence, failure or nonsense
// must read as a missing icon.
func TestLibrsvgDecodeHandlesTheTool(t *testing.T) {
	picture := filepath.Join(t.TempDir(), "out.png")
	if err := os.WriteFile(picture, pngBytes(t, 24), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		script string
		drawn  bool
	}{
		"absent":   {"", false},
		"fails":    {"exit 1", false},
		"nonsense": {"echo no", false},
		"draws":    {"exec /bin/cat " + picture, true},
	} {
		dir := t.TempDir()
		if tc.script != "" {
			if err := os.WriteFile(filepath.Join(dir, "rsvg-convert"), []byte("#!/bin/sh\n"+tc.script+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir+":/bin:/usr/sbin-none")
		if tc.script == "" {
			t.Setenv("PATH", dir)
		}
		if img := librsvgDecode(t.Context(), "icon.svg", 24, 24); (img != nil) != tc.drawn {
			t.Errorf("%s: image = %v", name, img != nil)
		}
	}
}
