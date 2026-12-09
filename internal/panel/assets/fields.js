// The two controls a form is made of, and the clipboard. A field carries its
// label, its value and the line that explains it, because every form in this
// panel has one of each per setting and the explanations are the part an
// operator actually needs.

import { el } from "./dom.js";
import { t } from "./i18n.js";

// fieldInput is one labelled text field. wrap() places it in the form's grid,
// with "wide" for a field that takes the whole row.
//
// name, when a form gives one, becomes the input's id and the wrapper's
// data-field: a field a test or a script has to reach needs a handle that does
// not change with the language the page happens to be drawn in.
export function fieldInput(label, value, hint, { type = "text", disabled = false, placeholder = "", name = "" } = {}) {
	const input = el("input", { type, value, disabled, placeholder });
	if (name) input.id = `field-${name}`;
	const hintNode = hint ? el("div", { class: "hint", text: hint }) : null;

	return {
		input,
		wrap(extra = "") {
			const wrapper = el("div", { class: `field ${extra}`.trim() }, el("label", { text: label }), input, hintNode);
			if (name) wrapper.dataset.field = name;
			return wrapper;
		},
		// problem replaces the hint with a rejection, and puts it back.
		problem(text) {
			if (!hintNode) return;
			hintNode.textContent = text;
			hintNode.className = "hint error";
		},
		clear() {
			if (!hintNode) return;
			hintNode.textContent = hint || "";
			hintNode.className = "hint";
		},
	};
}

// fieldSwitch is one switch with its label and, where it has one, the sentence
// that says what turning it on changes.
export function fieldSwitch(label, checked, hint) {
	const input = el("input", { type: "checkbox", checked });
	return {
		input,
		el: el("div", { class: "field" },
			el("label", { class: "switch" }, input, el("span", { text: label })),
			hint ? el("div", { class: "hint", text: hint }) : null,
		),
	};
}

// copy puts a config on the clipboard. The browser refuses on a page served over
// plain HTTP from anywhere but localhost, so the fallback is the one that always
// works: a selection the reader can copy by hand, and a sentence saying so.
export async function copy(text, app) {
	try {
		if (navigator.clipboard && window.isSecureContext) {
			await navigator.clipboard.writeText(text);
		} else {
			fallbackCopy(text);
		}
		app.notify(t("Copied to clipboard"));
	} catch {
		app.notify(t("Could not copy - select the text and press Ctrl+C"), true);
	}
}

// fallbackCopy is the pre-clipboard-API route: a textarea the document selects
// and the browser copies.
function fallbackCopy(text) {
	const area = el("textarea", { style: "position:fixed;top:-1000px;opacity:0" });
	area.value = text;
	document.body.append(area);
	area.select();
	try {
		document.execCommand("copy");
	} finally {
		area.remove();
	}
}
