const response = await fetch(process.env.TRIBUTARY_URL + "/api/v1/stats", {
  headers: { Authorization: `Bearer ${process.env.TRIBUTARY_KEY}` },
});
if (!response.ok) throw new Error(`HTTP ${response.status}`);
const { files, accounts } = await response.json();
console.log(files.count, "files,", files.bytes, "bytes");
for (const a of accounts) console.log(a.name, a.used_bytes, "of", a.limit_bytes);
