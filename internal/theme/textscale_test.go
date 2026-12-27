package theme

import "testing"

func TestMetricsForText(t *testing.T) {
	base, ok := MetricsFor(DensityDefault)
	if !ok {
		t.Fatal("the default density has no metrics")
	}
	for _, scale := range []int{0, 75, 100} {
		if got := base.ForText(scale).Text(77); got != 77 {
			t.Errorf("Text(77) at %d%% = %d, want 77", scale, got)
		}
	}
	big := base.ForText(150)
	if got := big.Text(77); got != 116 {
		t.Errorf("Text(77) at 150%% = %d, want 116", got)
	}
	if big.StandardControl != big.Text(base.StandardControl) || big.MenuItem != big.Text(base.MenuItem) {
		t.Errorf("controls did not grow with the text: %+v", big)
	}
	if big.CardPadding != base.CardPadding || big.IconNormal != base.IconNormal {
		t.Errorf("spacing and icons must keep the density's sizes: %+v", big)
	}
	if got := base.ForText(10 * FontScaleMax).TextScale; got != FontScaleMax {
		t.Errorf("scale = %d, want it bounded at %d", got, FontScaleMax)
	}
}
