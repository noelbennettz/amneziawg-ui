package i18n

import (
	"os"
	"path/filepath"
	"testing"
)

// The header is what a browser sends: a list of tags, most wanted first,
// optionally with q-values. The answer is the tag the panel speaks, and "" when
// it speaks none of them.
func TestBestTag(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"", ""},
		{"en-US,en;q=0.9", "en"},
		{"ru-RU,ru;q=0.9,en-US;q=0.8", "ru"},
		{"fr-CA,fr;q=0.9", "fr"},
		{"es-MX,es;q=0.9", "es"},
		{"zh-CN,zh;q=0.9", "zh-Hans"},
		{"zh-TW,zh;q=0.9", "zh-TW"},
		{"zh-HK", "zh-TW"},
		{"zh-Hant-TW", "zh-TW"},
		{"zh", "zh-Hans"},
		{"zh_Hant", "zh-TW"},
		// The preferred language is the one with the highest q, whatever
		// order the list is in, and a language the panel lacks is skipped
		// rather than swallowing the whole header.
		{"de-DE,es;q=0.8", "es"},
		{"ru;q=0.4,fr;q=0.9", "fr"},
		{"de-DE", ""},
		{"*", ""},
		// q=0 means "not acceptable", and a broken q is not a preference.
		{"ru;q=0,es;q=0.5", "es"},
		{"ru;q=not-a-number,es;q=0.5", "es"},
		// A tag that is nothing but separators names no language. It used
		// to panic on the empty split and turn /login into a 500.
		{"-", ""},
		{"_", ""},
		{"-,en;q=0.5", "en"},
		{"de-,,-", ""},
	}

	for _, c := range cases {
		if got := BestTag(c.header); got != c.want {
			t.Errorf("Accept-Language %q: tag = %q, want %q", c.header, got, c.want)
		}
	}
}

// The two forms the dictionaries carry, and the one language whose rule is not
// "1 is singular": French counts zero as a singular.
func TestPluralForm(t *testing.T) {
	cases := []struct {
		lang  string
		count float64
		want  string
	}{
		{"en", 0, "other"},
		{"en", 1, "one"},
		{"en", 2, "other"},
		{"zh-Hans", 1, "one"},
		{"zh-Hans", 7, "other"},
		{"ru", 1, "one"},
		{"ru", 3, "other"},
		{"fr", 0, "one"},
		{"fr", 1, "one"},
		{"fr", 2, "other"},
	}
	for _, c := range cases {
		if got := PluralForm(c.lang, c.count); got != c.want {
			t.Errorf("%s count %v: form = %q, want %q", c.lang, c.count, got, c.want)
		}
	}
}

// catalog writes a two-language dictionary into a temp dir and loads it. The
// entries are the shapes the real files carry: a sentence, a counted pair, and
// a key only English has.
func catalog(t *testing.T) *Catalog {
	t.Helper()

	dir := t.TempDir()
	en := `{
		"Sign in": "Sign in",
		"Server \"{{.Name}}\" started": "Server \"{{.Name}}\" started",
		"{{.Count}} characters": {"one": "{{.Count}} character", "other": "{{.Count}} characters"},
		"Only in English": "Only in English"
	}`
	ru := `{
		"Sign in": "Войти",
		"Server \"{{.Name}}\" started": "Сервер \"{{.Name}}\" запущен",
		"{{.Count}} characters": {"one": "{{.Count}} символ", "other": "{{.Count}} символов"}
	}`
	for name, body := range map[string]string{"en.json": en, "ru.json": ru} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	c, err := loadFS(os.DirFS(dir), ".")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

func TestResolve(t *testing.T) {
	c := catalog(t)

	if got := c.Resolve("ru-RU,ru;q=0.9"); got != "ru" {
		t.Errorf("a Russian browser resolves to %q", got)
	}
	if got := c.Resolve("de-DE"); got != Default {
		t.Errorf("a language the panel lacks resolves to %q, want %q", got, Default)
	}
	// zh-TW is a language the panel speaks, but this catalogue was built
	// without a file for it: a request must land on a dictionary that
	// exists rather than on the tag it asked for.
	if got := c.Resolve("zh-TW"); got != Default {
		t.Errorf("a tag with no file resolves to %q, want %q", got, Default)
	}
}

// One sentence, in one language, with its placeholder filled: the three things
// the page needs from a dictionary.
func TestT(t *testing.T) {
	c := catalog(t)

	if got := c.T("ru", "Sign in", nil); got != "Войти" {
		t.Errorf("Sign in = %q", got)
	}
	if got := c.T("ru", `Server "{{.Name}}" started`, map[string]any{"Name": "edge"}); got != `Сервер "edge" запущен` {
		t.Errorf("the placeholder was not filled: %q", got)
	}
	// A counted sentence takes the form its number does.
	if got := c.T("ru", "{{.Count}} characters", map[string]any{"Count": 1}); got != "1 символ" {
		t.Errorf("count 1 = %q", got)
	}
	if got := c.T("ru", "{{.Count}} characters", map[string]any{"Count": 5}); got != "5 символов" {
		t.Errorf("count 5 = %q", got)
	}
	// A key only the source language carries comes back as the English
	// sentence, not as the key and not as an empty line.
	if got := c.T("ru", "Only in English", nil); got != "Only in English" {
		t.Errorf("an untranslated key = %q", got)
	}
	// A key no file carries is its own English sentence.
	if got := c.T("ru", "Nothing says this", nil); got != "Nothing says this" {
		t.Errorf("an unknown key = %q", got)
	}
	// A placeholder with no value leaves the key alone rather than putting
	// "<no value>" in front of an operator.
	if got := c.T("ru", `Server "{{.Name}}" started`, nil); got != `Server "{{.Name}}" started` {
		t.Errorf("a missing placeholder = %q", got)
	}
}

// Dict is the whole page dictionary: the requested language over English, so a
// key the translation has not reached yet still reads as a sentence.
func TestDictMergesOverEnglish(t *testing.T) {
	c := catalog(t)
	dict := c.Dict("ru")

	if dict["Sign in"] != "Войти" {
		t.Errorf("Sign in = %v", dict["Sign in"])
	}
	if dict["Only in English"] != "Only in English" {
		t.Errorf("a key only English has = %v", dict["Only in English"])
	}
	if _, ok := dict["{{.Count}} characters"].(map[string]any); !ok {
		t.Errorf("the counted pair did not survive as a pair: %T", dict["{{.Count}} characters"])
	}
	if c.Dict("en")["Sign in"] != "Sign in" {
		t.Error("the English dictionary was not the English one")
	}
}

// A directory with no dictionary is an error and an empty catalogue: the panel
// still opens, in the language it was written in.
func TestLoadWithoutFiles(t *testing.T) {
	c, err := loadFS(os.DirFS(t.TempDir()), ".")
	if err == nil {
		t.Fatal("an empty directory loaded without an error")
	}
	if c == nil {
		t.Fatal("no catalogue came back with the error")
	}
	if got := c.T("ru", "Sign in", nil); got != "Sign in" {
		t.Errorf("an empty catalogue answered %q", got)
	}
	if c.Speaks("ru") {
		t.Error("an empty catalogue claims to speak Russian")
	}
}
