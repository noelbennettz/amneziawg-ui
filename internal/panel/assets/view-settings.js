// The pages behind the sidebar's Settings group: the webhook, the download
// bundle, backup and restore, diagnostics and About. They were dialogs over the
// canvas; here each one is a page with a URL, which is where an operator expects
// to find it.

import { api, blob, download, upload } from "./api.js";
import { el, button } from "./dom.js";
import { badge } from "./tables.js";
import { t } from "./i18n.js";
import { bytes, epoch, uptime } from "./format.js";
import { fieldInput, fieldSwitch, copy } from "./fields.js";
import { pageHead, section } from "./page.js";
import { zipFiles } from "./zip.js";

// KINDS is the closed set of events a webhook can subscribe to, with the label
// the page gives each. It mirrors internal/events.Kinds.
const KINDS = [
	["client.expired", "A client expired"],
	["client.quota_reached", "A client used up its traffic"],
	["server.unexpected_stop", "A server stopped on its own"],
	["login.bruteforce", "An address was blocked at login"],
	["backup.restored", "A backup was restored"],
	["panel.started", "The panel started"],
];

// ── Notifications ───────────────────────────────────────────────────────────

// renderNotifications is the single webhook: the address the panel posts to, the
// secret it signs with, and which kinds of event it wants.
export async function renderNotifications(app) {
	const head = pageHead("Notifications", "One webhook, posted to when something in the panel happens.");
	let current;
	try {
		current = (await api("/api/settings")).webhook;
	} catch (err) {
		app.fail(err);
		return { el: head, title: t("Notifications") };
	}

	const enabled = fieldSwitch(t("Send events to a webhook"), Boolean(current.enabled),
		t("Delivery is best effort: one retry, no queue, and a failed delivery is a line on Diagnostics rather than silence."));
	const url = fieldInput(t("Webhook URL"), "",
		current.url
			? `${current.url} · ${t("shown masked: the address carries the token")}`
			: t("the panel POSTs a JSON body here; an ntfy, Slack or Discord hook carries its token in the address, so it is shown masked"));
	url.input.placeholder = current.url || "https://ntfy.sh/…";
	url.input.id = "field-webhook";
	const secret = fieldInput(t("Signing secret"), "",
		current.has_secret
			? `${t("a secret is set")} · ${t("type a new one to replace it")}`
			: t("when set, every request carries X-AWG-Signature: sha256=<hmac of the body>"));
	secret.input.id = "field-secret";

	// An empty list is every kind: the panel treats the two the same way, and the
	// page says so rather than offering a fifth state.
	const chosen = new Set(current.events || []);
	const boxes = KINDS.map(([kind, label]) => {
		const input = el("input", { type: "checkbox", checked: chosen.size === 0 || chosen.has(kind) });
		input.dataset.kind = kind;
		return { kind, input, node: el("label", { class: "switch" }, input, el("span", { text: t(label) })) };
	});

	// A viewer sees the stored settings as they are and gets no Save or
	// Send test button. The backend refuses the write regardless.
	const editable = app.can("settings.update");
	const save = button(t("Save"), { role: "filled", onClick: () => send(false) });
	const test = button(t("Send test"), { role: "tonal", onClick: () => send(true) });
	const actions = editable ? [test, save] : [];
	if (!editable) {
		for (const input of [enabled.input, url.input, secret.input, ...boxes.map((box) => box.input)]) {
			input.disabled = true;
		}
	}

	const body = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-4)" },
		el("div", { class: "field" }, enabled.el),
		url.wrap("wide"),
		secret.wrap("wide"),
		el("div", { class: "field" },
			el("label", { text: t("Events") }),
			el("p", { class: "hint", text: t("Unticking everything is the same as ticking everything: a webhook with no list gets every event.") }),
			el("div", { style: "display:flex;flex-direction:column;gap:var(--space-2);margin-top:var(--space-2)" }, ...boxes.map((box) => box.node)),
		),
	);

	function payload() {
		const events = boxes.filter((box) => box.input.checked).map((box) => box.kind);
		return { enabled: enabled.input.checked, events: events.length === boxes.length ? [] : events };
	}

	async function send(testing) {
		const webhook = payload();
		if (url.input.value.trim()) webhook.url = url.input.value.trim();
		if (secret.input.value.trim()) webhook.secret = secret.input.value.trim();

		try {
			if (testing) {
				const delivery = await api("/api/settings/webhook/test", { method: "POST", body: { webhook } });
				if (delivery.status >= 200 && delivery.status < 300) {
					app.notify(t("Delivered: {{.Status}} in {{.Millis}} ms", { Status: delivery.status, Millis: delivery.millis }));
				} else if (delivery.error) {
					app.notify(t("Not delivered: {{.Error}}", { Error: delivery.error }), true);
				} else {
					app.notify(t("Not delivered: the receiver answered {{.Status}}", { Status: delivery.status }), true);
				}
				return;
			}
			await api("/api/settings", { method: "PUT", body: { webhook } });
			app.notify(t("Notifications updated"));
		} catch (err) {
			app.fail(err);
		}
	}

	return {
		el: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" },
			head,
			section("Webhook", body, { actions }),
		),
		title: t("Notifications"),
	};
}

// ── Downloads ───────────────────────────────────────────────────────────────

// renderDownloads packs one server's clients into a .zip: the .conf files, the
// vpn:// links, the QR images and a CSV. The bundle holds client artifacts only -
// no server private key leaves the panel this way.
export async function renderDownloads(app) {
	const head = pageHead("Downloads", "Take a server's client configs away as one archive.");

	if (app.servers.length === 0) {
		return {
			el: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" }, head,
				el("div", { class: "empty" },
					el("h3", { text: t("No servers yet") }),
					el("p", { text: t("A download bundle is built from a server's clients.") }))),
			title: t("Downloads"),
		};
	}

	const choose = el("select", {});
	for (const server of app.servers) {
		choose.append(el("option", { value: server.id, text: `${server.name} (${(server.clients || []).length})` }));
	}

	const list = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-2)" });
	const picks = new Map();

	function fill() {
		const server = app.servers.find((entry) => entry.id === choose.value) || app.servers[0];
		list.replaceChildren();
		picks.clear();
		for (const client of server.clients || []) {
			// A peer that came in with an imported server has no private key here,
			// so there is nothing to hand out for it.
			if (client.imported) continue;
			const input = el("input", { type: "checkbox", checked: true });
			picks.set(client.id, { client, input });
			list.append(el("label", { class: "switch" }, input, el("span", { text: `${client.name} · ${client.client_ip}` })));
		}
		if (picks.size === 0) {
			list.append(el("p", { class: "hint", text: t("This server has no clients whose config can be handed out.") }));
		}
	}

	choose.addEventListener("change", fill);
	fill();

	const conf = el("input", { type: "checkbox", checked: true });
	const links = el("input", { type: "checkbox", checked: true });
	const qr = el("input", { type: "checkbox", checked: false });
	const csv = el("input", { type: "checkbox", checked: true });

	const body = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-4)" },
		el("div", { class: "grid" },
			el("div", { class: "field" }, el("label", { text: t("Server") }), choose),
			el("div", { class: "field" },
				el("label", { text: t("What to include") }),
				el("div", { style: "display:flex;flex-direction:column;gap:var(--space-2)" },
					el("label", { class: "switch" }, conf, el("span", { text: t("Client .conf files") })),
					el("label", { class: "switch" }, links, el("span", { text: t("vpn:// links") })),
					el("label", { class: "switch" }, qr, el("span", { text: t("QR code images") })),
					el("label", { class: "switch" }, csv, el("span", { text: t("CSV of the clients") })),
				),
			),
		),
		el("p", { class: "hint", text: t("The bundle holds client artifacts only: no server private key leaves the panel this way.") }),
		el("div", { class: "field" }, el("label", { text: t("Clients") }), list),
	);

	return {
		el: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" }, head,
			section("Bundle", body, {
				actions: [button(t("Download .zip"), { role: "filled", iconName: "download", onClick: () => pack() })],
			})),
		title: t("Downloads"),
	};

	async function pack() {
		const server = app.servers.find((entry) => entry.id === choose.value) || app.servers[0];
		const files = [];
		const rows = [["name", "address", "allowed_ips", "status", "expires", "traffic_used", "traffic_limit"]];

		try {
			for (const { client, input } of picks.values()) {
				if (!input.checked) continue;
				const prefix = `${safeName(server.name)}-${safeName(client.name)}`;
				const config = conf.checked || qr.checked
					? await api(`/api/servers/${server.id}/clients/${client.id}/config-both`)
					: null;

				if (conf.checked) {
					files.push({ name: `${prefix}.conf`, data: config.clean_config });
				}
				if (links.checked) {
					const link = await api(`/api/servers/${server.id}/clients/${client.id}/link`);
					files.push({ name: `${prefix}.vpn.txt`, data: link.vpn_url || "" });
				}
				if (qr.checked && config.clean_length <= 2953) {
					const picture = await blob(`/api/servers/${server.id}/clients/${client.id}/qr.png`);
					files.push({ name: `${prefix}-qr.png`, data: await picture.arrayBuffer() });
				}

				rows.push([
					client.name, client.client_ip, client.allowed_ips || "", client.status,
					client.suspend_at ? epoch(client.suspend_at) : "",
					String(client.traffic_used || 0), String(client.traffic_limit || 0),
				]);
			}

			if (csv.checked) {
				files.push({
					name: `${safeName(server.name)}-clients.csv`,
					data: rows.map((row) => row.map(cell).join(",")).join("\r\n") + "\r\n",
				});
			}
			if (files.length === 0) {
				app.notify(t("Choose at least one thing to include."), true);
				return;
			}

			const archive = zipFiles(files);
			const name = `amneziawg-ui-clients-${stamp()}.zip`;
			const url = URL.createObjectURL(archive);
			const anchor = el("a", { href: url, download: name });
			document.body.append(anchor);
			anchor.click();
			anchor.remove();
			setTimeout(() => URL.revokeObjectURL(url), 10_000);

			app.notify(t("Downloaded {{.Name}} ({{.Size}}).", { Name: name, Size: bytes(archive.size) }));
		} catch (err) {
			app.fail(err);
		}
	}
}

// safeName keeps a name usable as a file name.
function safeName(name) {
	return String(name || "client").replace(/[\\/:*?"<>|\s]+/g, "-").replace(/^-+|-+$/g, "") || "client";
}

// cell quotes one CSV field and neutralises spreadsheet formulas: a cell
// starting with = + - @ (or tab/CR) is prefixed with an apostrophe so a client
// name cannot execute when an operator opens the bundle in Excel/LibreOffice.
function cell(value) {
	let text = String(value == null ? "" : value);
	if (/^[=+\-@\t\r]/.test(text)) text = "'" + text;
	return /[",\r\n]/.test(text) ? `"${text.replaceAll('"', '""')}"` : text;
}

// stamp is the archive's name suffix: UTC, minute precision.
function stamp() {
	const now = new Date();
	const pad = (value) => String(value).padStart(2, "0");
	return `${now.getUTCFullYear()}${pad(now.getUTCMonth() + 1)}${pad(now.getUTCDate())}-${pad(now.getUTCHours())}${pad(now.getUTCMinutes())}`;
}


// ── Backup and restore ──────────────────────────────────────────────────────

// renderBackup takes a passphrase out of the container and back in. The archive
// is encrypted with it, and neither the page nor the panel keeps a copy.
export function renderBackup(app) {
	const head = pageHead("Backup and restore", "Everything the panel holds, in one encrypted file - and back again.");

	const passphrase = fieldInput(t("Passphrase"), "",
		t("it encrypts the archive and is not stored anywhere; without it the file cannot be opened"));
	const restorePass = fieldInput(t("Passphrase"), "", t("the passphrase the archive was made with"));
	passphrase.input.id = "field-passphrase";
	restorePass.input.id = "field-restore-passphrase";
	const restoreFile = el("input", { type: "file", accept: ".backup,application/octet-stream" });

	const downloadBody = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-3)" },
		el("p", { class: "hint", text: t("The archive holds web_config.json, the server configs, the parked peers and the admin password hash.") }),
		passphrase.wrap("wide"),
	);

	const restoreBody = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-3)" },
		el("p", { class: "hint", text: t("A restore replaces everything the panel holds. Stop the servers first: the panel refuses otherwise.") }),
		el("p", { class: "hint", text: t("WEB_UI_PASSWORD and WEB_UI_TOTP_SECRET are environment variables, not volume state: a restore onto a new container keeps the credentials that container was started with.") }),
		el("div", { class: "field" }, el("label", { text: t("Archive") }), restoreFile),
		restorePass.wrap("wide"),
	);

	async function take() {
		if (!passphrase.input.value) {
			passphrase.problem(t("at least 8 characters"));
			passphrase.input.focus();
			return;
		}
		try {
			const result = await download("/api/backup", { method: "POST", body: { passphrase: passphrase.input.value } });
			app.notify(t("Downloaded a {{.Size}} archive. Keep the passphrase: the file cannot be opened without it.", { Size: bytes(result.size) }));
		} catch (err) {
			app.fail(err);
		}
	}

	async function restore() {
		const file = restoreFile.files && restoreFile.files[0];
		if (!file) {
			app.notify(t("No file chosen."), true);
			return;
		}
		const form = new FormData();
		form.append("file", file);
		form.append("passphrase", restorePass.input.value);
		try {
			const result = await upload("/api/backup/restore", form);
			app.notify(t("Restored {{.Servers}} servers and {{.Clients}} clients.", {
				Servers: result.servers,
				Clients: result.clients,
			}));
			await app.reload();
		} catch (err) {
			app.fail(err);
		}
	}

	return {
		el: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" },
			head,
			app.can("backup.create") ? section("Download a backup", downloadBody, {
				actions: [button(t("Download backup"), { role: "filled", iconName: "download", onClick: () => take() })],
			}) : null,
			app.can("backup.restore") ? section("Restore a backup", restoreBody, {
				actions: [button(t("Restore"), { role: "tonal", iconName: "upload", onClick: () => restore() })],
			}) : null,
		),
		title: t("Backup and restore"),
	};
}


// ── Diagnostics ─────────────────────────────────────────────────────────────

// renderDiagnostics is the page an operator opens when something is wrong: the
// checks the panel can make from inside the container, the host's gauges, the
// servers as it sees them, and the events and deliveries behind them.
export async function renderDiagnostics(app) {
	const head = pageHead("Diagnostics", "What this container can see about itself.");
	let report;
	try {
		report = await api("/api/system/diagnostics");
	} catch (err) {
		app.fail(err);
		return { el: head, title: t("Diagnostics") };
	}

	const checks = el("div", { style: "display:flex;flex-direction:column;gap:var(--space-3)" },
		...(report.checks || []).map((check) => el("div", { style: "display:flex;gap:var(--space-3);align-items:flex-start" },
			badge(t(check.severity), check.severity === "ok" ? "ok" : check.severity === "warn" ? "warn" : check.severity === "fail" ? "bad" : ""),
			el("div", { style: "flex:1 1 260px;min-width:0" },
				el("div", { style: "font-weight:500", text: check.title }),
				el("div", { class: "hint", text: check.detail }),
				check.action ? el("div", { class: "hint", text: t("What to do: {{.Action}}", { Action: check.action }) }) : null,
			),
		)),
	);

	const servers = el("table", { class: "data" },
		el("thead", {}, el("tr", {},
			...["Server", "Interface", "Status", "Endpoint", "Clients", "Last handshake", ""].map((heading) =>
				el("th", { text: t(heading) })),
		)),
		el("tbody", {}, ...(report.servers || []).map((server) => el("tr", {},
			el("td", { text: server.name }),
			el("td", { class: "mono", text: server.interface }),
			el("td", {}, badge(t(server.status), server.status === "running" ? "ok" : "")),
			el("td", { class: "mono", text: server.endpoint || "—" }),
			el("td", { class: "num", text: String(server.clients) }),
			el("td", { class: "mono", text: server.last_handshake >= 0 ? t("{{.Ago}} ago", { Ago: uptime(server.last_handshake) }) : t("never") }),
			el("td", { class: "actions" }, button(t("Test firewall"), {
				role: "ghost",
				name: "",
				iconName: "shield",
				onClick: () => testFirewall(server.id, server.name),
			})),
		))),
	);

	// testFirewall runs the container's own iptables check for one server: the
	// one diagnostic an operator cannot see from the report alone.
	async function testFirewall(id, name) {
		try {
			const result = await api(`/api/system/iptables-test?server_id=${encodeURIComponent(id)}`, { method: "GET" });
			if (result && result.ok) {
				app.notify(t("{{.Server}}: the firewall rules are in place", { Server: name }));
			} else {
				app.notify(t("{{.Server}}: {{.Problem}}", { Server: name, Problem: (result && result.problem) || t("the firewall rules are missing") }), true);
			}
		} catch (err) {
			app.fail(err);
		}
	}

	const events = (report.events || []).length === 0
		? el("p", { class: "hint", text: t("Nothing has happened yet.") })
		: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-2)" },
			...(report.events || []).map((event) => el("div", { style: "display:flex;gap:var(--space-3)" },
				el("span", { class: "mono dim", style: "white-space:nowrap", text: epoch(event.time) }),
				el("div", { style: "min-width:0" },
					el("div", { style: "font-weight:500", text: event.title }),
					el("div", { class: "hint", text: event.text }),
				),
			)));

	const deliveries = (report.deliveries || []).length === 0
		? el("p", { class: "hint", text: t("No webhook has been called.") })
		: el("table", { class: "data" },
			el("thead", {}, el("tr", {},
				...["Time", "Event", "Answer"].map((heading) => el("th", { text: t(heading) })),
			)),
			el("tbody", {}, ...(report.deliveries || []).map((delivery) => el("tr", {},
				el("td", { class: "mono", text: epoch(delivery.time) }),
				el("td", { class: "mono", text: delivery.kind }),
				el("td", {},
					delivery.error
						? badge(t("Not delivered: {{.Error}}", { Error: delivery.error }), "bad")
						: badge(t("{{.Status}} in {{.Millis}} ms", { Status: delivery.status, Millis: delivery.millis }), "ok"),
				),
			))),
		);

	// refreshIP asks the backend to detect the public address again. It is the
	// one thing on this page that changes the deployment rather than reporting
	// on it, which is why it is a button of its own.
	async function refreshIP() {
		try {
			const answer = await api("/api/system/refresh-ip", { method: "POST" });
			app.notify(t("Public address: {{.Address}}", { Address: (answer && answer.public_ip) || t("not detected") }));
			await app.reload();
		} catch (err) {
			app.fail(err);
		}
	}

	const checkActions = [
		button(t("Copy report"), { role: "tonal", iconName: "copy", onClick: () => copy(reportText(report), app) }),
		app.can("system.refresh_ip") && app.me && app.me.all_servers
			? button(t("Refresh IP"), { role: "tonal", iconName: "globe", onClick: () => refreshIP() })
			: null,
		app.can("audit.view")
			? button(t("Audit log"), { role: "tonal", iconName: "archive", onClick: () => download("/api/system/audit-log", { filename: "amneziawg-ui-audit.log" }).catch((err) => app.fail(err)) })
			: null,
		button(t("Run again"), { role: "tonal", iconName: "refresh", onClick: () => app.refresh() }),
	].filter(Boolean);

	return {
		el: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" },
			head,
			section("Checks", el("div", { style: "display:flex;flex-direction:column;gap:var(--space-4)" },
				el("p", { class: "hint", text: t("Checked at {{.When}}.", { When: epoch(report.generated_at) }) }),
				checks,
			), { actions: checkActions }),
			section("Host", hostGauges(report.host)),
			section("Servers", servers),
			section("Recent events", events),
			section("Webhook deliveries", deliveries),
		),
		title: t("Diagnostics"),
	};
}


// hostGauges is the machine under the panel: the cores and their load, the memory
// and the disk. The backend sends cumulative CPU seconds, so the load is the share
// of them that was busy.
function hostGauges(host) {
	if (!host) return el("p", { class: "hint", text: t("This host reports nothing.") });
	const load = host.cpu && host.cpu.total_seconds > 0 ? Math.min(1, host.cpu.busy_seconds / host.cpu.total_seconds) : 0;

	return el("div", { class: "stats" },
		gauge(t("CPU"), t("{{.Count}} cores · {{.Percent}}% busy", { Count: (host.cpu && host.cpu.cores) || 0, Percent: Math.round(load * 100) }), load),
		gauge(t("Memory"), usage(host.memory), host.memory && host.memory.total ? host.memory.used / host.memory.total : 0),
		gauge(t("Disk"), usage(host.storage), host.storage && host.storage.total ? host.storage.used / host.storage.total : 0),
	);
}

function gauge(label, figure, ratio) {
	const tone = ratio >= 0.9 ? "bad" : ratio >= 0.75 ? "warn" : "";
	return el("div", { class: "stat" },
		el("span", { class: "label", text: label }),
		el("span", { class: "value", style: "font-size:16px", text: figure }),
		el("span", { class: `meter ${tone}` }, el("span", { style: `width:${Math.round(ratio * 100)}%` })),
	);
}

function usage(metric) {
	if (!metric || !metric.total) return "—";
	return `${bytes(metric.used)} / ${bytes(metric.total)}`;
}

// reportText is the diagnostics page as text, which is what a bug report wants.
function reportText(report) {
	const lines = [`AmneziaWG Web UI diagnostics, ${epoch(report.generated_at)}`];
	for (const check of report.checks || []) {
		lines.push(`${check.severity.toUpperCase()}  ${check.title}: ${check.detail}`);
		if (check.action) lines.push(`   ${check.action}`);
	}
	for (const server of report.servers || []) {
		lines.push(`SERVER ${server.name} (${server.interface}) ${server.status} endpoint=${server.endpoint || "-"} clients=${server.clients}`);
	}
	return lines.join("\n");
}

// ── About ───────────────────────────────────────────────────────────────────

// renderAbout is what a bug report needs: the build, the instance, and what the
// installation holds.
export async function renderAbout(app) {
	const head = pageHead("About", "The build that is running, and what it holds.");
	let build = {};
	let status = {};
	try {
		[build, status] = await Promise.all([api("/api/version"), api("/api/system/status")]);
	} catch (err) {
		app.fail(err);
		return { el: head, title: t("About") };
	}

	const rows = [
		[t("Version"), build.version || "—"],
		[t("Commit"), build.commit || "—"],
		[t("Built"), build.build_time || "—"],
		[t("Instance ID"), status.instance_id || "—"],
		[t("Backend uptime"), uptime(status.uptime_seconds || 0)],
		[t("What it holds"), t("{{.Servers}} servers · {{.Clients}} clients", {
			Servers: status.total_servers,
			Clients: status.total_clients,
		})],
	];

	const table = el("table", { class: "data" },
		el("tbody", {}, ...rows.map(([label, value]) => el("tr", {},
			el("th", { style: "text-transform:none;letter-spacing:0;font-size:var(--size-body);width:200px", text: label }),
			el("td", { class: "mono", text: value }),
		))),
	);

	return {
		el: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" },
			head,
			section("Build", table),
			section("Where things live", el("div", { style: "display:flex;flex-direction:column;gap:var(--space-3)" },
				el("p", { class: "hint", text: t("Everything the panel knows lives on the /etc/amnezia volume: web_config.json, the server configs, the parked peers, the admin password hash and, when it is on, the audit log.") }),
				el("p", { class: "hint" },
					t("Source and documentation") + ": ",
					el("a", { href: "https://github.com/noelbennettz/amneziawg-ui", target: "_blank", rel: "noopener noreferrer", style: "color:var(--accent)", text: "github.com/noelbennettz/amneziawg-ui" }),
					" · AGPL-3.0",
				),
			)),
		),
		title: t("About"),
	};
}

// ── Not found ───────────────────────────────────────────────────────────────

// renderForbidden is what a URL outside the account's role or server scope
// gets: the navigation already hides the page, and a typed or bookmarked link
// lands here instead of on an empty view or a snackbar.
export function renderForbidden(app) {
	return {
		title: t("No access"),
		el: el("div", { class: "empty", style: "margin-top:var(--space-6)" },
			el("h3", { text: t("You do not have access to this page") }),
			el("p", { text: t("Your account's role or server scope does not include this view.") }),
			el("a", { class: "btn filled", href: "/panel/", "data-route": "" }, t("Back to the overview")),
		),
	};
}

// renderMissing is what an unknown path under the panel gets: a page with a way
// back, not a blank screen.
export function renderMissing() {
	return {
		title: t("Not found"),
		el: el("div", { class: "empty", style: "margin-top:var(--space-6)" },
			el("h3", { text: t("There is nothing at this address") }),
			el("p", { text: t("The link may be old, or it may belong to another installation.") }),
			el("a", { class: "btn filled", href: "/panel/", "data-route": "" }, t("Back to the overview")),
		),
	};
}

