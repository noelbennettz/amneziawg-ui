// The Overview page: what the installation is at a glance - how many servers are
// up, how many clients there are, what needs attention, what it is dialled at -
// then the traffic. The lists themselves are their own pages; this one only
// answers "is anything wrong" and hands the operator the one number they came
// for.

import { t } from "./i18n.js";
import { el, icon, button } from "./dom.js";
import { pageHead } from "./page.js";
import { needsAttention } from "./columns.js";
import { createTrafficCard } from "./traffic.js";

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

	// An account whose role leaves out servers or traffic gets no empty
	// gauges or chart it could never fill: the page only draws what it may
	// read.
	const canServers = app.can("servers.view");
	const canTraffic = app.can("traffic.view");
	const traffic = canTraffic ? createTrafficCard() : null;

	// Only the refresh: a server is created from the Servers page, which is
	// where the rest of its life is run. The overview reads.
	const head = pageHead(
		"Overview",
		"Everything this panel runs, and what it is doing right now.",
		[
			button(t("Refresh"), { role: "ghost", iconName: "refresh", onClick: () => app.refresh() }),
		],
	);

	const view = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" },
		head,
		canServers ? stats : null,
		traffic ? traffic.el : null,
		!canServers && !canTraffic
			? el("div", { class: "empty" }, el("p", { text: t("This account has no server or traffic pages. The sidebar lists the pages its role includes.") }))
			: null,
	);

	return {
		el: view,
		title: t("Overview"),
		applyTraffic: traffic ? (snapshot) => traffic.apply(snapshot) : null,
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
