// The Servers page: every tunnel the panel holds, in one table, with the actions
// that belong to a tunnel on each row.

import { t } from "./i18n.js";
import { el, button } from "./dom.js";
import { pageHead, emptyState } from "./page.js";
import { createTable } from "./tables.js";
import { serverColumns } from "./columns.js";
import { openNewServer } from "./newserver.js";
import * as actions from "./actions.js";
import { navigate, href } from "./router.js";

export function renderServers(app) {
	const table = createTable({
		columns: serverColumns(app),
		rows: app.servers,
		searchable: app.servers.length >= 4,
		searchPlaceholder: "Filter servers",
		empty: "No servers yet.",
		initialSort: "name",
		filter: (server) => [server.name, server.interface, server.subnet, server.endpoint, server.status].join(" "),
		onRowClick: (server) => navigate(href("server", server.id)),
		rowMenu: (server, anchor) => actions.serverMenu(app, server, anchor),
	});

	const head = pageHead(
		"Servers",
		"Each server is one tunnel: an interface, a key pair, and the clients that dial it.",
		[
			button(t("Refresh"), { role: "ghost", iconName: "refresh", onClick: () => app.refresh() }),
			button(t("New server"), { role: "filled", iconName: "add", onClick: () => openNewServer(app) }),
		],
	);

	const view = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" }, head);
	if (app.servers.length === 0) {
		view.append(emptyState({
			title: "No servers yet",
			steps: [
				"Create a server: a name and a port are enough, everything else is generated.",
				"Add a client on it, and open the QR code or the .conf it gives you.",
				"Start the server, then hand the config to the device that dials it.",
			],
			action: button(t("Create your first server"), {
				role: "filled",
				iconName: "add",
				onClick: () => openNewServer(app),
			}),
		}));
	} else {
		view.append(table.el);
	}

	return { el: view, title: t("Servers"), update: () => table.update(app.servers) };
}
