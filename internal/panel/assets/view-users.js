// The Users page: the additional accounts that can sign in beside the built-in
// first administrator. Each one carries a role, a set of permissions and
// optionally a server scope; the backend refuses every call those do not
// include, and this page hides the controls they cannot use.

import { api } from "./api.js";
import { el, button, confirm, dialog, menu } from "./dom.js";
import { t } from "./i18n.js";
import { fieldInput, fieldSwitch } from "./fields.js";
import { badge, createTable } from "./tables.js";
import { pageHead } from "./page.js";

// ROLES are the role ids internal/accounts defines, in the order the dialog
// offers them.
const ROLES = ["super_admin", "feature", "server_admin", "server_config", "viewer"];

const ROLE_LABELS = {
	super_admin: "Super administrator",
	feature: "Selected functions",
	server_admin: "Server administrator",
	server_config: "Selected server configurations",
	viewer: "View only",
};

// PERMISSION_GROUPS mirrors accounts.FeaturePermissions: every permission a
// custom account may be granted, with the label the dialog shows. Managing
// users is deliberately absent: it is reserved to super administrators.
const PERMISSION_GROUPS = [
	{
		label: "Servers",
		items: [
			["servers.view", "View servers and clients"],
			["servers.create", "Create and import servers"],
			["servers.update", "Edit server settings"],
			["servers.delete", "Delete servers"],
			["servers.start_stop", "Start and stop servers"],
			["server_config.view", "Show and download server configs"],
		],
	},
	{
		label: "Clients",
		items: [
			["clients.view", "View clients"],
			["clients.create", "Add clients"],
			["clients.update", "Edit clients"],
			["clients.delete", "Delete clients"],
			["clients.state", "Suspend, activate and reset client traffic"],
			["client_config.view", "Show and download client configs"],
		],
	},
	{
		label: "Diagnostics and settings",
		items: [
			["traffic.view", "View traffic"],
			["diagnostics.view", "View diagnostics"],
			["system.refresh_ip", "Refresh public IP"],
			["settings.view", "View notifications and webhook settings"],
			["settings.update", "Change notifications and webhook settings"],
			["audit.view", "Download the audit log"],
		],
	},
	{
		label: "Backups",
		items: [
			["backup.create", "Download backups"],
			["backup.restore", "Restore backups"],
		],
	},
];

function roleLabel(role) {
	return t(ROLE_LABELS[role] || role);
}

export async function renderUsers(app) {
	const head = pageHead(
		"Users",
		"Accounts that can sign in beside the built-in administrator.",
		[
			app.me && !app.me.builtin
				? button(t("Change my password"), { role: "tonal", iconName: "key", onClick: () => changeOwnPassword(app) })
				: null,
			button(t("New user"), { role: "filled", iconName: "add", onClick: () => editUser(app, null) }),
		].filter(Boolean),
	);

	let users;
	try {
		users = await api("/api/users");
	} catch (err) {
		app.fail(err);
		return { el: head, title: t("Users") };
	}

	const table = createTable({
		columns: [
			{
				key: "username",
				label: "User",
				sortValue: (user) => user.username.toLowerCase(),
				render: (user) => el("div", { class: "primary" },
					el("div", {},
						el("div", { class: "name", text: user.username }),
						user.builtin ? el("div", { class: "sub", text: t("Built-in administrator") }) : null,
					),
				),
			},
			{
				key: "role",
				label: "Role",
				sortValue: (user) => roleLabel(user.role),
				render: (user) => roleLabel(user.role),
			},
			{
				key: "scope",
				label: "Server scope",
				sortValue: (user) => (user.all_servers ? 0 : (user.server_ids || []).length),
				render: (user) => (user.all_servers ? t("All servers") : t("{{.Count}} selected", { Count: (user.server_ids || []).length })),
			},
			{
				key: "status",
				label: "Status",
				sortValue: (user) => (user.disabled ? "1" : "0"),
				render: (user) => badge(t(user.disabled ? "Disabled" : "Active"), user.disabled ? "bad" : "ok"),
			},
		],
		rows: users,
		searchable: users.length >= 5,
		searchPlaceholder: "Filter users",
		empty: "No users yet.",
		initialSort: "username",
		filter: (user) => [user.username, roleLabel(user.role), user.disabled ? t("Disabled") : t("Active")].join(" "),
		rowMenu: (user, anchor) => userMenu(app, user, anchor),
		hasActions: (user) => !user.builtin,
	});

	return {
		el: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-5)" }, head, table.el),
		title: t("Users"),
		update: () => table.update(users),
	};
}

function userMenu(app, user, anchor) {
	if (user.builtin) return;
	const self = Boolean(app.me && user.id === app.me.user_id);
	const items = [{ label: t("Edit user…"), iconName: "edit", do: () => editUser(app, user) }];
	if (!self) {
		items.push({
			label: t(user.disabled ? "Enable account" : "Disable account"),
			iconName: user.disabled ? "check" : "close",
			do: () => setDisabled(app, user, !user.disabled),
		});
		items.push({ separator: true });
		items.push({ label: t("Delete…"), iconName: "delete", danger: true, do: () => deleteUser(app, user) });
	}
	menu(anchor, items);
}

async function setDisabled(app, user, disabled) {
	try {
		await api(`/api/users/${user.id}`, { method: "PUT", body: { disabled } });
		app.notify(t(`User "{{.Name}}" ${disabled ? "disabled" : "enabled"}`, { Name: user.username }));
		await app.reload();
	} catch (err) {
		app.fail(err);
	}
}

async function deleteUser(app, user) {
	const yes = await confirm(
		t("Delete user"),
		t(`Delete "{{.Name}}"? The account will no longer be able to sign in.`, { Name: user.username }),
		{ ok: t("Delete…") },
	);
	if (!yes) return;
	try {
		await api(`/api/users/${user.id}`, { method: "DELETE" });
		app.notify(t(`User "{{.Name}}" deleted`, { Name: user.username }));
		await app.reload();
	} catch (err) {
		app.fail(err);
	}
}

// editUser is the create and edit dialog. The role chooses which controls are
// shown: a super administrator has no scope or permission list to fill in, a
// custom account gets the permission checkboxes, and every other role gets
// only the optional server restriction (required for selected-server configs).
function editUser(app, user) {
	const isNew = !user;
	const self = !isNew && Boolean(app.me && user.id === app.me.user_id);

	const username = fieldInput(t("Username"), isNew ? "" : user.username,
		t("1 to 64 characters, no spaces or colon."), { name: "username" });
	const password = fieldInput(t("Password"), "",
		isNew ? t("At least 8 characters.") : t("Leave empty to keep the current password."),
		{ type: "password", name: "password" });

	const role = el("select", { id: "field-role" });
	for (const value of ROLES) {
		role.append(el("option", { value, text: roleLabel(value) }));
	}
	role.value = isNew ? "viewer" : user.role;
	role.disabled = self;
	const roleField = el("div", { class: "field wide" },
		el("label", { for: "field-role", text: t("Role") }),
		role,
		el("div", { class: "hint", text: self ? t("You cannot change your own role or disable your own account.") : t("The role chooses what the account may do; the scope below limits which servers it reaches.") }),
	);

	const enabled = fieldSwitch(t("Enable this account"), isNew ? true : !user.disabled,
		t("A disabled account keeps its permissions and scope but cannot sign in."));
	if (self) enabled.input.disabled = true;

	// Permission checkboxes for the custom role.
	const permInputs = new Map();
	const permissionGroups = PERMISSION_GROUPS.map((group) => el("div", { style: "display:flex;flex-direction:column;gap:var(--space-2)" },
		el("div", { class: "caption", text: t(group.label) }),
		el("div", { class: "grid" }, ...group.items.map(([key, label]) => {
			const input = el("input", { type: "checkbox", checked: !isNew && user.role === "feature" && (user.permissions || []).includes(key) });
			input.dataset.permission = key;
			permInputs.set(key, input);
			return el("label", { class: "switch" }, input, el("span", { text: t(label) }));
		})),
	));
	const permissionsBlock = el("div", { class: "field wide" },
		el("label", { text: t("Allowed functions") }),
		el("div", { style: "display:flex;flex-direction:column;gap:var(--space-4)" }, ...permissionGroups),
		el("div", { class: "hint", text: t("Read permissions are added automatically when a function needs them.") }),
	);

	// Server scope. Unrestricted means every server, including ones created
	// later; restricted is required for the selected-server configuration role.
	const restrictedInit = !isNew && user.role !== "super_admin" && !user.all_servers;
	const restrict = fieldSwitch(t("Restrict to selected servers"), restrictedInit,
		t("An unrestricted account reaches every server, including servers created later."));
	const serverBoxes = new Map();
	const serverPicker = el("div", { class: "grid", style: "margin-top:var(--space-2)" },
		...app.servers.map((server) => {
			const input = el("input", { type: "checkbox", checked: !isNew && (user.server_ids || []).includes(server.id) });
			serverBoxes.set(server.id, input);
			return el("label", { class: "switch" }, input, el("span", { text: server.name }));
		}),
	);
	if (app.servers.length === 0) {
		serverPicker.append(el("p", { class: "hint", text: t("No servers exist yet.") }));
	}
	const scopeBlock = el("div", { class: "field wide" },
		el("label", { text: t("Server scope") }),
		restrict.el,
		serverPicker,
	);

	// sync shows only the controls the chosen role uses, and disables the
	// server checkboxes while "all servers" is in force.
	function sync() {
		const value = role.value;
		const serverConfig = value === "server_config";
		permissionsBlock.hidden = value !== "feature";
		scopeBlock.hidden = value === "super_admin";
		restrict.input.disabled = serverConfig;
		if (serverConfig) restrict.input.checked = true;
		for (const input of serverBoxes.values()) {
			input.disabled = serverConfig ? false : !restrict.input.checked;
		}
	}
	role.addEventListener("change", sync);
	restrict.input.addEventListener("change", sync);
	sync();

	const handle = dialog({
		title: isNew ? t("Create user") : t("Edit user {{.Name}}", { Name: user.username }),
		wide: true,
		body: el("div", { style: "display:flex;flex-direction:column;gap:var(--space-4)" },
			el("div", { class: "grid" }, username.wrap(), roleField, password.wrap(), permissionsBlock, scopeBlock),
			el("div", { class: "field wide" }, enabled.el),
		),
		actions: [
			button(t("Cancel"), { role: "tonal", onClick: () => handle.close() }),
			button(t(isNew ? "Create user" : "Save"), { role: "filled", onClick: () => submit() }),
		],
	});

	async function submit() {
		const name = username.input.value.trim();
		if (!name) {
			username.problem(t("A username is required."));
			username.input.focus();
			return;
		}
		const secret = password.input.value;
		if ((isNew || secret) && secret.length < 8) {
			password.problem(t("At least 8 characters."));
			password.input.focus();
			return;
		}

		const payload = { username: name, role: role.value, disabled: !enabled.input.checked };
		if (role.value !== "super_admin") {
			if (restrict.input.checked) {
				const chosen = [...serverBoxes].filter(([, input]) => input.checked).map(([id]) => id);
				if (role.value === "server_config" && chosen.length === 0) {
					app.notify(t("Choose at least one server."), true);
					return;
				}
				payload.server_ids = chosen;
			} else {
				payload.server_ids = [];
			}
		}
		if (role.value === "feature") {
			const chosen = [...permInputs].filter(([, input]) => input.checked).map(([key]) => key);
			if (chosen.length === 0) {
				app.notify(t("Choose at least one function."), true);
				return;
			}
			payload.permissions = chosen;
		}
		if (isNew || secret) payload.password = secret;

		try {
			if (isNew) {
				await api("/api/users", { method: "POST", body: payload });
			} else {
				await api(`/api/users/${user.id}`, { method: "PUT", body: payload });
			}
			handle.close();
			if (self) {
				// Editing one's own row advances the session version: every
				// cookie it had is spent, including this tab's.
				window.location.assign("/login");
				return;
			}
			app.notify(t(isNew ? `User "{{.Name}}" created` : `User "{{.Name}}" updated`, { Name: name }));
			await app.reload();
		} catch (err) {
			app.fail(err);
		}
	}
}

function changeOwnPassword(app) {
	const current = fieldInput(t("Current password"), "", "", { type: "password", name: "current-password" });
	const next = fieldInput(t("New password"), "", t("At least 8 characters."), { type: "password", name: "new-password" });
	const repeat = fieldInput(t("Repeat new password"), "", "", { type: "password", name: "repeat-password" });

	const handle = dialog({
		title: t("Change my password"),
		body: el("div", { class: "grid" },
			current.wrap("wide"),
			next.wrap("wide"),
			repeat.wrap("wide"),
		),
		actions: [
			button(t("Cancel"), { role: "tonal", onClick: () => handle.close() }),
			button(t("Change password"), { role: "filled", onClick: () => submit() }),
		],
	});

	async function submit() {
		if (!current.input.value) {
			current.problem(t("Enter your current password."));
			current.input.focus();
			return;
		}
		if (next.input.value.length < 8) {
			next.problem(t("At least 8 characters."));
			next.input.focus();
			return;
		}
		if (next.input.value !== repeat.input.value) {
			repeat.problem(t("The two entries do not match."));
			repeat.input.focus();
			return;
		}
		try {
			await api("/api/me/password", {
				method: "POST",
				body: { current_password: current.input.value, new_password: next.input.value },
			});
			handle.close();
			app.notify(t("Password changed. Sign in again with the new password."));
			window.location.assign("/login");
		} catch (err) {
			app.fail(err);
		}
	}
}
