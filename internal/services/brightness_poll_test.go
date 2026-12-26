package services

import (
	"testing"
	"time"
)

// Reading a monitor over DDC is slow, so a poll reuses a recent level.
func TestDDCReadReusesARecentLevel(t *testing.T) {
	d := &ddcDev{devRoot: t.TempDir(), cache: 40, cacheAt: time.Now().Add(-20 * time.Second)}
	if level, err := d.Read(); err != nil || level != 40 {
		t.Fatalf("20 s old level = %d, %v; want 40 without opening the bus", level, err)
	}
	d.cacheAt = time.Now().Add(-time.Minute)
	if _, err := d.Read(); err == nil {
		t.Fatal("a minute-old level was reused")
	}
}
