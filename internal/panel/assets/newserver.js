// Creating a server, and importing one: the dialog behind the "New server"
// button on the Servers page.
//
// A name and a port are enough - everything else is generated - so the dialog
// opens on two fields and keeps the rest behind "Advanced settings". Import is
// the other way a server arrives: a .conf from another installation, whose keys,
// addresses, obfuscation parameters and peers are kept as they are, so the
// devices already connected keep working.

import { api } from "./api.js";
import { el, button, dialog } from "./dom.js";
import { t } from "./i18n.js";
import { fieldInput, fieldSwitch } from "./fields.js";

// PARAMS is the obfuscation set in the order the form shows it: the wire key,
// the caption, and the line under the field. Every one of them is optional - an
// empty field is the value the backend generates.
const PARAMS = [
	["Jc", "Jc (recommended 4-12)", "generated 1-4, e.g. 4"],
	["Jmin", "Jmin (recommended 8)", "default 10, e.g. 8-12"],
	["Jmax", "Jmax (recommended 80)", "default 50, e.g. 40-60"],
	["S1", "S1 (recommended 15-150)", "default 18, e.g. 14-20"],
	["S2", "S2 (recommended 15-150)", "default 120, e.g. 100-140"],
	["S3", "S3 (recommended 15-150)", "default 25, e.g. 22-30"],
	["S4", "S4 (recommended 15-150)", "default 180, e.g. 160-200"],
	["H1", "H1 (recommended 1)", ""],
	["H2", "H2 (recommended 2)", ""],
	["H3", "H3 (recommended 3)", ""],
	["H4", "H4 (recommended 4)", ""],
	["ContentPaddingAddition", "ContentPaddingAddition", "off by default, e.g. 0-64"],
	["RekeyAfterTime", "RekeyAfterTime", "default 120, e.g. 100-140"],
	["RekeyTimeout", "RekeyTimeout", "default 5, e.g. 4-7"],
	["RejectAfterTime", "RejectAfterTime", "default 180, e.g. 160-200"],
	["KeepaliveTimeout", "KeepaliveTimeout", "default 10, e.g. 8-12"],
	["MaxHandshakeAttempts", "MaxHandshakeAttempts", "default 18, e.g. 14-20"],
	["PersistentKeepalive", "PersistentKeepalive", "default 25, e.g. 22-30"],
];

// WIRE_KEYS is every parameter the generator can answer, in form order. The
// timing knobs are in it too: the backend leaves them empty (the engine
// defaults), which is exactly what an empty field means here.
const WIRE_KEYS = PARAMS.map(([key]) => key);

// NUMBER_KEYS are the parameters the wire type carries as integers. The rest
// are strings, because each takes a single value or an "a-b" range: sending
// "25" as a JSON number there is a request the backend refuses.
const NUMBER_KEYS = new Set(["Jc", "Jmin", "Jmax", "S1", "S2", "S3", "S4", "H1", "H2", "H3", "H4"]);

export function openNewServer(app) {
	const name = fieldInput(t("Server name"), "", "", { name: "name" });
	const port = fieldInput(t("Port (1-65535)"), "", t("publish it in docker-compose.yml, or leave it free on the host with host networking"), { name: "port" });

	const subnet = fieldInput(t("IPv4 subnet"), "", t("e.g. 10.0.0.0/24"), { name: "subnet" });
	const subnetV6 = fieldInput(t("IPv6 subnet"), "", t("ULA /64, e.g. fd42:ab12::/64; empty picks a free one"));
	const mtu = fieldInput(t("MTU (recommended 1280)"), "", t("1280-1440; above about 1425 a padded full-size packet no longer fits a 1500-byte path"));
	const endpoint = fieldInput(t("Endpoint"), "", t("what new client configs are told to dial; empty follows the detected public IP"));
	const dns = fieldInput(t("DNS servers"), "", t("comma-separated IPs, e.g. 8.8.8.8,1.1.1.1"));
	const dnsVia = fieldSwitch(t("Use this server as the clients' DNS resolver"), true,
		t("Clients get this server's tunnel address as DNS; the server forwards their queries to its own system resolver."));
	const autoStart = fieldSwitch(t("Start this server automatically"), true);
	const obfuscation = fieldSwitch(t("Enable traffic obfuscation (AmneziaWG 3.1)"), true,
		t("the subnets, MTU, DNS and obfuscation parameters are generated when they are left empty"));

	// The custom list is only reachable while it is what clients actually
	// receive. The value stays in the request either way, so switching the
	// resolver off brings the list back without retyping it.
	const syncDNS = () => {
		dns.input.disabled = dnsVia.input.checked;
	};
	dnsVia.input.addEventListener("change", syncDNS);
	syncDNS();

	const fields = new Map();
	for (const [key, label, hint] of PARAMS) {
		fields.set(key, fieldInput(t(label), "", hint ? t(hint) : ""));
	}
	const key = fieldInput(t("HeaderProtectionKey (base64)"), "",
		t("AmneziaWG 3.x requires S1-S4 >= 12 and this key to match between the server and every client config"),
		{ placeholder: t("auto-generated if left empty") });
	const randomTrailers = fieldSwitch(t("RandomTrailers - append a random number of bytes to every packet"), true);
	const disableCookies = fieldSwitch(t("DisableCookies - never answer with cookie replies"), true);

	// roll takes the numbers from the backend's own generator, for the MTU the
	// form holds, so the button and an empty form produce the same shape. It
	// rolls what the backend rolls - the junk count and the four paddings -
	// and leaves the fields an operator tends to set deliberately alone.
	const roll = button(t("Generate random parameters"), { role: "tonal", iconName: "refresh", onClick: () => rollParams() });

	async function rollParams() {
		const wanted = Number(mtu.input.value || 0);
		const query = wanted > 0 ? `?mtu=${encodeURIComponent(wanted)}` : "";
		try {
			const rolled = await api(`/api/obfuscation-params${query}`);
			for (const param of WIRE_KEYS) {
				const field = fields.get(param);
				if (field && rolled[param] != null) field.input.value = String(rolled[param]);
			}
		} catch (err) {
			app.fail(err);
		}
	}

	const advanced = el("details", {},
		el("summary", { class: "caption", style: "cursor:pointer;user-select:none", text: t("Advanced settings") }),
		el("div", { class: "grid", style: "margin-top:var(--space-3)" },
			subnet.wrap(),
			subnetV6.wrap(),
			mtu.wrap(),
			endpoint.wrap(),
			dns.wrap("wide"),
			el("div", { class: "field" }, dnsVia.el),
			el("div", { class: "field" }, autoStart.el),
			el("div", { class: "field wide" }, obfuscation.el),
			el("div", { class: "wide", style: "display:flex;justify-content:flex-end" }, roll),
			...[...fields.values()].map((field) => field.wrap()),
			key.wrap("wide"),
			el("div", { class: "field" }, randomTrailers.el),
			el("div", { class: "field" }, disableCookies.el),
			el("p", { class: "hint wide", text: t("On top of the ranges above S1 must fit MTU-148, S2 must fit MTU-92, S1+56 must not equal S2, and H1-H4 must all differ.") }),
		),
	);

	const importName = fieldInput(t("Server name"), "", t("leave empty for \"Imported server\""));
	const importConfig = fieldInput(t("Server config (.conf)"), "", "", { type: "textarea" });
	const imported = el("details", {},
		el("summary", { class: "caption", style: "cursor:pointer;user-select:none", text: t("Import a server") }),
		el("p", { class: "hint", style: "margin-top:var(--space-2)", text: t("The interface keeps its own keys, addresses and obfuscation parameters, and every [Peer] becomes a client, so the configs already handed out keep working. An imported peer has no private key here: its own .conf cannot be shown again, and everything else about it works as usual.") }),
		el("div", { class: "grid", style: "margin-top:var(--space-3)" }, importName.wrap("wide"), importConfig.wrap("wide")),
		el("div", { style: "display:flex;justify-content:flex-end" },
			button(t("Import"), { role: "tonal", iconName: "upload", onClick: () => submitImport() })),
	);

	const handle = dialog({
		title: t("New server"),
		wide: true,
		body: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-4)" },
			el("div", { class: "grid" }, name.wrap(), port.wrap()),
			el("p", { class: "hint", text: t("Subnet, MTU, DNS, endpoint and the AmneziaWG 3.1 obfuscation parameters are generated automatically. Tick \"Advanced settings\" to fill them in yourself.") }),
			advanced,
			el("hr", { class: "sep" }),
			imported,
		),
		actions: [
			button(t("Cancel"), { role: "ghost", onClick: () => handle.close() }),
			button(t("Create server"), { role: "filled", iconName: "add", onClick: () => submit() }),
		],
	});

	// The form opens on the values the deployment is configured with instead of
	// on nothing.
	const env = (app.status && app.status.environment) || {};
	if (env.default_port) port.input.value = String(env.default_port);
	if (env.default_subnet) subnet.input.value = env.default_subnet;
	if (env.default_dns && env.default_dns !== "auto") dns.input.value = env.default_dns;

	async function submit() {
		if (name.input.value.trim() === "") {
			name.problem(t("Server name is required"));
			name.input.focus();
			return;
		}
		const wanted = Number(port.input.value || 0);
		if (port.input.value.trim() !== "" && (wanted < 1 || wanted > 65535)) {
			port.problem(t("Port must be between 1 and 65535"));
			return;
		}

		const body = { name: name.input.value.trim(), port: wanted };
		if (subnet.input.value.trim()) body.subnet = subnet.input.value.trim();
		if (subnetV6.input.value.trim()) body.subnet_v6 = subnetV6.input.value.trim();
		if (mtu.input.value.trim()) body.mtu = Number(mtu.input.value);
		if (endpoint.input.value.trim()) body.endpoint = endpoint.input.value.trim();
		if (dns.input.value.trim()) {
			body.dns = dns.input.value.split(",").map((part) => part.trim()).filter(Boolean);
		}
		body.dns_via_server = dnsVia.input.checked;
		body.auto_start = autoStart.input.checked;
		body.obfuscation = obfuscation.input.checked;

		// Only what was filled in: an empty field is how the backend is told
		// to generate that one, and the switches must travel even when no
		// number was typed, or turning one off would have no effect.
		if (obfuscation.input.checked) {
			body.obfuscation_params = parameters();
		}

		try {
			const created = await api("/api/servers", { method: "POST", body });
			handle.close();
			await app.reload();
			app.notify(t(`Server "{{.Name}}" created`, { Name: body.name }));
			if (created && created.id) {
				app.go(`/panel/servers/${created.id}`);
			}
		} catch (err) {
			app.fail(err);
		}
	}

	// parameters is the obfuscation set as the wire types carry it: an empty
	// field is left out, which is how the backend is told to generate one. The
	// number fields go out as JSON numbers and the timing knobs as strings,
	// which is the type each one has on the backend.
	function parameters() {
		const out = {};
		for (const [param, field] of fields) {
			const value = field.input.value.trim();
			if (value === "") continue;
			out[param] = NUMBER_KEYS.has(param) && !Number.isNaN(Number(value)) ? Number(value) : value;
		}
		if (key.input.value.trim() !== "") {
			out.HeaderProtectionKey = key.input.value.trim();
		}
		out.RandomTrailers = randomTrailers.input.checked;
		out.DisableCookies = disableCookies.input.checked;
		return out;
	}

	async function submitImport() {
		if (importConfig.input.value.trim() === "") {
			app.notify(t("Paste the server's .conf first."), true);
			importConfig.input.focus();
			return;
		}
		try {
			const result = await api("/api/servers/import", {
				method: "POST",
				body: { name: importName.input.value.trim(), config: importConfig.input.value },
			});
			const imported = (result && (result.name || (result.server && result.server.name))) || importName.input.value.trim();
			handle.close();
			await app.reload();
			app.notify(t("Imported {{.Name}}", { Name: imported }));
		} catch (err) {
			app.fail(err);
		}
	}

	return handle;
}
