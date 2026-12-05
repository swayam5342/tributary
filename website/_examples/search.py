import os
import requests

base = os.environ["TRIBUTARY_URL"] + "/api/v1"
api = requests.Session()
api.headers["Authorization"] = "Bearer " + os.environ["TRIBUTARY_KEY"]
api.hooks["response"].append(lambda response, **_: response.raise_for_status())  # stop on any error

results = api.get(f"{base}/search", params={"q": "report type:pdf"}).json()
for file in results["files"]:
    print(file["name"], file["id"])
