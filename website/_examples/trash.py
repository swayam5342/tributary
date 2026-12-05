import os
import requests

base = os.environ["TRIBUTARY_URL"] + "/api/v1"
api = requests.Session()
api.headers["Authorization"] = "Bearer " + os.environ["TRIBUTARY_KEY"]
api.hooks["response"].append(lambda response, **_: response.raise_for_status())  # stop on any error

file_id = os.environ["FILE_ID"]

api.post(f"{base}/files/{file_id}/trash")
print(len(api.get(f"{base}/trash").json()["files"]), "files in the trash")
api.post(f"{base}/files/{file_id}/restore")
