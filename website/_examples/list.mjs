const base = process.env.TRIBUTARY_URL + "/api/v1";
const headers = { Authorization: `Bearer ${process.env.TRIBUTARY_KEY}` };

const response = await fetch(`${base}/files`, { headers });
if (!response.ok) throw new Error(`HTTP ${response.status}`);
const { folders, files } = await response.json();
for (const item of [...folders, ...files]) console.log(item.name, item.id);
