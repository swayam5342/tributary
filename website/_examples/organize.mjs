const base = process.env.TRIBUTARY_URL + "/api/v1";
const fileId = process.env.FILE_ID;

async function send(method, path, body) {
  const response = await fetch(base + path, {
    method,
    headers: { Authorization: `Bearer ${process.env.TRIBUTARY_KEY}`, "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return response.json();
}

const folder = await send("POST", "/folders", { name: "Reports", parent_id: null });
await send("POST", `/files/${fileId}/move`, { folder_id: folder.id });
await send("PATCH", `/files/${fileId}`, { name: "March report.pdf" });
