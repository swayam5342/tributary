import os
import requests

base = os.environ["TRIBUTARY_URL"] + "/api/v1"
api = requests.Session()
api.headers["Authorization"] = "Bearer " + os.environ["TRIBUTARY_KEY"]
api.hooks["response"].append(lambda response, **_: response.raise_for_status())  # stop on any error

# An open file streams, so a large one doesn't fill your memory.
with open("report.pdf", "rb") as body:
    file = api.post(f"{base}/files", params={"name": "report.pdf"}, data=body,
                    headers={"Content-Type": "application/pdf"}).json()
print(file["id"])
