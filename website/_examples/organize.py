import os
import requests

base = os.environ["TRIBUTARY_URL"] + "/api/v1"
api = requests.Session()
api.headers["Authorization"] = "Bearer " + os.environ["TRIBUTARY_KEY"]
api.hooks["response"].append(lambda response, **_: response.raise_for_status())  # stop on any error

file_id = os.environ["FILE_ID"]

folder = api.post(f"{base}/folders", json={"name": "Reports", "parent_id": None}).json()
api.post(f"{base}/files/{file_id}/move", json={"folder_id": folder["id"]})
api.patch(f"{base}/files/{file_id}", json={"name": "March report.pdf"})
