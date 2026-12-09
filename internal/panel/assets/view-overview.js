// The Overview page: what the installation is at a glance - how many servers are
// up, how many clients there are, what needs attention, what it is dialled at -
// then the traffic, then the servers themselves.

import { t } from "./i18n.js";
import { el, icon, button } from "./dom.js";
import { pageHead } from "./page.js";
import { createTable } from "./tables.js";
import { serverColumns, needsAttention } from "./columns.js";
import { createTrafficCard } from "./traffic.js";
import { openNewServer } from "./newserver.js";
import * as actions from "./actions.js";
import { navigate, href } from "./router.js";

export function renderOverview(app) {
	const clients = allClients(app);
	const attention = clients.filter(needsAttention).length;
	const running = app.servers.filter((server) => server.status === "running").length;

	const stats = el("div", { class: "stats" },
		stat(t("Servers"), `${running}/${app.servers.length}`, t("running"), "server"),
		stat(t("Clients"), String(clients.length), t("{{.Count}} online now", { Count: onlineNow(app) }), "users"),
		stat(t("Needs attention"), String(attention), attention ? t("expiring or out of traffic") : t("nothing to do"), "warning",
			attention ? "warn" : "ok"),
		stat(t("Public address"), publicAddress(app), t("what new configs dial"), "globe"),
	);

	const traffic = createTrafficCard();

	const table = createTable({
		columns: serverColumns(app),
		rows: app.servers,
		searchable: false,
		title: t("Servers"),
		empty: "No servers yet.",
		initialSort: "name",
		filter: (server) => server.name,
		onRowClick: (server) => navigate(href("server", server.id)),
		rowMenu: (server, anchor) => actions.serverMenu(app, server, anchor),
	});

	const head = pageHead(
		"Overview",
		"Everything this panel runs, and what it is doing right now.",
		[
			button(t("Refresh"), { role: "ghost", iconName: "refresh", onClick: () => app.refresh() }),
			button(t("New server"), { role: "filled", iconName: "add", onClick: () => openNewServer(app) }),
		],
	);

	const view = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" },
		head,
		stats,
		traffic.el,
		table.el,
	);

	return {
		el: view,
		title: t("Overview"),
		applyTraffic: (snapshot) => traffic.apply(snapshot),
		update: () => table.update(app.servers),
	};
}

// stat is one figure with the sentence that makes it mean something.
function stat(label, value, foot, glyph, tone = "") {
	return el("div", { class: "stat" },
		el("span", { class: "label" }, icon(glyph), t(label)),
		el("span", { class: `value ${tone}`.trim(), style: tone === "warn" ? "color:var(--warn)" : tone === "ok" ? "color:var(--ok)" : "" }, value),
		el("span", { class: "foot", text: foot }),
	);
}

// publicAddress is what a client is told to dial: the detected address, or the
// fact that there is none yet.
function publicAddress(app) {
	const address = app.status && app.status.public_ip;
	if (!address || address === "YOUR_SERVER_IP") return t("not detected");
	return address;
}

// allClients is every peer the panel holds, each with the server it belongs to:
// the Clients page and the counts are both read off this.
export function allClients(app) {
	const out = [];
	for (const server of app.servers) {
		for (const client of server.clients || []) {
			out.push(Object.assign({}, client, {
				server_id: client.server_id || server.id,
				server_name: client.server_name || server.name,
			}));
		}
	}
	return out;
}

// onlineNow is how many peers the last traffic poll saw a handshake from.
function onlineNow(app) {
	let online = 0;
	for (const perServer of Object.values((app.traffic && app.traffic.client_traffic) || {})) {
		for (const data of Object.values(perServer)) {
			if (data && data.online) online += 1;
		}
	}
	return online;
}
