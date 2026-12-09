// A zip writer, because the panel hands out a bundle of client artifacts and an
// archive is what a browser expects to download. Deflate is not needed for a
// handful of text files: the entries are stored, which every unarchiver reads
// and which keeps this file to a CRC table and a header layout.

const CRC_TABLE = (() => {
	const table = new Uint32Array(256);
	for (let i = 0; i < 256; i++) {
		let value = i;
		for (let bit = 0; bit < 8; bit++) {
			value = value & 1 ? 0xedb88320 ^ (value >>> 1) : value >>> 1;
		}
		table[i] = value >>> 0;
	}
	return table;
})();

function crc32(bytes) {
	let crc = 0xffffffff;
	for (const byte of bytes) {
		crc = CRC_TABLE[(crc ^ byte) & 0xff] ^ (crc >>> 8);
	}
	return (crc ^ 0xffffffff) >>> 0;
}

// zipFiles packs [{name, data}] into one archive. Names keep their slashes, so
// the archive opens as a tree.
export function zipFiles(files) {
	const encoder = new TextEncoder();
	const chunks = [];
	const central = [];
	let offset = 0;

	for (const file of files) {
		const name = encoder.encode(file.name);
		const data = typeof file.data === "string" ? encoder.encode(file.data) : file.data;
		const crc = crc32(data);

		const local = new DataView(new ArrayBuffer(30));
		local.setUint32(0, 0x04034b50, true);   // local file header
		local.setUint16(4, 20, true);           // version needed
		local.setUint16(6, 0x0800, true);       // UTF-8 names
		local.setUint16(8, 0, true);            // stored
		local.setUint16(10, 0, true);           // time
		local.setUint16(12, 0, true);           // date
		local.setUint32(14, crc, true);
		local.setUint32(18, data.length, true);
		local.setUint32(22, data.length, true);
		local.setUint16(26, name.length, true);
		local.setUint16(28, 0, true);

		chunks.push(new Uint8Array(local.buffer), name, data);

		const entry = new DataView(new ArrayBuffer(46));
		entry.setUint32(0, 0x02014b50, true);   // central directory header
		entry.setUint16(4, 20, true);
		entry.setUint16(6, 20, true);
		entry.setUint16(8, 0x0800, true);
		entry.setUint16(10, 0, true);
		entry.setUint16(12, 0, true);
		entry.setUint16(14, 0, true);
		entry.setUint32(16, crc, true);
		entry.setUint32(20, data.length, true);
		entry.setUint32(24, data.length, true);
		entry.setUint16(28, name.length, true);
		entry.setUint16(30, 0, true);
		entry.setUint16(32, 0, true);
		entry.setUint16(34, 0, true);
		entry.setUint16(36, 0, true);
		entry.setUint32(38, 0, true);
		entry.setUint32(42, offset, true);
		central.push(new Uint8Array(entry.buffer), name);

		offset += 30 + name.length + data.length;
	}

	const centralSize = central.reduce((sum, part) => sum + part.length, 0);
	const end = new DataView(new ArrayBuffer(22));
	end.setUint32(0, 0x06054b50, true);         // end of central directory
	end.setUint16(8, files.length, true);
	end.setUint16(10, files.length, true);
	end.setUint32(12, centralSize, true);
	end.setUint32(16, offset, true);

	const parts = [...chunks, ...central, new Uint8Array(end.buffer)];
	return new Blob(parts, { type: "application/zip" });
}
