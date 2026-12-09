// The dictionary the server wrote into the page, and the one rule that turns a
// key into a sentence. Keys are the English source text - the same strings the
// Fyne frontend used - so a figure that reads "500.00 MB" in a card reads it in
// the editor too, and a language added to web-ui/translation is a language this
// renderer speaks without a change here.

const block = document.getElementById("dict");
const dict = block ? JSON.parse(block.textContent) : {};

const lang = document.documentElement.lang || "en";

// t is one sentence: the key looked up, a counted entry resolved to the form its
// number takes, and the {{.Field}} placeholders filled from data.
//
// A key the dictionary does not carry comes back as it stands - the English
// sentence - and a placeholder with no value leaves the key alone rather than
// putting "undefined" in front of an operator.
export function t(key, data) {
	let sentence = dict[key];

	if (sentence && typeof sentence === "object") {
		sentence = sentence[plural(data)] || sentence.other || key;
	}
	if (typeof sentence !== "string") {
		sentence = key;
	}
	if (!data || !sentence.includes("{{")) {
		return sentence;
	}

	let missing = false;
	const filled = sentence.replace(/\{\{\.(\w+)\}\}/g, (_, field) => {
		if (data[field] == null) {
			missing = true;
			return "";
		}
		return String(data[field]);
	});
	return missing ? key : filled;
}

// plural is the two forms the dictionaries carry, and the one language whose
// rule is not "1 is singular": French counts zero as a singular. It mirrors
// i18n.PluralForm on the Go side.
function plural(data) {
	const count = data ? Number(data.Count) : 0;
	if (count === 1 || (lang === "fr" && count === 0)) {
		return "one";
	}
	return "other";
}
