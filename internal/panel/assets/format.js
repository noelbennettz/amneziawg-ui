// The figures every card, row and tile shows go through here, so a total never
// disagrees with the sum of the figures below it by rounding alone. The rules
// are web-ui/api/format.go's: binary steps of 1024, two decimals from KB up and
// none for plain bytes, and one uptime shape everywhere.

import { t } from "./i18n.js";

const UNITS = ["B", "KB", "MB", "GB", "TB", "PB"];

// bytes renders a byte count as "1.16 GB".
export function bytes(value) {
	let v = Number(value);
	if (!isFinite(v) || v < 0) {
		v = 0;
	}
	let i = 0;
	while (v >= 1024 && i < UNITS.length - 1) {
		v /= 1024;
		i++;
	}
	return i === 0 ? `${v.toFixed(0)} ${UNITS[i]}` : `${v.toFixed(2)} ${UNITS[i]}`;
}

// rate is bytes per second.
export function rate(value) {
	return `${bytes(value)}/s`;
}

// uptime is how long something has been up: "3d 4h", "2h 5m", "12m", or
// "< 1m" for the first minute - the shape widgets.Uptime draws.
export function uptime(seconds) {
	const total = Math.trunc(Number(seconds) || 0);
	const days = Math.trunc(total / 86400);
	const hours = Math.trunc((total % 86400) / 3600);
	const minutes = Math.trunc((total % 3600) / 60);

	if (days > 0) return `${t("{{.Count}}d", { Count: days })} ${t("{{.Count}}h", { Count: hours })}`;
	if (hours > 0) return `${t("{{.Count}}h", { Count: hours })} ${t("{{.Count}}m", { Count: minutes })}`;
	if (minutes > 0) return t("{{.Count}}m", { Count: minutes });
	return `< ${t("{{.Count}}m", { Count: 1 })}`;
}

// SCALES is binary, the same steps bytes divides by, so "40 GB" comes back as
// "40.00 GB" and a limit read in the dialog can be typed back unchanged.
const SCALES = {
	"": 1, b: 1,
	k: 1024, kb: 1024, kib: 1024,
	m: 1048576, mb: 1048576, mib: 1048576,
	g: 1073741824, gb: 1073741824, gib: 1073741824,
	t: 1099511627776, tb: 1099511627776, tib: 1099511627776,
};

// parseSize reads a traffic allowance as the operator types it - "50 GB",
// "500mb", "1.5 GiB" - into a byte count. An empty value is 0, which every
// caller reads as "no limit"; anything else that does not parse comes back as
// null, and the caller shows ByteSizeProblem rather than quietly leaving a
// client unlimited.
export function parseSize(text) {
	const cleaned = String(text || "").toLowerCase().replaceAll(" ", "").trim();
	if (cleaned === "") {
		return 0;
	}
	const match = cleaned.match(/^([0-9]+(?:\.[0-9]+)?)(b|k|kb|kib|m|mb|mib|g|gb|gib|t|tb|tib)?$/);
	if (!match) {
		return null;
	}
	const scale = SCALES[match[2] ?? ""];
	if (scale == null) {
		return null;
	}
	const value = Math.round(Number(match[1]) * scale);
	if (!isFinite(value) || value < 0 || value > Number.MAX_SAFE_INTEGER) {
		return null;
	}
	return value;
}

// epoch is an instant as a local date and time, in the page's language. The
// wire carries epoch seconds, and the browser is the only side that knows the
// reader's zone.
export function epoch(seconds, withTime = true) {
	const value = Number(seconds);
	if (!value || value <= 0) {
		return t("never");
	}
	const date = new Date(value * 1000);
	const format = new Intl.DateTimeFormat(undefined, withTime
		? { dateStyle: "medium", timeStyle: "short" }
		: { dateStyle: "medium" });
	return format.format(date);
}

// ago is a duration, said the way a person says it: the units uptime draws.
export function ago(seconds) {
	return uptime(seconds);
}

// size is a byte count for a download, in the archive sentence.
export function size(value) {
	return bytes(value);
}
