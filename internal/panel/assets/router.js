// The shell's navigation and its routes: which view a URL is, the sidebar drawn
// from it, and the one place a click that changes the page goes through.
//
// A view is a link. Every route under /panel answers with the same document on
// the server, so a URL can be sent to somebody, bookmarked, and reached with the
// back button - which is most of what "works like a web app" means.

import { t } from "./i18n.js";
import { el, icon } from "./dom.js";

// PATH is where the panel lives; the server answers it and everything under it.
const PATH = "/panel";

// NAV is the sidebar, in order: the three views about tunnels, then the pages
// about the installation.
const NAV = [
	{ view: "overview", path: "", label: "Overview", icon: "gauge" },
	{ view: "servers", path: "servers", label: "Servers", icon: "server", when: ["servers.view"] },
	{ view: "clients", path: "clients", label: "Clients", icon: "users", when: ["clients.view"] },
	{ section: "Access" },
	{ view: "users", path: "users", label: "Users", icon: "users", when: ["users.manage"] },
	{ section: "Settings" },
	{ view: "notifications", path: "notifications", label: "Notifications", icon: "bell", when: ["settings.view"] },
	{ view: "downloads", path: "downloads", label: "Downloads", icon: "download", when: ["client_config.view"] },
	{ view: "backup", path: "backup", label: "Backup and restore", icon: "archive", when: ["backup.create", "backup.restore"] },
	{ view: "diagnostics", path: "diagnostics", label: "Diagnostics", icon: "activity", when: ["diagnostics.view"] },
	{ view: "about", path: "about", label: "About", icon: "info" },
];

// resolve turns a pathname into the view it names and the id it carries. An
// unknown path is the not-found view, which is a page with a way back rather
// than a blank screen.
export function resolve(pathname) {
	let rest = pathname.startsWith(PATH) ? pathname.slice(PATH.length) : pathname;
	rest = rest.replace(/^\/+|\/+$/g, "");
	if (rest === "") return { view: "overview", segments: [] };

	const [head, id] = rest.split("/");
	if (head === "servers") {
		return id
			? { view: "server", id, segments: [head, id] }
			: { view: "servers", segments: [head] };
	}
	if (["clients", "users", "notifications", "downloads", "backup", "diagnostics", "about"].includes(head)) {
		return { view: head, segments: [head] };
	}
	return { view: "missing", segments: [head] };
}

// href is the URL of a view, and of one row inside it.
export function href(view, id) {
	if (view === "server") return `${PATH}/servers/${id}`;
	const entry = NAV.find((item) => item.view === view);
	return entry && entry.path ? `${PATH}/${entry.path}` : PATH + "/";
}

// navigate goes somewhere inside the panel. It is a push, so the back button
// returns; replace is for the redirects the page makes for itself.
export function navigate(path, { replace = false } = {}) {
	if (path === window.location.pathname + window.location.search) return;
	if (replace) {
		window.history.replaceState({}, "", path);
	} else {
		window.history.pushState({}, "", path);
	}
	window.dispatchEvent(new PopStateEvent("popstate"));
}

// visibleNav is the entries the signed-in account may open. A section label
// is kept only when at least one entry under it is visible, so a viewer never
// sees an "Access" heading with nothing beneath it.
function visibleNav(permissions) {
	const can = (entry) => !entry.when || entry.when.some((p) => permissions.includes(p));
	const out = [];
	let section = null;
	for (const entry of NAV) {
		if (entry.section) {
			section = entry;
			continue;
		}
		if (!can(entry)) continue;
		if (section) {
			out.push(section);
			section = null;
		}
		out.push(entry);
	}
	return out;
}

// renderNav draws the sidebar and marks the view that is on screen. The counts
// are what the panel knows at that moment: the servers it holds, and the clients
// on them. The permission list hides pages the account's role leaves out; the
// backend still refuses them if typed into the address bar.
export function renderNav(container, current, { servers = [], clients = 0, permissions = [] } = {}) {
	container.replaceChildren();
	for (const entry of visibleNav(permissions)) {
		if (entry.section) {
			container.append(el("div", { class: "nav-label", text: t(entry.section) }));
			continue;
		}

		const link = el("a", { class: "nav-item", href: href(entry.view), "data-nav": entry.view });
		if (entry.view === current) link.setAttribute("aria-current", "page");
		link.append(icon(entry.icon), el("span", { text: t(entry.label) }));

		if (entry.view === "servers") {
			link.append(el("span", { class: "nav-count", text: String(servers.length) }));
		}
		if (entry.view === "clients") {
			link.append(el("span", { class: "nav-count", text: String(clients) }));
		}

		link.addEventListener("click", (event) => {
			if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
			event.preventDefault();
			navigate(href(entry.view));
			closeNav();
		});

		container.append(link);
	}
}

// closeNav puts the phone's slide-over sidebar away. On a wide screen it is not
// a slide-over at all and the attribute does nothing.
export function closeNav() {
	document.body.removeAttribute("data-nav");
	const toggle = document.getElementById("nav-toggle");
	if (toggle) toggle.setAttribute("aria-expanded", "false");
}

// wireNav is the hamburger: on a phone the sidebar is a panel over the page, and
// a click on the page behind it puts it away again.
export function wireNav() {
	const toggle = document.getElementById("nav-toggle");
	if (toggle) {
		toggle.addEventListener("click", () => {
			if (document.body.getAttribute("data-nav") === "open") {
				closeNav();
			} else {
				document.body.setAttribute("data-nav", "open");
				toggle.setAttribute("aria-expanded", "true");
			}
		});
	}
	document.addEventListener("pointerdown", (event) => {
		if (document.body.getAttribute("data-nav") !== "open") return;
		if (event.target.closest(".sidebar") || event.target.closest("#nav-toggle")) return;
		closeNav();
	}, true);
}

// wireLinks makes every plain link inside the page a route change, so a table
// row that points at a server does not reload the document.
export function wireLinks(root) {
	root.addEventListener("click", (event) => {
		if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
		const link = event.target.closest && event.target.closest("a[data-route]");
		if (!link) return;
		event.preventDefault();
		navigate(link.getAttribute("href"));
	});
}

// wireTheme is the switch in the top bar: it flips the attribute the stylesheet
// reads and remembers the answer, so the next load starts where this one ended.
export function wireTheme() {
	const button = document.getElementById("theme");
	if (!button) return;
	syncThemeIcon();

	button.addEventListener("click", () => {
		const now = document.documentElement.dataset.theme === "light" ? "dark" : "light";
		document.documentElement.dataset.theme = now;
		try {
			localStorage.setItem("theme", now);
		} catch {
			// A browser with storage off simply forgets the choice.
		}
		const meta = document.querySelector('meta[name="theme-color"]');
		if (meta) meta.content = now === "light" ? "#fafafa" : "#09090b";
		syncThemeIcon();
	});
}

// syncThemeIcon shows the theme the switch would move to, which is the one thing
// a one-button switch has to say.
function syncThemeIcon() {
	const light = document.documentElement.dataset.theme === "light";
	const moon = document.querySelector("#theme .i-moon");
	const sun = document.querySelector("#theme .i-sun");
	if (moon) moon.style.display = light ? "none" : "";
	if (sun) sun.style.display = light ? "" : "none";
}

// setTitle writes the view's name into the top bar and the document's title.
export function setTitle(text) {
	const head = document.getElementById("view-title");
	if (head) head.textContent = text;
	document.title = text ? `${text} · AmneziaWG` : "AmneziaWG Web UI";
}
