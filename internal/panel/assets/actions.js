// What the page does to a server or a client: the calls behind a card's controls
// and the dialogs a row opens. Every one of them is the REST route the canvas
// page called, in the same order: act, say what happened, reload the list.

import { api, blob, download } from "./api.js";
import { el, button, dialog, confirm, menu } from "./dom.js";
import { t } from "./i18n.js";
import { bytes, parseSize } from "./format.js";
import { fieldInput, fieldSwitch, copy } from "./fields.js";

// SUSPEND_LAYOUT is the format an expiry is typed and shown in: the reader's own
// clock, minute precision, no zone - the same shape the canvas dialog used, so a
// value copied out of one page still fits the other.
const SUSPEND_LAYOUT = "2006-01-02 15:04";

// ── Servers ─────────────────────────────────────────────────────────────────

// toggleServer brings a server up or takes it down. It is several awg commands,
// so the control goes out of reach until the answer is back: a second tap while
// the first is running only queues a second run.
export async function toggleServer(app, server, control) {
	if (!app.can("servers.start_stop")) return;
	const start = server.status !== "running";
	if (control) control.disabled = true;
	try {
		await api(`/api/servers/${server.id}/${start ? "start" : "stop"}`, { method: "POST" });
		app.notify(t(`Server "{{.Name}}" ${start ? "started" : "stopped"}`, { Name: server.name }));
	} catch (err) {
		app.fail(err);
		if (control) control.disabled = false;
	}
	await app.reload();
}

// showServerConfig is the server's own .conf, as it sits on the volume.
export async function showServerConfig(app, server) {
	if (!app.can("server_config.view")) return;
	try {
		const config = await api(`/api/servers/${server.id}/config`);
		dialog({
			title: t("Raw configuration: {{.Name}}", { Name: config.server_name || server.name }),
			wide: true,
			body: el("pre", { text: config.config_content }),
			actions: [
				button(t("Copy"), { role: "tonal", iconName: "copy", onClick: () => copy(config.config_content, app) }),
				button(t("Download config"), {
					role: "tonal",
					iconName: "download",
					onClick: () => download(`/api/servers/${server.id}/config/download`, { filename: `${server.name}.conf` })
						.catch((err) => app.fail(err)),
				}),
			],
		});
	} catch (err) {
		app.fail(err);
	}
}

// editServer changes the settings that can change without recreating the server.
// The subnet, the port and the keys are not offered: changing any of them
// invalidates every config already handed out, which is what delete and create
// are for.
function editServer(app, server) {
	if (!app.can("servers.update")) return;
	const endpoint = fieldInput(t("Endpoint"), server.endpoint || "", t("host or address clients connect to; empty follows the detected public IP"), { name: "endpoint" });
	const dns = fieldInput(t("DNS servers"), (server.dns || []).join(", "), t("comma-separated resolver addresses written into new client configs"), { name: "dns" });
	const dnsSwitch = fieldSwitch(t("Use this server as the clients' DNS resolver"), Boolean(server.dns_via_server),
		t("Clients get this server's tunnel address as DNS; the server forwards their queries to its own system resolver."));
	const autoStart = fieldSwitch(t("Start this server with the container"), Boolean(server.auto_start));

	// The list is editable only while it is what clients receive. It stays in
	// the request either way, so switching the resolver back off restores it.
	const syncDNS = () => {
		dns.input.disabled = dnsSwitch.input.checked;
	};
	dnsSwitch.input.addEventListener("change", syncDNS);
	syncDNS();

	const running = server.status === "running";
	const mtu = fieldInput(t("MTU (recommended 1280)"), String(server.mtu || 1280),
		running ? t("stop the server before changing this: the interface is re-created with it") : "");
	if (running) {
		mtu.input.disabled = true;
	}

	const handle = dialog({
		title: t("Edit server {{.Name}}", { Name: server.name }),
		wide: true,
		body: el("div", { class: "grid" },
			endpoint.wrap("wide"),
			dns.wrap("wide"),
			mtu.wrap(),
			el("div", { class: "field" }, dnsSwitch),
			el("div", { class: "field" }, autoStart),
		),
		actions: [
			button(t("Cancel"), { role: "tonal", onClick: () => handle.close() }),
			button(t("Save"), {
				role: "filled",
				onClick: async () => {
					const body = {
						endpoint: endpoint.input.value.trim(),
						dns_via_server: dnsSwitch.input.checked,
						auto_start: autoStart.input.checked,
					};
					// The custom list is only sent while it is what clients
					// receive: with the switch on the field shows the server's
					// tunnel address, and writing that back would replace the
					// operator's list with it.
					if (!dnsSwitch.input.checked) {
						body.dns = dns.input.value.split(",").map((part) => part.trim()).filter(Boolean);
					}
					if (!running) {
						body.mtu = Number(mtu.input.value || 0);
					}
					try {
						await api(`/api/servers/${server.id}`, { method: "PUT", body });
						handle.close();
						app.notify(t(`Server "{{.Name}}" updated`, { Name: server.name }));
						await app.reload();
					} catch (err) {
						app.fail(err);
					}
				},
			}),
		],
	});
}

// deleteServer takes the server and every peer it holds.
async function deleteServer(app, server) {
	if (!app.can("servers.delete")) return;
	const yes = await confirm(t("Delete server"), t(`Delete "{{.Name}}" and all of its clients?`, { Name: server.name }), {
		ok: t("Delete…"),
	});
	if (!yes) return;
	try {
		await api(`/api/servers/${server.id}`, { method: "DELETE" });
		app.notify(t(`Server "{{.Name}}" deleted`, { Name: server.name }));
		await app.reload();
	} catch (err) {
		app.fail(err);
	}
}

// ── Clients ─────────────────────────────────────────────────────────────────

// clientMenuItems is the per-peer overflow list, filtered to what the account
// may do. A peer that came in with an imported server has no private key here,
// so the two entries that would hand its config out are left out rather than
// offered and refused: the device already has that config, and there is
// nothing to show.
function clientMenuItems(app, server, client) {
	const items = [];
	if (!client.imported && app.can("client_config.view")) {
		items.push({ label: t("QR / config"), iconName: "qr", do: () => showClientConfig(app, server, client) });
		items.push({
			label: t("Download .conf"),
			iconName: "download",
			do: () => download(`/api/servers/${server.id}/clients/${client.id}/config`, { filename: `${client.name}.conf` })
				.catch((err) => app.fail(err)),
		});
	}
	if (app.can("clients.update")) {
		items.push({ label: t("Edit"), iconName: "edit", do: () => editClient(app, server, client) });
	}
	if (app.can("clients.state")) {
		items.push({ label: t("Reset traffic"), iconName: "refresh", do: () => resetTraffic(app, server, client) });
		items.push({
			label: t(client.status === "suspended" ? "Activate" : "Suspend…"),
			iconName: client.status === "suspended" ? "check" : "close",
			do: () => setSuspended(app, server, client),
		});
	}
	if (app.can("clients.delete")) {
		if (items.length > 0) items.push({ separator: true });
		items.push({ label: t("Delete…"), iconName: "delete", danger: true, do: () => deleteClient(app, server, client) });
	}
	return items;
}

export function clientMenu(app, server, client, anchor) {
	const items = clientMenuItems(app, server, client);
	if (items.length === 0) return;
	menu(anchor, items);
}

// hasClientActions says whether a client row has a menu at all for this
// account, so a read-only table draws no overflow button that opens nothing.
export function hasClientActions(app, client) {
	return (!client.imported && app.can("client_config.view"))
		|| app.can("clients.update") || app.can("clients.state") || app.can("clients.delete");
}

// showClientConfig is the peer's config as the operator hands it out: the QR code
// first, because that is how it reaches a phone, then the text, then the vpn://
// link the AmneziaVPN app recognises.
async function showClientConfig(app, server, client) {
	if (!app.can("client_config.view")) return;
	let configs;
	let link = "";
	try {
		configs = await api(`/api/servers/${server.id}/clients/${client.id}/config-both`);
		try {
			link = (await api(`/api/servers/${server.id}/clients/${client.id}/link`)).vpn_url || "";
		} catch {
			// A link the backend declined to build is a link the page does not
			// show; the .conf and the QR code are still there.
		}
	} catch (err) {
		app.fail(err);
		return;
	}

	const qrBox = el("div", { style: "display:flex;justify-content:center" });
	if (configs.clean_length <= 2953) {
		try {
			const picture = await blob(`/api/servers/${server.id}/clients/${client.id}/qr.png`);
			const url = URL.createObjectURL(picture);
			window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
			qrBox.append(el("img", {
				class: "qr",
				alt: t("Scan with the AmneziaWG / AmneziaVPN app"),
				src: url,
				width: "320",
				height: "320",
			}));
		} catch (err) {
			app.fail(err);
		}
	} else {
		qrBox.append(el("p", { class: "message", text: t("config is too large for a QR code: {{.Length}} characters (max {{.Max}}). Use \"Download .conf\" instead", { Length: configs.clean_length, Max: 2953 }) }));
	}

	const pre = el("pre", { text: configs.clean_config });
	let full = false;
	const view = button(t("View full config"), {
		role: "tonal",
		onClick: () => {
			full = !full;
			pre.textContent = full ? configs.full_config : configs.clean_config;
			view.firstElementChild.nextSibling.textContent = t(full ? "Show config" : "View full config");
		},
	});

	const actions = [
		view,
		button(t("Copy"), { role: "tonal", iconName: "copy", onClick: () => copy(full ? configs.full_config : configs.clean_config, app) }),
		button(t("Download .conf"), {
			role: "tonal",
			iconName: "download",
			onClick: () => download(`/api/servers/${server.id}/clients/${client.id}/config`, { filename: `${client.name}.conf` })
				.catch((err) => app.fail(err)),
		}),
	];
	if (link) {
		actions.push(button(t("AmneziaVPN link"), { role: "filled", iconName: "copy", onClick: () => copy(link, app) }));
	}

	dialog({
		title: t("Client configuration: {{.Name}}", { Name: configs.client_name || client.name }),
		wide: true,
		body: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-4)" },
			qrBox,
			link ? el("p", { class: "message", text: t("Copy this link into the AmneziaVPN app - it is recognised as AmneziaWG 3.x") }) : null,
			pre,
		),
		actions,
	});
}


// editClient is the add and edit dialog for one peer: its name, the routes it
// sends through the tunnel, its custom signature packets, its expiry and its
// traffic allowance - the fields the canvas dialog held, in one write, so a
// rejected value cannot leave half of the edit applied.
export function editClient(app, server, client) {
	const isNew = !client;
	if (isNew ? !app.can("clients.create") : !app.can("clients.update")) return;
	const defaults = app.defaults || {};
	const iSettings = Object.assign({ i1: "", i2: "", i3: "", i4: "", i5: "" },
		isNew ? {} : (client.i_settings || {}));

	const name = fieldInput(t("Client name"), isNew ? "" : client.name, "", { disabled: !isNew, name: "client-name" });
	const allowed = fieldInput(t("Allowed IPs"), (client && client.allowed_ips) || "",
		t("comma-separated ranges routed through the VPN; default 0.0.0.0/0, ::/0"));

	const expires = fieldInput(t("Expires at"), localInput(client && client.suspend_at),
		t("local time, format {{.Layout}}; the client is suspended when this passes, empty means it never expires", { Layout: SUSPEND_LAYOUT }),
		{ type: "datetime-local" });

	const limit = fieldInput(t("Traffic limit"),
		client && client.traffic_limit > 0 ? bytes(client.traffic_limit) : "",
		t("counted from the moment the limit is set; empty or 0 means no limit"));

	// Off for a new client, as the canvas form had it: the default set is what
	// an empty field falls back to, and ticking the switch on is the operator's
	// choice - the signatures lengthen every config past what a QR code carries.
	const applyI = fieldSwitch(t("Apply I-settings (custom signature packets I1-I5)"),
		Boolean(!isNew && client.apply_i_settings),
		t("These defaults are used for new clients when \"Apply I-settings\" is enabled."));

	// An empty field is not an empty packet: the backend layers what is typed
	// over the deployment's default set, so the placeholder names the value the
	// field falls back to rather than leaving the operator guessing.
	const packetsFields = ["i1", "i2", "i3", "i4", "i5"].map((key) => {
		const fallback = (defaults[key] || "").trim();
		return {
			key,
			field: fieldInput(key.toUpperCase(), iSettings[key] || "", "", {
				placeholder: fallback ? t("server default: {{.Value}}", { Value: shorten(fallback) }) : t("leave empty to skip"),
			}),
		};
	});

	// fillDefaults writes the deployment's set into the fields: the value an
	// empty field already resolves to, made visible and editable.
	const fillDefaults = button(t("Use the server defaults"), {
		role: "tonal",
		iconName: "refresh",
		onClick: () => {
			for (const entry of packetsFields) {
				const value = (defaults[entry.key] || "").trim();
				if (value) entry.field.input.value = value;
			}
			applyI.input.checked = true;
		},
	});
	fillDefaults.disabled = !Object.values(defaults).some((value) => value);

	const packets = el("details", { class: "advanced", open: Boolean(client && client.apply_i_settings) },
		el("summary", { text: t("Signature packets") }),
		el("div", { class: "grid" },
			el("div", { class: "wide", style: "display:flex;justify-content:flex-end" }, fillDefaults),
			...packetsFields.map((entry) => entry.field.wrap("wide")),
			el("p", { class: "hint wide", text: t("Each value describes one packet sent before the handshake, as a sequence of tags: <b 0x...> static bytes, <t> a 4-byte timestamp, <r N> random bytes, <rc N> random letters, <rd N> random digits (N up to 1000). Example: <b 0xd100000001><rc 8><t><r 50>. These are client-only parameters, they are never written into the server config; empty values are skipped, and an empty I1 turns the whole set off. Keep each packet under about 1472 bytes or it is fragmented on the way out, which is the signature this is meant to avoid. A config that grows past the QR code limit can still be downloaded as a file.") }),
		),
	);

	const handle = dialog({
		title: isNew
			? t("Add client to {{.Server}}", { Server: server.name })
			: t("Edit client {{.Name}}", { Name: client.name }),
		wide: true,
		body: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-3)" },
			el("div", { class: "grid" },
				name.wrap(),
				allowed.wrap(),
				expires.wrap(),
				limit.wrap(),
				el("div", { class: "field wide" }, applyI.el),
			),
			packets,
		),
		actions: [
			button(t("Cancel"), { role: "tonal", onClick: () => handle.close() }),
			button(t(isNew ? "Add client" : "Save"), {
				role: "filled",
				onClick: () => saveClient(app, server, client, handle, { name, allowed, expires, limit, applyI, packets: packetsFields }),
			}),
		],
	});
}

// saveClient checks what the dialog can check without the backend - a name, a
// size, a moment - and then writes. What it cannot check is left to the backend,
// which is the side that has to accept the config anyway.
async function saveClient(app, server, client, handle, form) {
	const isNew = !client;

	if (isNew && form.name.input.value.trim() === "") {
		form.name.problem(t("Server name is required"));
		form.name.input.focus();
		return;
	}
	form.name.clear();

	const limit = parseSize(form.limit.input.value);
	if (limit == null) {
		form.limit.problem(t("Traffic limit: {{.Problem}}", { Problem: t("use a size such as 500 MB or 50 GB, or 0 for no limit") }));
		return;
	}
	form.limit.clear();

	const when = form.expires.input.value;
	if (when && Number.isNaN(new Date(when).getTime())) {
		form.expires.problem(t("expiry must look like {{.Layout}}", { Layout: SUSPEND_LAYOUT }));
		return;
	}
	form.expires.clear();

	const settings = {};
	for (const entry of form.packets) {
		settings[entry.key] = entry.field.input.value.trim();
	}

	const body = {
		allowed_ips: form.allowed.input.value.trim(),
		apply_i_settings: form.applyI.input.checked,
		i_settings: settings,
		suspend_at: when ? new Date(when).toISOString() : "",
		traffic_limit: limit,
	};

	try {
		if (isNew) {
			body.name = form.name.input.value.trim();
			await api(`/api/servers/${server.id}/clients`, { method: "POST", body });
			app.notify(t(`Client "{{.Name}}" added`, { Name: body.name }));
		} else {
			await api(`/api/servers/${server.id}/clients/${client.id}`, { method: "PUT", body });
			app.notify(t(`Client "{{.Name}}" updated`, { Name: client.name }));
		}
		handle.close();
		await app.reload();
	} catch (err) {
		app.fail(err);
	}
}

// localInput turns epoch seconds into the value a datetime-local field holds,
// which is the reader's own clock with no zone on it.
function localInput(epochSeconds) {
	if (!epochSeconds) return "";
	const date = new Date(Number(epochSeconds) * 1000);
	const pad = (value) => String(value).padStart(2, "0");
	return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

// shorten keeps a long default readable in a placeholder: the first 40
// characters still say which value it is.
function shorten(value, max = 40) {
	return value.length > max ? `${value.slice(0, max)}…` : value;
}

// resetTraffic zeroes the counter behind a client's quota. The limit stays, and
// a client that was suspended for using it up is switched back on separately:
// the two decisions are the operator's, not one.
async function resetTraffic(app, server, client) {
	if (!app.can("clients.state")) return;
	const yes = await confirm(t("Reset traffic"),
		t(`Reset the traffic counter of "{{.Name}}"?`, { Name: client.name }));
	if (!yes) return;
	try {
		await api(`/api/servers/${server.id}/clients/${client.id}/reset-traffic`, { method: "POST" });
		app.notify(t(`Traffic counter of "{{.Name}}" reset`, { Name: client.name }));
		await app.reload();
	} catch (err) {
		app.fail(err);
	}
}

// setSuspended switches a peer off or back on, asking first: a client that has
// been suspended loses its connection until it is reactivated.
async function setSuspended(app, server, client) {
	if (!app.can("clients.state")) return;
	const suspend = client.status !== "suspended";
	const question = suspend
		? t(`Suspend "{{.Name}}"? The client loses its connection until reactivated.`, { Name: client.name })
		: t(`Activate "{{.Name}}" again?`, { Name: client.name });

	const yes = await confirm(t("Change client state"), question, { danger: suspend });
	if (!yes) return;

	try {
		await api(`/api/servers/${server.id}/clients/${client.id}/${suspend ? "suspend" : "activate"}`, { method: "POST" });
		app.notify(t(
			`Client "{{.Name}}" ${suspend ? "suspended" : "activated"}`,
			{ Name: client.name },
		));
		await app.reload();
	} catch (err) {
		app.fail(err);
	}
}

// deleteClient removes one peer from its server.
async function deleteClient(app, server, client) {
	if (!app.can("clients.delete")) return;
	const yes = await confirm(t("Delete client"), t(`Delete "{{.Name}}"?`, { Name: client.name }), { ok: t("Delete…") });
	if (!yes) return;
	try {
		await api(`/api/servers/${server.id}/clients/${client.id}`, { method: "DELETE" });
		app.notify(t(`Client "{{.Name}}" deleted`, { Name: client.name }));
		await app.reload();
	} catch (err) {
		app.fail(err);
	}
}

// serverMenuItems is a server's overflow list: the things an operator does to
// a whole tunnel rather than to one peer on it, filtered to the account's
// permissions.
//
// compact is for the server's own page, whose head already carries start/stop,
// the config and Add client as buttons: the list then holds only the two actions
// the head does not, so no action is offered twice on the same screen. A row in
// the servers table has no head of its own and gets the whole list.
function serverMenuItems(app, server, compact) {
	const running = server.status === "running";
	const items = [];
	if (!compact) {
		if (app.can("servers.start_stop")) {
			items.push({ label: t(running ? "Stop server" : "Start server"), iconName: running ? "stop" : "play", do: () => toggleServer(app, server, null) });
		}
		if (app.can("server_config.view")) {
			items.push({ label: t("Show config"), iconName: "key", do: () => showServerConfig(app, server) });
		}
	}
	if (app.can("servers.update")) {
		items.push({ label: t("Edit server…"), iconName: "edit", do: () => editServer(app, server) });
	}
	if (!compact && app.can("clients.create")) {
		items.push({ label: t("Add client"), iconName: "add", do: () => editClient(app, server, null) });
	}
	if (app.can("servers.delete")) {
		if (items.length > 0) items.push({ separator: true });
		items.push({ label: t("Delete server…"), iconName: "delete", danger: true, do: () => deleteServer(app, server) });
	}
	return items;
}

// hasServerActions says whether a server's menu would hold anything for this
// account, so the control is left off a read-only screen.
export function hasServerActions(app, server, { compact = false } = {}) {
	return serverMenuItems(app, server, compact).length > 0;
}

export function serverMenu(app, server, anchor, { compact = false } = {}) {
	const items = serverMenuItems(app, server, compact);
	if (items.length === 0) return;
	menu(anchor, items);
}
