import { openAsBlob } from "node:fs";

const base = process.env.TRIBUTARY_URL + "/api/v1/uploads";
const headers = { Authorization: `Bearer ${process.env.TRIBUTARY_KEY}` };
const file = await openAsBlob("big.iso");

async function call(path, options) {
  const response = await fetch(base + path, { headers, ...options });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return response.json();
}

// Set UPLOAD_ID to pick up an upload that stopped.
const id = process.env.UPLOAD_ID ?? (await call("", {
  method: "POST",
  headers: { ...headers, "Content-Type": "application/json" },
  body: JSON.stringify({ name: "big.iso", size: file.size }),
})).id;
console.log("Upload", id);

// Ask where it really stands, because the account may have kept less than was sent.
let session = await call(`/${id}`);
while (!session.file) {
  // 8 MiB, a multiple of 256 KiB, unless the server asks for an exact length.
  const piece = file.slice(session.received, session.received + (session.piece_bytes ?? 8 * 1024 * 1024));
  session = await call(`/${id}/chunk?offset=${session.received}`, { method: "PUT", body: piece });
}
console.log(session.file.id);
