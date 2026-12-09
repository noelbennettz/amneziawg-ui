// Package i18n is the panel's wording: which of the six languages a request is
// answered in, and how one of those translated strings is filled in.
//
// The dictionary itself is the same JSON the Fyne frontend ships
// (web-ui/translation): a key is the English sentence, and its value is either
// the translation or, where the sentence counts something, the two forms. The
// two front ends therefore cannot drift apart in what they say, and a language
// added there is a language this package speaks without a line of code.
package i18n

import (
	"strconv"
	"strings"
)

// Languages are the tags the panel speaks, in the order the file names sort:
// the keys match web-ui/translation/*.json, except that Traditional Chinese is
// "zh-TW" for the same reason the file is - see the comment on
// TestTranslationsPickTheMatchingLanguage in web-ui.
var Languages = []string{"en", "ru", "fr", "es", "zh-Hans", "zh-TW"}

// Default is what a request that asks for nothing is answered in.
const Default = "en"

// BestTag picks the language for an Accept-Language header: the header is a
// list of tags with optional q-values, most wanted first, and the highest q the
// panel speaks wins. It returns "" when the panel speaks none of them, which
// lets a caller tell "nothing asked for" from "asked for English".
func BestTag(header string) string {
	best, bestQ := "", 0.0

	for entry := range strings.SplitSeq(header, ",") {
		tag, params, _ := strings.Cut(entry, ";")
		tag, params = strings.TrimSpace(tag), strings.TrimSpace(params)

		q := 1.0
		if value, ok := strings.CutPrefix(params, "q="); ok {
			// A malformed q is treated as "wanted least", which keeps it
			// from outranking an entry the browser actually asked for.
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				continue
			}
			q = parsed
		}
		if q <= 0 || q <= bestQ {
			continue
		}

		if tag := languageTag(tag); tag != "" {
			best, bestQ = tag, q
		}
	}

	return best
}

// languageTag turns a header tag into one of Languages: the language alone for
// the languages that have one written form, and zh-Hans or zh-TW for Chinese,
// whose script a browser states either outright or as a region.
func languageTag(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if tag == "" || tag == "*" {
		return ""
	}

	parts := strings.FieldsFunc(tag, func(r rune) bool { return r == '-' || r == '_' })
	if len(parts) == 0 {
		// A header entry like "-" has no language part at all. Indexing the
		// empty result used to panic inside the login page, which turned a
		// header a scanner can send into a 500 on /login.
		return ""
	}

	switch {
	case parts[0] == "zh":
		for _, part := range parts[1:] {
			switch part {
			case "hant", "tw", "hk", "mo":
				return "zh-TW"
			case "hans", "cn", "sg", "my":
				return "zh-Hans"
			}
		}
		// A bare "zh" is Simplified the way the CLDR defaults it.
		return "zh-Hans"
	case parts[0] == "en", parts[0] == "ru", parts[0] == "fr", parts[0] == "es":
		return parts[0]
	}

	return ""
}

// PluralForm picks the form a count uses. The dictionaries carry two: "one"
// and "other", the pair the Fyne side reads, so this only has to decide which
// of the two a number takes - and for French that is 0 and 1, the CLDR rule the
// front end follows. A language the panel adds with a third form would need
// this function changed, not a new key in the file.
func PluralForm(lang string, count float64) string {
	if count == 1 {
		return "one"
	}
	if lang == "fr" && count == 0 {
		return "one"
	}
	return "other"
}
