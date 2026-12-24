// The panel talks to the REST API that used to sit behind the wasm bundle: the
// same JSON contract (web-ui/api/types.go), the same session cookie, the same
// double-submit token and the same status codes. Nothing about the backend
// moved with the front end.

import { t } from "./i18n.js";

const CSRF_COOKIE = "awg_csrf";
const CSRF_HEADER = "X-CSRF-Token";

// ApiError carries what the panel needs to show: the server's own sentence, and
// the status, because a 409 and a 500 are told apart on screen.
export class ApiError extends Error {
	constructor(message, status) {
		super(message);
		this.name = "ApiError";
		this.status = status;
	}
}

// csrf is the token the login page issued and every write echoes back.
function csrf() {
	const match = document.cookie.match(new RegExp(`(?:^|;\\s*)${CSRF_COOKIE}=([^;]*)`));
	return match ? decodeURIComponent(match[1]) : "";
}

// api is one call. A read is a GET by default; a write says its method and body
// and carries the token.
export async function api(path, { method = "GET", body } = {}) {
	const headers = {};
	if (body !== undefined) {
		headers["Content-Type"] = "application/json";
	}
	if (method !== "GET" && method !== "HEAD") {
		headers[CSRF_HEADER] = csrf();
	}

	let response;
	try {
		response = await fetch(path, {
			method,
			headers,
			credentials: "same-origin",
			body: body === undefined ? undefined : JSON.stringify(body),
		});
	} catch (err) {
		throw new ApiError(err.message || t("the request could not be sent"), 0);
	}

	if (response.status === 401) {
		// The session went while the tab sat open. The login page brings back
		// exactly where the reader was.
		const next = encodeURIComponent(window.location.pathname + window.location.search);
		window.location.assign(`/login?next=${next}`);
		throw new ApiError(t("authentication required"), 401);
	}

	const text = await response.text();
	const payload = parse(text);

	if (!response.ok) {
		const message = (payload && payload.error) || text || `HTTP ${response.status}`;
		throw new ApiError(message, response.status);
	}
	return payload;
}

// parse is the answer as JSON when it is JSON, and as text when it is not - a
// 204 has no body at all, and a plain sentence is a sentence.
function parse(text) {
	if (!text) {
		return null;
	}
	try {
		return JSON.parse(text);
	} catch {
		return text;
	}
}

// upload posts a form - the restore archive with its passphrase - and answers
// whatever the endpoint says. The token rides the same header as every other
// write; the body is the browser's own multipart encoding.
export async function upload(path, formData) {
	const response = await fetch(path, {
		method: "POST",
		headers: { [CSRF_HEADER]: csrf() },
		credentials: "same-origin",
		body: formData,
	});
	if (response.status === 401) {
		const next = encodeURIComponent(window.location.pathname + window.location.search);
		window.location.assign(`/login?next=${next}`);
		throw new ApiError(t("authentication required"), 401);
	}
	const text = await response.text();
	const payload = parse(text);
	if (!response.ok) {
		throw new ApiError((payload && payload.error) || text || `HTTP ${response.status}`, response.status);
	}
	return payload;
}

// download fetches a file the panel produces - a .conf, the audit log, a
// backup - and hands it to the browser as a download. The passphrase of a
// backup travels in the body, which is why this is a fetch and not a link.
// blob fetches binary (the QR PNG) with the same session handling.
export async function blob(path) {
	const response = await fetch(path, { credentials: "same-origin" });
	if (response.status === 401) {
		const next = encodeURIComponent(window.location.pathname + window.location.search);
		window.location.assign(`/login?next=${next}`);
		throw new ApiError(t("authentication required"), 401);
	}
	if (!response.ok) {
		const text = await response.text();
		const payload = parse(text);
		throw new ApiError((payload && payload.error) || text || `HTTP ${response.status}`, response.status);
	}
	return response.blob();
}

export async function download(path, { method = "GET", body, filename } = {}) {
	const headers = {};
	if (body !== undefined) {
		headers["Content-Type"] = "application/json";
	}
	if (method !== "GET" && method !== "HEAD") {
		headers[CSRF_HEADER] = csrf();
	}

	const response = await fetch(path, {
		method,
		headers,
		credentials: "same-origin",
		body: body === undefined ? undefined : JSON.stringify(body),
	});
	if (response.status === 401) {
		const next = encodeURIComponent(window.location.pathname + window.location.search);
		window.location.assign(`/login?next=${next}`);
		throw new ApiError(t("authentication required"), 401);
	}
	if (!response.ok) {
		const text = await response.text();
		const payload = parse(text);
		throw new ApiError((payload && payload.error) || text || `HTTP ${response.status}`, response.status);
	}

	const blob = await response.blob();
	const name = filename || filenameFrom(response.headers.get("Content-Disposition")) || "download";
	save(blob, name);
	return { size: blob.size, name };
}

// save hands a blob to the browser as a file.
export function save(blob, name) {
	const url = URL.createObjectURL(blob);
	const anchor = document.createElement("a");
	anchor.href = url;
	anchor.download = name;
	document.body.append(anchor);
	anchor.click();
	anchor.remove();
	// A turn of the event loop before the URL goes: revoking it in the same
	// task cancels the download in some browsers.
	setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

// filenameFrom reads the name out of a Content-Disposition header.
function filenameFrom(header) {
	if (!header) {
		return "";
	}
	const match = header.match(/filename\*?=(?:UTF-8'')?"?([^";]+)"?/i);
	return match ? decodeURIComponent(match[1]) : "";
}
