const base = process.env.TRIBUTARY_URL + "/api/v1";
const headers = { Authorization: `Bearer ${process.env.TRIBUTARY_KEY}` };
const fileId = process.env.FILE_ID;

async function call(method, path) {
  const response = await fetch(base + path, { method, headers });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return response.json();
}

await call("POST", `/files/${fileId}/trash`);
console.log((await call("GET", "/trash")).files.length, "files in the trash");
await call("POST", `/files/${fileId}/restore`);
