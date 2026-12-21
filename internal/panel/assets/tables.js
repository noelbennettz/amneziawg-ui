// The one data table the panel draws all of its lists with: a card with a
// toolbar over it, sortable column headings, a row that can be a link, and a
// body that can be redrawn on its own - which is what keeps the filter field
// from losing the cursor every time a poll lands.

import { el, icon } from "./dom.js";
import { t } from "./i18n.js";

// createTable draws a table and keeps the two pieces of state a list has: the
// filter text and the column it is sorted by. update replaces the rows without
// touching the toolbar, which is the only way the field keeps its focus.
export function createTable({
	columns,
	rows = [],
	title = "",
	searchable = true,
	searchPlaceholder = "Filter",
	empty = "Nothing yet.",
	emptyNode = null,
	rowMenu = null,
	hasActions = null,
	onRowClick = null,
	filter = (row) => true,
	sortable = true,
	initialSort = "",
}) {
	const state = { query: "", key: initialSort, dir: "asc" };
	let data = rows;

	const body = el("tbody");
	const table = el("table", { class: "data" }, el("thead"), body);
	const count = el("span", { class: "dim caption" });

	const search = searchable
		? el("input", { type: "search", placeholder: t(searchPlaceholder), "aria-label": t(searchPlaceholder) })
		: null;
	if (search) {
		search.addEventListener("input", () => {
			state.query = search.value.trim().toLowerCase();
			paint();
		});
	}

	const toolbar = el("div", { class: "toolbar" }, search, el("span", { class: "right" }, count));

	const card = el("div", { class: "card" });
	if (title) {
		card.append(el("div", { class: "card-head" }, el("h3", { text: title }), el("div", { class: "right" })));
	}
	card.append(toolbar, el("div", { class: "table-wrap" }, table));

	paintHead();
	paint();

	function paintHead() {
		const head = table.querySelector("thead");
		head.replaceChildren();
		const row = el("tr");
		for (const column of columns) {
			const canSort = sortable && column.sortValue;
			const th = el("th", {
				class: `${column.num ? "num" : ""} ${column.hide ? "col-hide" : ""} ${canSort ? "sortable" : ""}`.trim(),
			});
			th.append(el("span", { text: t(column.label) }));
			if (canSort) {
				if (state.key === column.key) {
					th.append(el("span", { class: "arrow", text: state.dir === "asc" ? "↑" : "↓" }));
				}
				th.addEventListener("click", () => {
					if (state.key === column.key) {
						state.dir = state.dir === "asc" ? "desc" : "asc";
					} else {
						state.key = column.key;
						state.dir = "asc";
					}
					paintHead();
					paint();
				});
			}
			row.append(th);
		}
		row.append(el("th", { class: "actions", "aria-label": t("Actions") }));
		head.append(row);
	}

	// paint redraws the body from data, filtered and sorted. It is called on its
	// own for a filter or a sort, and with new rows by update.
	function paint() {
		const visible = data.filter((row) => {
			if (!state.query) return true;
			return filter(row).toLowerCase().includes(state.query);
		});

		if (sortable && state.key) {
			const column = columns.find((entry) => entry.key === state.key);
			if (column && column.sortValue) {
				visible.sort((a, b) => {
					const left = column.sortValue(a);
					const right = column.sortValue(b);
					if (left === right) return 0;
					const order = left < right ? -1 : 1;
					return state.dir === "asc" ? order : -order;
				});
			}
		}

		body.replaceChildren();
		if (visible.length === 0) {
			body.append(el("tr", {}, el("td", { colspan: String(columns.length + 1) },
				emptyNode || el("p", { class: "muted", style: "padding:var(--space-5) 0;text-align:center", text: t(empty) }),
			)));
		}

		for (const row of visible) {
			const tr = el("tr");
			if (onRowClick) {
				tr.className = "clickable";
				tr.addEventListener("click", (event) => {
					if (event.target.closest("button, a, input, select")) return;
					// The row goes with the record: a menu opened from a tap has to
					// anchor on the row it came from, not on the page.
					onRowClick(row, tr);
				});
			}
			for (const column of columns) {
				const td = el("td", { class: `${column.num ? "num" : ""} ${column.hide ? "col-hide" : ""}`.trim() });
				const value = column.render ? column.render(row) : row[column.key];
				if (value instanceof Node) {
					td.append(value);
				} else {
					td.textContent = value == null ? "—" : String(value);
				}
				tr.append(td);
			}
			tr.append(el("td", { class: "actions" }, columnActions(row)));
			body.append(tr);
		}

		count.textContent = t("{{.Shown}} of {{.Total}}", { Shown: visible.length, Total: data.length });
	}

	// columnActions is the overflow button the last column holds: one row's
	// actions, opened where the operator clicked. A row the account may not
	// act on - a viewer's every row, the built-in administrator - gets none.
	function columnActions(row) {
		if (!rowMenu || (hasActions && !hasActions(row))) return null;
		const button = el("button", {
			class: "btn icon ghost sm",
			type: "button",
			"aria-label": t("Actions"),
			"aria-haspopup": "menu",
		});
		button.append(icon("more"));
		button.addEventListener("click", (event) => rowMenu(row, event.currentTarget));
		return button;
	}

	return {
		el: card,
		update(next) {
			data = next;
			paint();
		},
		search,
	};
}

// badge is one state word, in the tone the state deserves.
export function badge(text, tone = "") {
	return el("span", { class: `badge ${tone}`.trim() }, text);
}
