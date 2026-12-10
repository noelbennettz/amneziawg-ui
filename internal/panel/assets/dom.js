// The handful of pieces every view needs: an element builder, the icon set, the
// snackbar, a dialog and a menu. They are plain DOM, which is the whole point of
// this front end - text is selectable, controls are what a browser and a screen
// reader already know, and the browser's own find works.

import { t } from "./i18n.js";

// el builds one element. class and text are set as such, on* become listeners,
// anything else is an attribute, and children are appended in order.
export function el(tag, props, ...children) {
	const node = document.createElement(tag);
	for (const [key, value] of Object.entries(props || {})) {
		if (value == null || value === false) continue;
		if (key === "class") node.className = value;
		else if (key === "text") node.textContent = value;
		else if (key === "dataset") Object.assign(node.dataset, value);
		else if (key.startsWith("on") && typeof value === "function") {
			node.addEventListener(key.slice(2).toLowerCase(), value);
		} else if (key === "value") node.value = value;
		else if (key === "checked" || key === "disabled" || key === "selected") node[key] = Boolean(value);
		else node.setAttribute(key, value === true ? "" : value);
	}
	for (const child of children.flat(Infinity)) {
		if (child == null || child === false || child === "") continue;
		node.append(child instanceof Node ? child : document.createTextNode(String(child)));
	}
	return node;
}

// ICONS is the drawn set. M3's own glyphs, in the 24-point box Material draws
// them in, so a button keeps the size it would have had in the canvas.
const ICONS = {
	server: "M4 5h16a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1zm0 9h16a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-4a1 1 0 0 1 1-1zM6 8h2V7H6v1zm0 9h2v-1H6v1z",
	download: "M12 3l4 4h-3v7h-2V7H8l4-4zM5 18h14v2H5v-2z",
	upload: "M12 21l-4-4h3v-7h2v7h3l-4 4zM5 4h14v2H5V4z",
	play: "M8 5l11 7-11 7V5z",
	stop: "M6 6h12v12H6z",
	add: "M11 5h2v6h6v2h-6v6h-2v-6H5v-2h6V5z",
	more: "M12 8a2 2 0 1 0 0-4 2 2 0 0 0 0 4zm0 6a2 2 0 1 0 0-4 2 2 0 0 0 0 4zm0 6a2 2 0 1 0 0-4 2 2 0 0 0 0 4z",
	close: "M18.3 5.7L12 12l6.3 6.3-1.4 1.4L10.6 13 4.3 19.3 2.9 17.9 9.2 12 2.9 5.7 4.3 4.3 10.6 10.6l6.3-6.3z",
	copy: "M16 1H4a2 2 0 0 0-2 2v14h2V3h12V1zm3 4H8a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h11a2 2 0 0 0 2-2V7a2 2 0 0 0-2-2zm0 16H8V7h11v14z",
	qr: "M3 3h8v8H3V3zm2 2v4h4V5H5zm8-2h8v8h-8V3zm2 2v4h4V5h-4zM3 13h8v8H3v-8zm2 2v4h4v-4H5zm8 0h2v-2h-2v2zm4-2h2v2h-2v-2zm-4 6h2v-2h-2v2zm4 0h2v-2h-2v2zm0-4h2v2h-2v-2z",
	edit: "M3 17.25V21h3.75L17.8 9.94l-3.75-3.75L3 17.25zM20.7 7.04a1 1 0 0 0 0-1.41l-2.34-2.34a1 1 0 0 0-1.41 0l-1.83 1.83 3.75 3.75 1.83-1.83z",
	delete: "M6 19a2 2 0 0 0 2 2h8a2 2 0 0 0 2-2V7H6v12zM19 4h-3.5l-1-1h-5l-1 1H5v2h14V4z",
	refresh: "M17.65 6.35A8 8 0 1 0 20 12h-2a6 6 0 1 1-1.76-4.24L13 11h7V4l-2.35 2.35z",
	archive: "M20 3H4v3h16V3zM4 8v12a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1V8H4zm5 3h6v2H9v-2z",
	health: "M3 11h4l2-5 4 12 2-7h6v2h-4.5l-3 10-4-12-1 4H3v-2z",
	bell: "M12 22a2 2 0 0 0 2-2h-4a2 2 0 0 0 2 2zm6-6V11a6 6 0 0 0-4.5-5.8V5a1.5 1.5 0 0 0-3 0v.2A6 6 0 0 0 6 11v5l-2 2v1h16v-1l-2-2z",
	"chevron-up": "M12 8l6 6-1.4 1.4L12 10.8 7.4 15.4 6 14l6-6z",
	"chevron-down": "M12 16l-6-6 1.4-1.4L12 13.2l4.6-4.6L18 10l-6 6z",
	info: "M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20zm1 15h-2v-6h2v6zm0-8h-2V7h2v2z",
	users: "M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zm7 0a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM2 20c0-3.3 3.1-6 7-6s7 2.7 7 6H2zm15.5 0c-.2-2-1.2-3.7-2.7-4.8.9-.2 1.8-.2 2.7 0 3.4.6 6 2.6 6 4.8h-6z",
	gauge: "M12 4a8 8 0 0 1 8 8h-2a6 6 0 1 0-6 6v2a8 8 0 0 1 0-16zm-1 7.3l3.2-3.2 1.4 1.4-3.2 3.2a1.6 1.6 0 1 1-1.4-1.4z",
	activity: "M3 13h3l2-6 4 12 2.5-8H21v2h-4.6l-3 9.5L9.5 11 8 17H3v-4z",
	shield: "M12 2l8 3v6c0 5-3.4 9.4-8 11-4.6-1.6-8-6-8-11V5l8-3zm0 2.2L6 6.4V11c0 3.8 2.5 7.3 6 8.7 3.5-1.4 6-4.9 6-8.7V6.4l-6-2.2z",
	key: "M12.6 10.4a5 5 0 1 0-1.4 1.4L13 13.6l2-2 1.5 1.5 1.5-1.5-1.5-1.5 2-2L17 6.6l-4.4 3.8zM7 11a3 3 0 1 1 0-6 3 3 0 0 1 0 6z",
	globe: "M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20zm6.9 6h-2.6a13 13 0 0 0-1.2-3.2A8 8 0 0 1 18.9 8zM12 4c.8 1 1.5 2.4 1.9 4h-3.8c.4-1.6 1.1-3 1.9-4zM4.3 14a8 8 0 0 1 0-4h2.9a19 19 0 0 0 0 4H4.3zm.8 2h2.6c.3 1.2.7 2.3 1.2 3.2A8 8 0 0 1 5.1 16zm2.6-8H5.1a8 8 0 0 1 3.8-3.2A13 13 0 0 0 7.7 8zM12 20c-.8-1-1.5-2.4-1.9-4h3.8c-.4 1.6-1.1 3-1.9 4zm2.3-6H9.7a17 17 0 0 1 0-4h4.6a17 17 0 0 1 0 4zm.5 5.2c.5-.9.9-2 1.2-3.2h2.6a8 8 0 0 1-3.8 3.2zM16.9 14a19 19 0 0 0 0-4h2.9a8 8 0 0 1 0 4h-2.9z",

	warning: "M1 21h22L12 2 1 21zm12-3h-2v-2h2v2zm0-4h-2v-4h2v4z",
	check: "M9 16.2L4.8 12l-1.4 1.4L9 19 21 7l-1.4-1.4L9 16.2z",
	logout: "M17 8l-1.41 1.41L17.17 11H9v2h8.17l-1.58 1.58L17 16l4-4-4-4zM5 5h7V3H5c-1.11 0-2 .9-2 2v14c0 1.1.89 2 2 2h7v-2H5V5z",
	settings: "M19.14 12.94a7.14 7.14 0 0 0 0-1.88l2.03-1.58a.5.5 0 0 0 .12-.64l-1.92-3.32a.5.5 0 0 0-.6-.22l-2.39.96a7.03 7.03 0 0 0-1.62-.94l-.36-2.54a.5.5 0 0 0-.5-.42h-3.84a.5.5 0 0 0-.5.42l-.36 2.54c-.58.24-1.12.55-1.62.94l-2.39-.96a.5.5 0 0 0-.6.22L2.71 8.84a.5.5 0 0 0 .12.64l2.03 1.58a7.14 7.14 0 0 0 0 1.88l-2.03 1.58a.5.5 0 0 0-.12.64l1.92 3.32c.13.22.39.31.6.22l2.39-.96c.5.39 1.04.7 1.62.94l.36 2.54c.04.24.25.42.5.42h3.84c.25 0 .46-.18.5-.42l.36-2.54a7.03 7.03 0 0 0 1.62-.94l2.39.96c.21.09.47 0 .6-.22l1.92-3.32a.5.5 0 0 0-.12-.64zM12 15.6A3.6 3.6 0 1 1 12 8.4a3.6 3.6 0 0 1 0 7.2z",
};

// icon draws one glyph. It is built here rather than fetched: a panel on a host
// with no route to the internet draws its own icons.
export function icon(name) {
	const span = el("span", { class: "glyph", "aria-hidden": "true" });
	span.innerHTML = `<svg viewBox="0 0 24 24" focusable="false">${`<path d="${ICONS[name] || ICONS.info}"/>`}</svg>`;
	return span.firstElementChild;
}

// button is the one control shape the page uses: a role, an icon, a label.
export function button(label, { role = "", iconName = "", onClick, type = "button", disabled = false, title = "" } = {}) {
	const node = el("button", { class: `btn ${role}`.trim(), type, disabled, title });
	if (iconName) node.append(icon(iconName));
	if (label) node.append(el("span", { text: label }));
	if (onClick) node.addEventListener("click", onClick);
	return node;
}

// iconButton is the round one: an icon with an accessible name.
function iconButton(name, label, onClick, { title = "" } = {}) {
	const node = el("button", { class: "btn icon", type: "button", "aria-label": label, title: title || label });
	node.append(icon(name));
	if (onClick) node.addEventListener("click", onClick);
	return node;
}

// snack says one thing at the bottom of the page and takes it back: the answer
// to an action whose result is a sentence and not a change to something on
// screen. An error stays twice as long, because it is the one worth reading.
let snackTimer = 0;
export function snack(text, { bad = false } = {}) {
	const bar = document.getElementById("snackbar");
	if (!bar) return;
	bar.textContent = text;
	bar.className = bad ? "snackbar show bad" : "snackbar show";
	clearTimeout(snackTimer);
	snackTimer = setTimeout(() => {
		bar.className = "snackbar";
	}, bad ? 8000 : 4000);
}

// ── Dialogs ─────────────────────────────────────────────────────────────────

// open is the stack of dialogs on screen. Escape closes the top one, and the
// element that had focus keeps its place when all of them are gone.
const open = [];

// dialog puts a modal on the page: a title, a body, an action row, and the
// three ways out every dialog has - the close button, Escape, and a click on
// the scrim.
export function dialog({ title, body, actions, wide = false, onClose }) {
	const previous = document.activeElement;
	const closeButton = iconButton("close", t("Close"), () => close());

	const box = el("div", {
		class: wide ? "dialog wide" : "dialog",
		role: "dialog",
		"aria-modal": "true",
		"aria-labelledby": "dialog-title",
		tabindex: "-1",
	},
		el("div", { class: "dialog-head" }, el("h3", { id: "dialog-title", text: title }), closeButton),
		el("div", { class: "dialog-body" }, body),
		actions ? el("div", { class: "dialog-foot" }, actions) : null,
	);

	const scrim = el("div", { class: "backdrop" }, box);
	scrim.addEventListener("click", (event) => {
		if (event.target === scrim) close();
	});

	function onKey(event) {
		if (event.key === "Escape") {
			event.stopPropagation();
			close();
		}
		if (event.key === "Tab") {
			trapFocus(box, event);
		}
	}

	let closed = false;
	function close() {
		if (closed) return;
		closed = true;
		document.removeEventListener("keydown", onKey, true);
		scrim.remove();
		open.pop();
		if (previous && previous.focus) {
			previous.focus();
		}
		if (onClose) onClose();
	}

	document.addEventListener("keydown", onKey, true);
	document.getElementById("dialogs").append(scrim);
	open.push(close);

	// The first thing a dialog offers is what it was opened for; a dialog of
	// prose and buttons takes the focus itself rather than the first button.
	const focusable = box.querySelector("input, select, textarea, button.btn:not([aria-label])");
	(focusable || box).focus();

	return { box, close };
}

// trapFocus keeps Tab inside the top dialog: an open modal that lets the focus
// wander to the page behind it is a modal with a hole in it.
function trapFocus(box, event) {
	const items = [...box.querySelectorAll('a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])')]
		.filter((node) => !node.disabled && node.offsetParent !== null);
	if (items.length === 0) {
		event.preventDefault();
		return;
	}
	const first = items[0];
	const last = items[items.length - 1];
	if (event.shiftKey && document.activeElement === first) {
		event.preventDefault();
		last.focus();
	} else if (!event.shiftKey && document.activeElement === last) {
		event.preventDefault();
		first.focus();
	}
}

// confirm asks before something irreversible happens. It answers a promise, so
// a caller reads like the sentence it asks.
export function confirm(title, message, { ok = t("OK"), danger = true } = {}) {
	return new Promise((resolve) => {
		let answered = false;
		const answer = (value) => {
			if (answered) return;
			answered = true;
			handle.close();
			resolve(value);
		};

		const handle = dialog({
			title,
			body: el("p", { class: "muted", text: message }),
			actions: [
				button(t("Cancel"), { role: "tonal", onClick: () => answer(false) }),
				button(ok, { role: danger ? "filled danger" : "filled", onClick: () => answer(true) }),
			],
			onClose: () => {
				if (!answered) {
					answered = true;
					resolve(false);
				}
			},
		});
	});
}

// ── Menus ───────────────────────────────────────────────────────────────────

let menuCloser = null;

// menu opens the overflow list of one row or card: a set of actions, anchored
// under the button that opened it, closed by a click anywhere else or by
// Escape. One menu is open at a time, which is what the platform does.
export function menu(anchor, items) {
	if (menuCloser) {
		menuCloser();
		return;
	}

	const box = el("div", { class: "menu", role: "menu" });
	for (const item of items) {
		if (!item) continue;
		if (item.separator) {
			box.append(el("hr"));
			continue;
		}
		const entry = el("button", {
			type: "button",
			role: "menuitem",
			class: item.danger ? "danger" : "",
		});
		if (item.iconName) entry.append(icon(item.iconName));
		entry.append(el("span", { text: item.label }));
		entry.addEventListener("click", () => {
			close();
			item.do();
		});
		box.append(entry);
	}

	function onPointer(event) {
		if (!box.contains(event.target) && !anchor.contains(event.target)) close();
	}
	function onKey(event) {
		if (event.key === "Escape") {
			event.stopPropagation();
			close();
		}
	}
	function close() {
		box.remove();
		anchor.setAttribute("aria-expanded", "false");
		document.removeEventListener("pointerdown", onPointer, true);
		document.removeEventListener("keydown", onKey, true);
		menuCloser = null;
	}

	document.body.append(box);
	place(box, anchor);
	anchor.setAttribute("aria-expanded", "true");
	document.addEventListener("pointerdown", onPointer, true);
	document.addEventListener("keydown", onKey, true);
	menuCloser = close;

	const first = box.querySelector("button");
	if (first) first.focus();
	return { close };
}

// place puts a menu where it was opened: under the anchor and right-aligned to
// it, inside the viewport. The menu is fixed, so these are the anchor's viewport
// numbers and no scroll offset enters them - adding one put the list a screen
// below the row on a phone, where the page is always scrolled. A list that does
// not fit under the anchor opens above it instead.
function place(box, anchor) {
	const margin = 8;
	const gap = 6;
	const view = { width: window.innerWidth, height: window.innerHeight };
	const rect = anchor && anchor !== document.body && anchor.getBoundingClientRect
		? anchor.getBoundingClientRect()
		: null;

	// A row tap names the row, not a button: it already has a box. Anything with
	// no box at all (the body, a detached node) puts the list in the middle,
	// which is still a list the operator can reach.
	if (!rect || (rect.width === 0 && rect.height === 0)) {
		box.style.left = `${Math.max(margin, (view.width - box.offsetWidth) / 2)}px`;
		box.style.top = `${Math.max(margin, (view.height - box.offsetHeight) / 2)}px`;
		return;
	}

	const width = box.offsetWidth;
	const height = box.offsetHeight;
	box.style.left = `${Math.max(margin, Math.min(rect.right - width, view.width - width - margin))}px`;

	let top = rect.bottom + gap;
	if (height && top + height > view.height - margin) {
		top = Math.max(margin, rect.top - gap - height);
	}
	box.style.top = `${top}px`;
}
