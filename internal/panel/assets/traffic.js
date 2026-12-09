// The traffic card: the whole installation's throughput over the last five
// minutes, both directions on one chart, and the totals under it.
//
// The backend sends one instantaneous reading per poll and remembers nothing, so
// the history the chart draws lives here and starts over with every reload.

import { el } from "./dom.js";
import { t } from "./i18n.js";
import { bytes, rate } from "./format.js";

// WINDOW_SECONDS is how far back the chart reaches, and INTERVAL the poll it is
// drawn from: the two fix the number of samples a full window holds.
const WINDOW_SECONDS = 300;
const INTERVAL_SECONDS = 5;
const CAPACITY = Math.max(2, Math.round(WINDOW_SECONDS / INTERVAL_SECONDS));

export function createTrafficCard() {
	const inSeries = [];
	const outSeries = [];

	let lastAt = 0;
	let lastRX = 0;
	let lastTX = 0;
	let seeded = false;
	let peak = 0;

	const figure = el("div", { class: "figure", text: "—" });
	const rxTotal = el("b", { text: "0 B" });
	const txTotal = el("b", { text: "0 B" });
	const peakLine = el("span", { class: "dim caption" });

	// No samples yet is a short strip, not a tall empty box: the card grows into
	// a chart when the first rate arrives.
	const chart = el("svg", {
		class: "no-data",
		viewBox: `0 0 ${CAPACITY} 100`,
		preserveAspectRatio: "none",
		"aria-hidden": "true",
	});

	const card = el("section", { class: "card" },
		el("div", { class: "card-head" },
			el("h3", { text: t("Traffic") }),
			el("div", { class: "right" }, peakLine),
		),
		el("div", { class: "traffic" },
			el("div", { class: "readout" },
				figure,
				el("div", { class: "split" },
					el("span", {}, "↓ ", rxTotal, " ", t("received")),
					el("span", {}, "↑ ", txTotal, " ", t("sent")),
				),
			),
			chart,
			el("div", { class: "legend" },
				el("span", {}, el("i", { style: "background:var(--accent)" }), t("download")),
				el("span", {}, el("i", { style: "background:var(--violet)" }), t("upload")),
				el("span", { class: "dim", text: t("last 5 minutes") }),
			),
		),
	);

	// apply takes one poll: sums the interface counters, differences them against
	// the previous reading and pushes a sample onto both series. The first poll
	// only seeds the rate, so the figure shows a dash until the second one.
	function apply(snapshot) {
		let rx = 0;
		let tx = 0;
		for (const traffic of Object.values((snapshot && snapshot.server_traffic) || {})) {
			rx += traffic.rx_bytes || 0;
			tx += traffic.tx_bytes || 0;
		}

		const now = Date.now();
		if (seeded && now - lastAt < 1000) {
			// A poll on the heels of the previous one - every action reloads the
			// counters as well as the timer - has nothing to say about a rate: a
			// few milliseconds of traffic is noise, not a rate.
			return;
		}

		if (seeded) {
			const seconds = (now - lastAt) / 1000;
			const inRate = difference(rx, lastRX, seconds);
			const outRate = difference(tx, lastTX, seconds);
			push(inSeries, inRate);
			push(outSeries, outRate);
			peak = Math.max(peak, inRate + outRate);

			figure.textContent = rate(inRate + outRate);
			rxTotal.textContent = bytes(rx);
			txTotal.textContent = bytes(tx);
			peakLine.textContent = t("peak {{.Rate}}", { Rate: rate(peak) });
			draw();
		} else {
			rxTotal.textContent = bytes(rx);
			txTotal.textContent = bytes(tx);
		}

		lastAt = now;
		lastRX = rx;
		lastTX = tx;
		seeded = true;
	}

	// draw renders both series into the one SVG the card holds. The window is
	// fixed: a chart with fewer samples than its capacity leaves the left part
	// empty, so the horizontal scale means the same five minutes from the first
	// sample on.
	function draw() {
		chart.classList.remove("no-data");
		const top = Math.max(1e-9, ...inSeries, ...outSeries) * 1.15;
		chart.replaceChildren(
			path(outSeries, top, "var(--violet)", 0.7),
			path(inSeries, top, "var(--accent)", 1),
		);
	}

	function path(values, top, colour, opacity) {
		if (values.length === 0) return document.createDocumentFragment();

		const offset = CAPACITY - values.length;
		const points = values.map((value, index) => {
			const x = offset + index;
			const y = 100 * (1 - Math.min(value / top, 1));
			return `${x},${y.toFixed(2)}`;
		});

		const line = document.createElementNS("http://www.w3.org/2000/svg", "polyline");
		line.setAttribute("points", points.join(" "));
		line.setAttribute("fill", "none");
		line.setAttribute("stroke", colour);
		line.setAttribute("stroke-width", "2");
		line.setAttribute("stroke-opacity", String(opacity));
		line.setAttribute("vector-effect", "non-scaling-stroke");
		line.setAttribute("stroke-linejoin", "round");
		line.setAttribute("stroke-linecap", "round");
		return line;
	}

	return { el: card, apply };
}

// difference is the bytes per second between two readings of a counter. A
// counter that went backwards - a server was stopped and its interface, with its
// total, disappeared from the sum - reads as zero rather than negative.
function difference(now, before, seconds) {
	if (now < before || seconds <= 0) return 0;
	return (now - before) / seconds;
}

// push appends one sample, dropping the oldest once the window is full.
function push(series, value) {
	series.push(Number.isFinite(value) && value > 0 ? value : 0);
	if (series.length > CAPACITY) series.shift();
}
