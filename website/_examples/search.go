package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
)

func main() {
	query := url.Values{"q": {"report type:pdf"}}.Encode()
	req, _ := http.NewRequest("GET", os.Getenv("TRIBUTARY_URL")+"/api/v1/search?"+query, nil)
	req.Header.Set("Authorization", "Bearer "+os.Getenv("TRIBUTARY_KEY"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		panic(res.Status)
	}

	var results struct{ Files []struct{ ID, Name string } }
	json.NewDecoder(res.Body).Decode(&results)
	for _, file := range results.Files {
		fmt.Println(file.Name, file.ID)
	}
}
