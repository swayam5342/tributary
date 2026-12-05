package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

func main() {
	file := "/files/" + os.Getenv("FILE_ID")
	send("POST", file+"/trash", nil)

	var trash struct{ Files []struct{ Name string } }
	send("GET", "/trash", &trash)
	fmt.Println(len(trash.Files), "files in the trash")

	send("POST", file+"/restore", nil)
}

// send makes a request, and reads the answer into out if it's given.
func send(method, path string, out any) {
	req, _ := http.NewRequest(method, os.Getenv("TRIBUTARY_URL")+"/api/v1"+path, nil)
	req.Header.Set("Authorization", "Bearer "+os.Getenv("TRIBUTARY_KEY"))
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
