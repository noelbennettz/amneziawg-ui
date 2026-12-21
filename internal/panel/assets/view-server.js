// One server's page: its facts, the actions that belong to the tunnel as a whole,
// and its clients. A server is a link, so this page can be sent to somebody - and
// the back button returns to the list it came from.

import { t } from "./i18n.js";
import { el, icon, button } from "./dom.js";
import { badge, createTable } from "./tables.js";
import { clientColumns, statusTone, endpoint, needsAttention } from "./columns.js";
import * as actions from "./actions.js";
import { href } from "./router.js";
import { copy } from "./fields.js";
import { emptyState } from "./page.js";

export function renderServer(app, id) {
	const server = app.servers.find((entry) => entry.id === id);

	if (!server) {
		return {
			title: t("Server"),
			el: el("div", { class: "empty" },
				el("h3", { text: t("That server is not there") }),
				el("p", { text: t("It may have been deleted, or the link may be from another installation.") }),
				el("a", { class: "btn", href: href("servers"), "data-route": "" }, t("Back to servers")),
			),
		};
	}

	const running = server.status === "running";
	const clients = server.clients || [];
	const attention = clients.filter(needsAttention).length;
	const canStartStop = app.can("servers.start_stop");
	const canAddClient = app.can("clients.create");
	const canShowConfig = app.can("server_config.view");
	const hasMenu = actions.hasServerActions(app, server, { compact: true });

	const head = el("div", { class: "page-head" },
		el("div", { class: "text" },
			el("div", { style: "display:flex;align-items:center;gap:var(--space-2);flex-wrap:wrap" },
				el("a", { class: "caption", href: href("servers"), "data-route": "" }, t("Servers")),
				el("span", { class: "dim", text: "/" }),
				el("h2", { text: server.name }),
				badge(t(server.status), statusTone(server.status)),
			),
			el("p", { class: "mono", text: `${server.interface} · ${server.subnet}${server.subnet_v6 ? ` · ${server.subnet_v6}` : ""} · MTU ${server.mtu}` }),
		),
		el("div", { class: "actions" },
			canStartStop ? button(t(running ? "Stop" : "Start"), {
				role: running ? "tonal" : "filled",
				iconName: running ? "stop" : "play",
				onClick: (event) => actions.toggleServer(app, server, event.currentTarget),
			}) : null,
			canAddClient ? button(t("Add client"), { role: "tonal", iconName: "add", onClick: () => actions.editClient(app, server, null) }) : null,
			canShowConfig ? button(t("Show config"), { role: "", iconName: "key", onClick: () => actions.showServerConfig(app, server) }) : null,
			hasMenu ? overflowButton(app, server) : null,
		),
	);

	const facts = el("div", { class: "card" },
		el("div", { class: "card-head" }, el("h3", { text: t("Facts") })),
		el("div", { class: "card-body", style: "display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:var(--space-4)" },
			fact(t("Interface"), server.interface, true),
			fact(t("Port"), String(server.port), true),
			fact(t("Endpoint"), endpoint(server), true),
			fact(t("Server address"), `${server.server_ip}${server.server_ipv6 ? ` · ${server.server_ipv6}` : ""}`, true),
			fact(t("DNS"), dnsValue(server)),
			fact(t("Clients"), String(clients.length)),
			fact(t("Auto-start"), server.auto_start ? t("yes") : t("no")),
			fact(t("Public key"), server.server_public_key, true, () => copy(server.server_public_key, app)),
		),
	);

	const table = createTable({
		columns: clientColumns(app, { showServer: false }),
		rows: clients,
		searchable: clients.length >= 5,
		searchPlaceholder: "Filter clients",
		empty: "No clients on this server yet.",
		initialSort: "name",
		filter: (client) => [client.name, client.client_ip, client.client_ipv6, client.status].join(" "),
		onRowClick: (client, row) => actions.clientMenu(app, server, client, row),
		rowMenu: (client, anchor) => actions.clientMenu(app, server, client, anchor),
		hasActions: (client) => actions.hasClientActions(app, client),
	});

	const listCard = el("div" , { style: "display:flex;flex-direction:column;gap:var(--space-3)" },
		el("div", { style: "display:flex;align-items:center;gap:var(--space-2)" },
			el("h3", { style: "font-size:var(--size-md);font-weight:600", text: t("Clients") }),
			attention > 0 ? badge(t("{{.Count}} need attention", { Count: attention }), "warn") : null,
			canAddClient ? el("div", { style: "margin-left:auto;display:flex;gap:var(--space-2)" },
				button(t("Add client"), { role: "tonal", iconName: "add", onClick: () => actions.editClient(app, server, null) }),
			) : null,
		),
		clients.length === 0
			? el("div", { class: "card" }, el("div", { class: "card-body" },
				emptyState({
					title: "No clients on this server",
					steps: ["Give the first one a name - the rest is generated."],
					action: canAddClient ? button(t("Add client"), { role: "filled", iconName: "add", onClick: () => actions.editClient(app, server, null) }) : null,
				}),
			))
			: table.el,
	);

	const view = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" }, head, facts, listCard);

	return {
		el: view,
		title: server.name,
		update: () => table.update(server.clients || []),
	};
}

// fact is one labelled value; a monospace value is one an operator copies.
function fact(label, value, mono = false, onCopy = null) {
	const line = el("div", { style: "display:flex;flex-direction:column;gap:2px;min-width:0" },
		el("span", { class: "caption", text: label }),
		el("span", { class: `${mono ? "mono" : ""}`.trim(), style: "word-break:break-all", text: value }),
	);
	if (onCopy) {
		line.style.cursor = "pointer";
		line.title = t("Copy");
		line.addEventListener("click", onCopy);
	}
	return line;
}

// dnsValue is the DNS fact: what a client config carries, which is the question
// the line answers. A server that answers DNS itself hands out its own tunnel
// addresses; the stored resolver list is only what the switch falls back to and
// is not what a client sees, so it is not printed while the switch is on.
function dnsValue(server) {
	const own = [server.server_ip, server.server_ipv6].filter(Boolean);
	if (server.dns_via_server && own.length > 0) {
		return `${t("this server")} · ${own.join(", ")}`;
	}
	return (server.dns || []).join(", ") || t("not set");
}

// overflowButton is the server's menu: the actions its head does not draw, which
// are the edit dialog and the delete confirmation.
function overflowButton(app, server) {
	const button = el("button", {
		class: "btn icon",
		type: "button",
		"aria-label": t("Actions"),
		"aria-haspopup": "menu",
	});
	button.append(icon("more"));
	button.addEventListener("click", (event) => actions.serverMenu(app, server, event.currentTarget, { compact: true }));
	return button;
}
