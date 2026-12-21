// The Clients page: every peer in the installation in one table, with the server
// it belongs to as a column. This is the view an operator opens when the question
// is "which client is that", and it is the reason the peers are not only visible
// inside their server's card.

import { t } from "./i18n.js";
import { el, button } from "./dom.js";
import { pageHead, emptyState } from "./page.js";
import { createTable } from "./tables.js";
import { clientColumns, needsAttention } from "./columns.js";
import * as actions from "./actions.js";
import { navigate, href } from "./router.js";

export function renderClients(app) {
	const clients = allClients(app);
	const table = createTable({
		columns: clientColumns(app),
		rows: clients,
		searchable: true,
		searchPlaceholder: "Filter clients",
		empty: "No clients yet.",
		initialSort: "state",
		filter: (client) => [client.name, client.client_ip, client.client_ipv6, client.status, client.server_name].join(" "),
		onRowClick: (client) => navigate(href("server", client.server_id)),
		rowMenu: (client, anchor) => {
			const server = app.servers.find((entry) => entry.id === client.server_id);
			if (server) actions.clientMenu(app, server, client, anchor);
		},
		hasActions: (client) => actions.hasClientActions(app, client),
	});

	const head = pageHead(
		"Clients",
		"Every peer the panel hands a config to, across every server.",
		[
			button(t("Refresh"), { role: "ghost", iconName: "refresh", onClick: () => app.refresh() }),
			app.can("client_config.view") ? button(t("Downloads"), { role: "tonal", iconName: "download", onClick: () => app.go("/panel/downloads") }) : null,
		].filter(Boolean),
	);

	const view = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" }, head);
	if (clients.length === 0) {
		view.append(emptyState({
			title: "No clients yet",
			steps: [
				"Create a server, or open one you already have.",
				"Add a client on it - its name is the only thing that has to be decided.",
				"Hand out the QR code, the .conf or the vpn:// link the panel gives you.",
			],
			action: app.can("servers.view") ? button(t("Go to servers"), {
				role: "filled",
				iconName: "server",
				onClick: () => app.go("/panel/servers"),
			}) : null,
		}));
	} else {
		const attention = clients.filter(needsAttention).length;
		if (attention > 0) {
			view.append(el("div", { class: "notice", text: t("{{.Count}} need attention: off, about to expire, or nearly out of traffic.", { Count: attention }) }));
		}
		view.append(table.el);
	}

	return { el: view, title: t("Clients"), update: () => table.update(allClients(app)) };
}

// allClients is every peer the panel holds, each with its server: the server's own
// list does not repeat the server's name, this page needs it.
function allClients(app) {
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
