// The columns the three list views share: one server as a row, one client as a
// row, and the state a client is in written as a badge. Keeping them here is
// what makes the Clients page and a server's own client list say the same thing
// about the same peer.

import { el, icon } from "./dom.js";
import { t } from "./i18n.js";
import { bytes, uptime } from "./format.js";
import { badge } from "./tables.js";
import { href } from "./router.js";

// ATTENTION_WINDOW is how close an expiry has to be for a client to count as
// needing attention: a week, because a date nobody acts on until it passes is a
// peer that stops working on a Sunday.
const ATTENTION_WINDOW = 7 * 24 * 3600;

// needsAttention is what pins a client to the top and what the overview counts:
// it is off, it is about to be off, or it has nearly used up what it was given.
export function needsAttention(client) {
	if (client.status === "suspended") return true;
	if (client.suspend_at != null && secondsLeft(client) < ATTENTION_WINDOW) return true;
	if (client.traffic_limit > 0 && Number(client.traffic_used) >= 0.8 * Number(client.traffic_limit)) return true;
	return false;
}

// secondsLeft is how long a client has before its expiry passes: negative once
// the moment has gone, which the pass has simply not acted on yet.
function secondsLeft(client) {
	return Number(client.suspend_at) - Date.now() / 1000;
}

// statusTone maps a state word to a badge tone.
export function statusTone(status) {
	if (status === "running" || status === "active") return "ok";
	if (status === "suspended") return "bad";
	return "";
}

// serverColumns is one server as a row: what it is called, whether it is up,
// what its peers dial, and what has gone through it.
export function serverColumns(app) {
	return [
		{
			key: "name",
			label: "Server",
			sortValue: (server) => String(server.name).toLowerCase(),
			render: (server) => el("div", { class: "primary" },
				el("span", { class: "avatar" }, icon("server")),
				el("div", {},
					el("div", { class: "name" }, linkTo(server)),
					el("div", { class: "sub mono", text: `${server.interface} · ${server.subnet}` }),
				),
			),
		},
		{
			key: "status",
			label: "Status",
			sortValue: (server) => server.status,
			render: (server) => badge(t(server.status), statusTone(server.status)),
		},
		{
			key: "endpoint",
			label: "Endpoint",
			hide: true,
			render: (server) => el("span", { class: "mono" }, endpoint(server)),
		},
		{
			key: "clients",
			label: "Clients",
			num: true,
			sortValue: (server) => (server.clients || []).length,
			render: (server) => String((server.clients || []).length),
		},
		{
			key: "traffic",
			label: "Traffic",
			num: true,
			hide: true,
			render: (server) => {
				const traffic = app.traffic && app.traffic.server_traffic && app.traffic.server_traffic[server.id];
				if (!traffic) return el("span", { class: "dim", text: "—" });
				return el("span", { class: "mono", text: `↓ ${traffic.rx}  ↑ ${traffic.tx}` });
			},
		},
	];
}

// linkTo is the server's name, pointing at its own page.
function linkTo(server) {
	return el("a", { href: href("server", server.id), "data-route": "" }, server.name);
}

// endpoint is what clients dial, with the placeholder called what it is.
export function endpoint(server) {
	if (!server.endpoint) return "—";
	return server.endpoint === "YOUR_SERVER_IP" ? t("not detected") : `${server.endpoint}:${server.port}`;
}

// addresses is the client's own line: both stacks, the IPv6 half left out when
// the server predates it.
export function addresses(client) {
	return client.client_ipv6 ? `${client.client_ip} · ${client.client_ipv6}` : client.client_ip;
}

// clientColumns is one client as a row. Server is a column of its own so the
// Clients page can hold every peer in the installation in one list, which is
// what an operator wants when the question is "which client is that".
export function clientColumns(app, { showServer = true, showHandshake = true } = {}) {
	const columns = [
		{
			key: "name",
			label: "Client",
			sortValue: (client) => String(client.name).toLowerCase(),
			render: (client) => el("div", { class: "primary" },
				el("span", { class: "avatar", text: initial(client.name) }),
				el("div", {},
					el("div", { class: "name" }, client.name),
					el("div", { class: "sub mono", text: addresses(client) }),
				),
			),
		},
	];

	if (showServer) {
		columns.push({
			key: "server_name",
			label: "Server",
			hide: true,
			sortValue: (client) => String(client.server_name || "").toLowerCase(),
			render: (client) => el("a", {
				class: "mono",
				href: href("server", client.server_id),
				"data-route": "",
			}, client.server_name || client.server_id),
		});
	}

	columns.push(
		{
			key: "state",
			label: "State",
			sortValue: (client) => (needsAttention(client) ? 0 : 1) + client.status,
			render: (client) => stateChips(client),
		},
		{
			key: "traffic",
			label: "Traffic",
			num: true,
			hide: true,
			sortValue: (client) => Number(client.traffic_used) || 0,
			render: (client) => trafficCell(client),
		},
		{
			key: "expiry",
			label: "Expires",
			hide: true,
			sortValue: (client) => (client.suspend_at == null ? Number.MAX_SAFE_INTEGER : Number(client.suspend_at)),
			render: (client) => expiryCell(client),
		},
	);

	if (showHandshake) {
		columns.push({
			key: "handshake",
			label: "Last handshake",
			hide: true,
			num: true,
			render: (client) => handshakeCell(app, client),
		});
	}

	return columns;
}

function initial(name) {
	return String(name || "").trim().slice(0, 1) || "?";
}

// stateChips is the state line: whether it is on, why it is off, its custom
// signature packets, and how long it has left.
function stateChips(client) {
	const chips = el("span", { style: "display:inline-flex;gap:4px;flex-wrap:wrap" });

	if (client.status === "suspended") {
		// The reason is what the operator acts on: a client that ran out of
		// traffic is given a new allowance, one that expired a new date, and one
		// suspended by hand is simply switched back on.
		const reason = client.suspend_reason;
		if (reason === "quota") {
			chips.append(badge(t("out of traffic"), "bad"));
		} else if (reason === "expiry") {
			chips.append(badge(t("expired"), "bad"));
		} else {
			chips.append(badge(t("suspended"), "warn"));
		}
	} else {
		chips.append(badge(t("active"), "ok"));
	}

	if (client.apply_i_settings) {
		chips.append(badge("I1-5", "violet"));
	}

	return chips;
}

// trafficCell is the allowance as it stands: the two figures, and a bar that
// turns amber at four fifths and red at the limit.
function trafficCell(client) {
	if (!(client.traffic_limit > 0)) {
		return el("span", { class: "dim mono", text: bytes(client.traffic_used || 0) });
	}
	const ratio = Number(client.traffic_used) / Number(client.traffic_limit);
	const tone = ratio >= 1 ? "bad" : ratio >= 0.8 ? "warn" : "";
	return el("div", { style: "display:flex;flex-direction:column;align-items:flex-end;gap:2px;min-width:96px" },
		el("span", { class: "mono", text: `${bytes(client.traffic_used)} / ${bytes(client.traffic_limit)}` }),
		el("span", { class: `meter ${tone}` }, el("span", { style: `width:${Math.min(100, ratio * 100).toFixed(1)}%` })),
	);
}

// expiryCell is time left, not the moment it stops: "in 3d 4h" is what the
// operator has to weigh, and a date makes them do the subtraction.
function expiryCell(client) {
	if (client.suspend_at == null) {
		return el("span", { class: "dim", text: t("never") });
	}
	const left = secondsLeft(client);
	if (left <= 0) {
		return badge(t("expired"), "bad");
	}
	return el("span", {
		class: "mono",
		style: left < ATTENTION_WINDOW ? "color:var(--warn)" : "",
		text: t("in {{.When}}", { When: uptime(left) }),
	});
}

// handshakeCell is the live half of a client row: the light and when it was last
// heard from, out of the traffic poll.
function handshakeCell(app, client) {
	const traffic = app.traffic && app.traffic.client_traffic && app.traffic.client_traffic[client.server_id];
	const data = traffic && traffic[client.id];
	const online = Boolean(data && data.online);

	return el("span", { class: "mono", "data-client": client.id },
		el("span", {
			class: "badge-dot",
			style: `display:inline-block;width:6px;height:6px;border-radius:50%;margin-right:6px;background:${online ? "var(--ok)" : "var(--border-strong)"}`,
		}),
		data && data.last_handshake ? data.last_handshake : "—",
	);
}
