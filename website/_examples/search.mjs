const base = process.env.TRIBUTARY_URL + "/api/v1";
const headers = { Authorization: `Bearer ${process.env.TRIBUTARY_KEY}` };

const query = new URLSearchParams({ q: "report type:pdf" });
const response = await fetch(`${base}/search?${query}`, { headers });
if (!response.ok) throw new Error(`HTTP ${response.status}`);
for (const file of (await response.json()).files) console.log(file.name, file.id);
