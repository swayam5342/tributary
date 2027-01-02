import os
import requests

response = requests.get(
    os.environ["TRIBUTARY_URL"] + "/api/v1/stats",
    headers={"Authorization": "Bearer " + os.environ["TRIBUTARY_KEY"]},
)
response.raise_for_status()
stats = response.json()
print(stats["files"]["count"], "files,", stats["files"]["bytes"], "bytes")
for account in stats["accounts"]:
    print(account["name"], account["used_bytes"], "of", account["limit_bytes"])
