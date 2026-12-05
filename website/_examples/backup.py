"""Copies a local folder into Tributary, skipping files already there.

    python backup.py ~/Documents "Laptop backup"
"""
import mimetypes
import os
import sys
from pathlib import Path

import requests

base = os.environ["TRIBUTARY_URL"] + "/api/v1"
api = requests.Session()
api.headers["Authorization"] = "Bearer " + os.environ["TRIBUTARY_KEY"]
api.hooks["response"].append(lambda response, **_: response.raise_for_status())  # stop on any error

source, name = Path(sys.argv[1]), sys.argv[2]

# Find the folder at the top level, or make it.
folders = api.get(f"{base}/files").json()["folders"]
folder = next((f for f in folders if f["name"] == name), None)
if folder is None:
    folder = api.post(f"{base}/folders", json={"name": name, "parent_id": None}).json()

stored = api.get(f"{base}/files", params={"folder_id": folder["id"]}).json()["files"]
sizes = {f["name"]: f["size"] for f in stored}

for path in sorted(source.iterdir()):
    if path.is_file() and sizes.get(path.name) != path.stat().st_size:
        kind = mimetypes.guess_type(path.name)[0] or "application/octet-stream"
        with path.open("rb") as body:
            api.post(f"{base}/files", params={"name": path.name, "folder_id": folder["id"]},
                     headers={"Content-Type": kind}, data=body)
        print("Uploaded", path.name)
