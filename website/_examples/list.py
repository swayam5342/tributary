import os
import requests

base = os.environ["TRIBUTARY_URL"] + "/api/v1"
api = requests.Session()
api.headers["Authorization"] = "Bearer " + os.environ["TRIBUTARY_KEY"]
api.hooks["response"].append(lambda response, **_: response.raise_for_status())  # stop on any error

listing = api.get(f"{base}/files").json()
for item in listing["folders"] + listing["files"]:
    print(item["name"], item["id"])
