import os
import requests

base = os.environ["TRIBUTARY_URL"] + "/api/v1"
api = requests.Session()
api.headers["Authorization"] = "Bearer " + os.environ["TRIBUTARY_KEY"]
api.hooks["response"].append(lambda response, **_: response.raise_for_status())  # stop on any error

path = "big.iso"

# Set UPLOAD_ID to pick up an upload that stopped.
upload_id = os.environ.get("UPLOAD_ID") or api.post(
    f"{base}/uploads", json={"name": path, "size": os.path.getsize(path)}).json()["id"]
print("Upload", upload_id)

# Ask where it really stands, because the account may have kept less than was sent.
session = api.get(f"{base}/uploads/{upload_id}").json()
with open(path, "rb") as file:
    while "file" not in session:
        file.seek(session["received"])
        # 8 MiB, a multiple of 256 KiB, unless the server asks for an exact length.
        piece = file.read(session.get("piece_bytes", 8 * 1024 * 1024))
        session = api.put(f"{base}/uploads/{upload_id}/chunk",
                          params={"offset": session["received"]}, data=piece).json()
print(session["file"]["id"])
