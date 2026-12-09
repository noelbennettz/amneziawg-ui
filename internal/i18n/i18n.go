package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"sync"
	"text/template"
)

// files is every dictionary the panel ships. They are compiled into the binary:
// the page cannot be served without them, and a deployment that forgets to copy
// a directory would otherwise answer in English and call it a language.
//
//go:embed translation/*.json
var files embed.FS

// Shipped is the catalog the binary carries. It fails only if a file in this
// repository is not valid JSON, which is a programming error the tests catch.
func Shipped() (*Catalog, error) {
	return loadFS(files, "translation")
}

// Catalog is every language the panel speaks, loaded once at startup. A
// deployment that ships no dictionary still runs: T then answers with the key,
// which is the English sentence the panel was written in.
type Catalog struct {
	mu     sync.RWMutex
	langs  map[string]map[string]any
	parsed map[string]*template.Template
}

// loadFS reads every *.json under dir. A directory that cannot be read is an
// error and an empty catalog at once: the panel says what it means in English
// rather than refusing to open, and the caller can put the reason in the log.
//
// It takes a file system rather than a path so the shipped dictionaries can be
// embedded and a test can be a temporary directory.
func loadFS(fsys fs.FS, dir string) (*Catalog, error) {
	c := &Catalog{langs: map[string]map[string]any{}, parsed: map[string]*template.Template{}}

	paths, err := fs.Glob(fsys, dir+"/*.json")
	if err != nil {
		return c, err
	}
	if len(paths) == 0 {
		return c, fmt.Errorf("no translation files in %s", dir)
	}

	for _, file := range paths {
		name := strings.TrimSuffix(path.Base(file), ".json")
		if name != "en" && !speaks(name) {
			// A file for a language the page's tag list does not carry can
			// never be chosen; loading it would only hide the mismatch.
			continue
		}
		raw, err := fs.ReadFile(fsys, file)
		if err != nil {
			return c, err
		}
		var entries map[string]any
		if err := json.Unmarshal(raw, &entries); err != nil {
			return c, fmt.Errorf("%s: %w", file, err)
		}
		c.langs[name] = entries
	}

	if _, ok := c.langs[Default]; !ok {
		return c, fmt.Errorf("no %s.json in %s", Default, dir)
	}
	return c, nil
}

// speaks reports whether tag is one of Languages.
func speaks(tag string) bool {
	for _, lang := range Languages {
		if lang == tag {
			return true
		}
	}
	return false
}

// Resolve is the language a request is answered in: the best of what its
// Accept-Language header asks for, and English when it asks for nothing the
// panel speaks.
func (c *Catalog) Resolve(header string) string {
	if tag := BestTag(header); tag != "" && c.Speaks(tag) {
		return tag
	}
	return Default
}

// Speaks reports whether the loaded dictionary carries lang.
func (c *Catalog) Speaks(lang string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, ok := c.langs[lang]
	return ok
}

// Dict is the whole dictionary for one language, English filled in underneath
// it so a key the translation has not reached yet reads as its source sentence
// rather than as a key. It is what the page hands its renderer.
func (c *Catalog) Dict(lang string) map[string]any {
	c.mu.RLock()
	defer c.mu.RUnlock()

	merged := make(map[string]any, len(c.langs[Default])+len(c.langs[lang]))
	for key, value := range c.langs[Default] {
		merged[key] = value
	}
	if lang != Default {
		for key, value := range c.langs[lang] {
			merged[key] = value
		}
	}
	return merged
}

// T is one sentence: the key looked up in lang, its count resolved to a form,
// and its {{.Field}} placeholders filled from data.
//
// A key the dictionary does not carry comes back as it stands - that is the
// English sentence - and a placeholder with no value in data leaves the whole
// key untranslated rather than putting "<no value>" in front of an operator.
func (c *Catalog) T(lang, key string, data map[string]any) string {
	sentence := c.Sentence(lang, key, data)

	if !strings.Contains(sentence, "{{") {
		return sentence
	}

	tmpl, err := c.template(lang, sentence)
	if err != nil {
		return key
	}

	var out strings.Builder
	if err := tmpl.Execute(&out, data); err != nil {
		return key
	}
	return out.String()
}

// Sentence is the entry T starts from: the translation for key in lang, with a
// counted one resolved to the form its number takes. An entry that is not a
// string - a count with no number to choose a form by - falls back to the
// source sentence, which is the English one.
func (c *Catalog) Sentence(lang, key string, data map[string]any) string {
	c.mu.RLock()
	entry, ok := c.langs[lang][key]
	if !ok || entry == nil {
		entry = c.langs[Default][key]
	}
	c.mu.RUnlock()

	switch value := entry.(type) {
	case string:
		return value
	case map[string]any:
		form := PluralForm(lang, countOf(data))
		if text, ok := value[form].(string); ok {
			return text
		}
		if text, ok := value["other"].(string); ok {
			return text
		}
	}
	return key
}

// countOf is the number a counted sentence is filled in with: the Count field,
// which is the name every plural key in the dictionaries uses.
func countOf(data map[string]any) float64 {
	switch value := data["Count"].(type) {
	case int:
		return float64(value)
	case int64:
		return float64(value)
	case float64:
		return value
	}
	return 0
}

// template parses one sentence, once. The sentences are the dictionary's own
// text and the data is the caller's map, so a parse failure is a broken
// translation rather than anything a request can cause - it is answered with
// the key, not with a 500.
func (c *Catalog) template(lang, sentence string) (*template.Template, error) {
	key := lang + "\x00" + sentence

	c.mu.RLock()
	cached, ok := c.parsed[key]
	c.mu.RUnlock()
	if ok {
		return cached, nil
	}

	parsed, err := template.New("sentence").Option("missingkey=error").Parse(sentence)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.parsed[key] = parsed
	c.mu.Unlock()
	return parsed, nil
}
