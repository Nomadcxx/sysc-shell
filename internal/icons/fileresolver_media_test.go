package icons

import (
	"os"
	"path/filepath"
	"testing"
)

// Store previews are cached under their checksum with no extension, and
// published as WebP. The decoder reads the content, so neither may be refused
// by name.
func TestFileResolverAcceptsCachedMedia(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"0e317d6a6092311ea71943a936946798", "thumbnail.webp", "shot.png"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, ok := (FileResolver{}).Resolve(path, 64); !ok || got != path {
			t.Errorf("Resolve(%s) = %q, %v; want the path", name, got, ok)
		}
	}
	notes := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notes, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := (FileResolver{}).Resolve(notes, 64); ok {
		t.Error("a text file was accepted as an image")
	}
}
