package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
)

func main() {
	file := "/files/" + os.Getenv("FILE_ID")
	var folder struct{ ID string }
	send("POST", "/folders", `{"name": "Reports", "parent_id": null}`, &folder)
	send("POST", file+"/move", `{"folder_id": "`+folder.ID+`"}`, nil)
	send("PATCH", file, `{"name": "March report.pdf"}`, nil)
}

// send makes a request with a JSON body, and reads the answer into out if it's given.
func send(method, path, body string, out any) {
	req, _ := http.NewRequest(method, os.Getenv("TRIBUTARY_URL")+"/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+os.Getenv("TRIBUTARY_KEY"))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		panic(res.Status)
	}
	if out != nil {
		json.NewDecoder(res.Body).Decode(out)
	}
}
