import { writeFile } from "node:fs/promises";

const base = process.env.TRIBUTARY_URL + "/api/v1";
const headers = { Authorization: `Bearer ${process.env.TRIBUTARY_KEY}` };

const response = await fetch(`${base}/files/${process.env.FILE_ID}/content`, { headers });
if (!response.ok) throw new Error(`HTTP ${response.status}`);
await writeFile("report.pdf", response.body); // streams to disk
