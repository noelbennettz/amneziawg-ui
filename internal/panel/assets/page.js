// The two pieces every view starts with: the head above its content, and the
// block a list shows when it has nothing to show.

import { el } from "./dom.js";
import { t } from "./i18n.js";

// pageHead is the view's name, a sentence about what it holds, and the actions
// that belong to the view as a whole.
export function pageHead(title, description, actions = []) {
	return el("div", { class: "page-head" },
		el("div", { class: "text" },
			el("h2", { text: t(title) }),
			description ? el("p", { text: t(description) }) : null,
		),
		actions.length ? el("div", { class: "actions" }, ...actions) : null,
	);
}

// emptyState is the answer a page gives when there is nothing on it yet: what
// this page is for, and the one action that puts something on it.
export function emptyState({ title, steps = [], action }) {
	return el("div", { class: "empty" },
		el("h3", { text: t(title) }),
		steps.length ? el("ol", {}, ...steps.map((step) => el("li", { text: t(step) }))) : null,
		action || null,
	);
}

// section is a card with a heading and a body, which is what the settings pages
// are made of.
export function section(title, body, { actions = [] } = {}) {
	return el("section", { class: "card" },
		el("div", { class: "card-head" },
			el("h3", { text: t(title) }),
			actions.length ? el("div", { class: "right" }, ...actions) : null,
		),
		el("div", { class: "card-body" }, body),
	);
}
