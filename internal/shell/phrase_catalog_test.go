package shell

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/settings"
)

// readPhrases loads one language's catalog as written on disk.
func readPhrases(t *testing.T, locale string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "i18n", "catalog", locale+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var catalog map[string]string
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	return catalog
}

// spokenLiterals is every literal handed to the phrase lookup: a new sentence
// passed to say without a translation would otherwise show in English inside
// a translated page and nothing would report it.
func spokenLiterals(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				name = fn.Name
			case *ast.SelectorExpr:
				name = fn.Sel.Name
			}
			first, last := 0, 1
			switch name {
			case "say", "sayf":
			case "phrase":
				first, last = 1, 2
			case "sayCount":
				first, last = 2, 4
			default:
				return true
			}
			for _, arg := range call.Args[min(first, len(call.Args)):min(last, len(call.Args))] {
				if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					text, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					found[text] = fset.Position(lit.Pos()).String()
				}
			}
			return true
		})
	}
	return found
}

func TestEverySpokenPhraseIsTranslated(t *testing.T) {
	spoken := spokenLiterals(t)
	if len(spoken) < 100 {
		t.Fatalf("found %d phrases; the lookup was renamed and this test no longer sees them", len(spoken))
	}
	for _, locale := range []string{"es", "pt", "ja", "ko", "ru"} {
		catalog := readPhrases(t, locale)
		for text, at := range spoken {
			if catalog["phrase."+text] == "" {
				t.Errorf("%s: %s has no translation for %q", at, locale, text)
			}
		}
	}
}

func TestEverySettingIsTranslated(t *testing.T) {
	catalog := readPhrases(t, "ja")
	entries := settings.Default().All()
	localized := settings.Default().Localized("ja").All()
	if len(entries) == 0 || len(entries) != len(localized) {
		t.Fatalf("got %d settings and %d in Japanese", len(entries), len(localized))
	}
	// A template's label is the name of the program it writes for.
	for i, e := range entries {
		for what, pair := range map[string][2]string{"label": {e.Label, localized[i].Label}, "description": {e.Describe, localized[i].Describe}} {
			english, shown := pair[0], pair[1]
			if english != "" && !strings.HasPrefix(e.Path, "theme.templates.") && shown == english && catalog["phrase."+english] == "" {
				t.Errorf("%s has an untranslated %s: %q", e.Path, what, english)
			}
		}
	}
}
