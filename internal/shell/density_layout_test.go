package shell

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/theme"
)

// A page whose layout fails closes the whole panel, so every page has to lay
// out at every density Settings offers.
func TestPagesLayOutAtEveryDensity(t *testing.T) {
	densities := append(theme.Densities(), theme.DensityStandard)
	for _, language := range []string{"en", "es", "ja", "ko", "pt", "ru"} {
		for _, density := range densities {
			t.Run(language+"/"+string(density), func(t *testing.T) {
				pagesLayOut(t, density, language)
			})
		}
	}
}

func pagesLayOut(t *testing.T, density theme.Density, language string) {
	for id, sections := range map[PanelID][]string{
		PanelControlCenter: controlCentreSectionIDs(),
		PanelSettings:      settingsSections,
	} {
		reg := newPanelRegistry(t)
		reg.cfg.Theme.Density = density
		reg.cfg.Session.Language = language
		keepInvalidationsDrained(t, reg)
		if err := reg.OpenPanel(id, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1920, OutH: 1080}); err != nil {
			t.Fatal(err)
		}
		panel := drainAux(t, reg, 2)[1].Open
		h := reg.panelHosts[id]
		settleHostAnimation(reg, h)
		for _, section := range sections {
			reg.mu.Lock()
			h.section = section
			reg.rebuildPanel(h)
			reg.mu.Unlock()
			if err := panel.Callbacks.Configure(int(panel.Width), int(panel.Height), 120); err != nil {
				t.Errorf("%s: %v", section, err)
			}
		}
		reg.Close()
	}
}

func controlCentreSectionIDs() []string {
	ids := make([]string, len(ccSections))
	for i, section := range ccSections {
		ids[i] = section.ID
	}
	return ids
}
