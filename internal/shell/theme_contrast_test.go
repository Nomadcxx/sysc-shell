package shell

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
)

// Every bundled palette, in each mode: a selected control must differ from an
// unselected one by 3:1, and secondary, accent and error text must read at
// 4.5:1 on every ground a panel paints it on.
func TestSelectionAndQuietTextContrast(t *testing.T) {
	check := func(name string, th Theme) {
		s := th.Style()
		p := th.Palette
		grounds := map[string]Color{
			"surface": p.Surface, "card": p.SurfaceContainerHigh, "control": p.SurfaceContainerHighest,
		}
		ratio := func(a, b Color) float64 { return theme.ContrastRatio(theme.Color(a), theme.Color(b)) }
		if got := ratio(s.Selected, p.SurfaceContainerHighest); got < 2.99 {
			t.Errorf("%s: selected fill against a resting control = %.2f, want 3", name, got)
		}
		if got := ratio(s.OnSelected, s.Selected); got < 4.49 {
			t.Errorf("%s: selected label = %.2f, want 4.5", name, got)
		}
		for ground, bg := range grounds {
			for tone, fg := range map[string]Color{"subtle": s.Subtle, "accent": s.AccentText, "error": s.ErrorText} {
				if got := ratio(fg, bg); got < 4.49 {
					t.Errorf("%s: %s text on %s = %.2f, want 4.5", name, tone, ground, got)
				}
			}
		}
	}
	check("fallback", ThemeFrom(config.Default(), config.Default().Bar))
	for _, palette := range theme.PaletteNames() {
		for _, mode := range []string{"dark", "light"} {
			tokens, ok := theme.NamedPalette(palette, mode, false)
			if !ok {
				continue
			}
			parsed, err := parsePalette(tokens)
			if err != nil {
				t.Fatal(err)
			}
			th := ThemeFrom(config.Default(), config.Default().Bar)
			th.Palette = parsed
			applyFlat(&th)
			check(palette+"/"+mode, th)
		}
	}
}
