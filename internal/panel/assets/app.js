// The page: it holds the data the views are drawn from, keeps it current, and
// hands each view the few things a view may do - reload, notify, go somewhere.
// The shell around it (sidebar, top bar, theme) is router.js; what a view draws
// is its own file.

import { ApiError, api } from "./api.js";
import { el, snack } from "./dom.js";
import { t } from "./i18n.js";
import * as router from "./router.js";
import { renderOverview } from "./view-overview.js";
import { renderServers } from "./view-servers.js";
import { renderServer } from "./view-server.js";
import { renderClients } from "./view-clients.js";
import {
	renderAbout,
	renderBackup,
	renderDiagnostics,
	renderDownloads,
	renderForbidden,
	renderMissing,
	renderNotifications,
} from "./view-settings.js";
import { renderUsers } from "./view-users.js";

// The traffic counters are the live part of the page and the server list is the
// slow one. The backend samples traffic every ten seconds in the background;
// polling at the same pace reads one shared snapshot without spawning anything.
const TRAFFIC_INTERVAL = 10_000;
const SERVERS_INTERVAL = 30_000;

const app = {
	servers: [],
	status: null,
	traffic: null,
	current: null,
	// me is the signed-in account's username, role, permissions and server
	// scope from /api/me. The page reads it to hide controls it would be
	// refused; the backend still checks every call.
	me: { username: "", permissions: [], role: "", all_servers: false, builtin: false },
	// defaults is the I1-I5 set a new client falls back to; it arrives with the
	// first load and stays empty on a deployment that has none.
	defaults: {},

	// can reports whether the account carries one permission.
	can(permission) {
		return Array.isArray(this.me.permissions) && this.me.permissions.includes(permission);
	},

	// canAny reports whether the account carries at least one of the
	// permissions given.
	canAny(...permissions) {
		return permissions.some((permission) => this.can(permission));
	},

	notify(text, bad = false) {
		snack(text, { bad });
	},

	// fail is what a rejected request becomes on screen: the backend's own
	// sentence, or the sentence the panel uses when a request does not arrive at
	// all.
	fail(err) {
		const text = err instanceof ApiError && err.status === 0
			? t("backend unreachable")
			: (err && err.message) || t("Error");
		snack(text, { bad: true });
	},

	// go is a route change from inside a view.
	go(path) {
		router.navigate(path);
	},

	// reload fetches everything again and redraws the view that is on screen -
	// what an action calls once the backend has answered.
	async reload(withTraffic = true) {
		await load(withTraffic);
		await draw();
	},

	// refresh is the same thing for the operator's Refresh button, with a word
	// when it is done.
	async refresh() {
		await app.reload(true);
		app.notify(t("Refreshed"));
	},
};

boot();

// boot settles the shell, then draws the view the URL names and starts the polls.
async function boot() {
	router.wireNav();
	applyUserTheme();
	router.wireLinks(document.getElementById("main"));

	window.addEventListener("popstate", () => {
		draw();
		router.closeNav();
	});

	await load();
	await draw();
	if (app.can("traffic.view")) await pollTraffic();

	setInterval(() => {
		if (document.visibilityState === "visible") pollTraffic();
	}, TRAFFIC_INTERVAL);
	setInterval(() => {
		if (document.visibilityState === "visible") app.reload(false);
	}, SERVERS_INTERVAL);
	document.addEventListener("visibilitychange", () => {
		if (document.visibilityState !== "visible") return;
		app.reload(false);
		if (app.can("traffic.view")) pollTraffic();
	});
}

// applyUserTheme is what the document could not do for itself: a stored choice
// beats the system's, and the switch in the top bar shows which way it goes.
function applyUserTheme() {
	try {
		const stored = localStorage.getItem("theme");
		if (stored === "light" || stored === "dark") {
			document.documentElement.dataset.theme = stored;
		}
	} catch {
		// Storage off: the system's preference stands.
	}
	router.wireTheme();
}

// load fetches everything a view may need: the account first (its permissions
// decide which of the rest is worth asking for), the deployment, and the
// servers with their clients.
async function load(withTraffic = true) {
	await loadMe();
	await Promise.all([loadStatus(), loadServers(), loadDefaults()]);
	if (withTraffic && app.can("traffic.view")) await pollTraffic();
}

// loadMe reads the signed-in account's role, permissions and server scope.
// A failure other than a 401 leaves an empty permission list, which hides the
// controls rather than offering ones the backend would refuse.
async function loadMe() {
	try {
		app.me = await api("/api/me");
	} catch (err) {
		app.fail(err);
		app.me = { username: "", permissions: [], role: "", all_servers: false, builtin: false };
	}
	renderWho();
}

// renderWho names the signed-in account in the sidebar foot, above Sign out.
function renderWho() {
	const who = document.getElementById("who");
	if (!who) return;
	const name = app.me.username || "";
	who.textContent = name;
	who.hidden = !name;
}

// loadDefaults is the I1-I5 set a new client starts from: the deployment's own
// default, so the client dialog can show what an empty field falls back to. The
// route answers the set itself, keyed i1-i5.
async function loadDefaults() {
	try {
		const payload = await api("/api/default-i-settings");
		app.defaults = (payload && (payload.i_settings || payload.default_i_settings)) || payload || {};
	} catch {
		// A deployment with no defaults simply has none to offer.
		app.defaults = {};
	}
}

async function loadStatus() {
	try {
		app.status = await api("/api/system/status");
	} catch (err) {
		// A refusal is the backend answering: that is not a lost connection, and
		// the pill in the sidebar is about the connection alone.
		if (err instanceof ApiError && err.status === 0) transport(false);
		return;
	}
	transport(true);
}

async function loadServers() {
	if (!app.can("servers.view")) {
		app.servers = [];
		return;
	}
	try {
		const list = await api("/api/servers");
		app.servers = Array.isArray(list) ? list : [];
	} catch (err) {
		// An unreachable backend is the pill's sentence, not a snackbar on every
		// reload; a refused request is the backend's own.
		if (err instanceof ApiError && err.status === 0) return;
		app.fail(err);
	}
}

async function pollTraffic() {
	if (!app.can("traffic.view")) return;
	try {
		app.traffic = await api("/api/traffic");
	} catch (err) {
		if (err instanceof ApiError && err.status === 0) transport(false);
		return;
	}
	// The poll is the most frequent request the page makes, so it is also what
	// takes the pill away again when the backend comes back.
	transport(true);
	if (app.current && app.current.applyTraffic) {
		app.current.applyTraffic(app.traffic);
	}
	// The views that print a handshake out of the poll redraw their rows: the
	// numbers in them are the point of the poll.
	if (app.current && app.current.live && app.current.update) {
		app.current.update();
	}
}

// draw puts the view the URL names on screen. Every view is a function of the
// data in hand, so a redraw after a reload and a redraw after a route change are
// the same thing.
async function draw() {
	const route = router.resolve(window.location.pathname);
	const main = document.getElementById("main");
	main.setAttribute("aria-busy", "true");

	let view;
	switch (route.view) {
		case "overview": view = renderOverview(app); break;
		case "servers":
			view = app.can("servers.view") ? renderServers(app) : renderForbidden(app);
			break;
		case "server":
			view = app.can("servers.view") ? renderServer(app, route.id) : renderForbidden(app);
			break;
		case "clients":
			view = app.can("clients.view") ? renderClients(app) : renderForbidden(app);
			break;
		case "notifications":
			view = app.can("settings.view") ? await renderNotifications(app) : renderForbidden(app);
			break;
		case "downloads":
			view = app.can("client_config.view") ? await renderDownloads(app) : renderForbidden(app);
			break;
		case "backup":
			view = app.canAny("backup.create", "backup.restore") ? renderBackup(app) : renderForbidden(app);
			break;
		case "diagnostics":
			view = app.can("diagnostics.view") ? await renderDiagnostics(app) : renderForbidden(app);
			break;
		case "users":
			view = app.can("users.manage") ? await renderUsers(app) : renderForbidden(app);
			break;
		case "about": view = await renderAbout(app); break;
		default: view = renderMissing(app); break;
	}

	app.current = view;
	router.setTitle(view.title || "");
	router.renderNav(document.getElementById("nav"), route.view, {
		servers: app.servers,
		clients: clientCount(),
		permissions: app.me.permissions || [],
	});

	const notice = buildNotice();
	main.replaceChildren(...(notice ? [notice] : []), view.el);
	main.setAttribute("aria-busy", "false");
	window.scrollTo({ top: 0 });
}

function clientCount() {
	return app.servers.reduce((sum, server) => sum + (server.clients || []).length, 0);
}

// transport is the one thing the sidebar says about the backend, and it says it
// only when something is wrong: an indicator that reads "connected" whenever the
// page is open reports nothing an operator did not already know. While the
// backend answers there is no badge at all; a failed request raises this one,
// and the next answer takes it away.
function transport(ok) {
	const pill = document.getElementById("transport");
	if (!pill) return;
	pill.hidden = ok;
	pill.textContent = ok ? "" : t("backend unreachable");
	pill.className = ok ? "badge" : "badge bad";
}

// buildNotice is what the page can see wrong with the deployment as a whole. The
// address line needs the server list as well as the status: a missing public
// address only breaks anything while a server has no endpoint of its own.
function buildNotice() {
	const status = app.status;
	if (!status) return null;

	const lines = [];
	if (!status.awg_available) {
		lines.push(t("amneziawg-tools (awg) is missing from the container: servers can be configured, but starting one and applying peers will fail."));
	}
	const needsAddress = app.servers.some((server) => !server.endpoint || server.endpoint === "YOUR_SERVER_IP");
	if ((!status.public_ip || status.public_ip === "YOUR_SERVER_IP") && needsAddress) {
		lines.push(t("No public IP could be detected, so client configs carry the {{.Placeholder}} placeholder. Set an endpoint on the server, or use Refresh IP once detection works.", { Placeholder: "YOUR_SERVER_IP" }));
	}
	if (lines.length === 0) return null;
	return el("div", { class: "notice", text: lines.join("\n\n") });
}

