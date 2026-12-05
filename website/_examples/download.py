import os
import requests

base = os.environ["TRIBUTARY_URL"] + "/api/v1"
api = requests.Session()
api.headers["Authorization"] = "Bearer " + os.environ["TRIBUTARY_KEY"]
api.hooks["response"].append(lambda response, **_: response.raise_for_status())  # stop on any error

response = api.get(f"{base}/files/{os.environ['FILE_ID']}/content", stream=True)
with open("report.pdf", "wb") as out:
    for piece in response.iter_content(1024 * 1024):
        out.write(piece)
