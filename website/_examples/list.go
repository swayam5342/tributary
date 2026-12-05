package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

func main() {
	req, _ := http.NewRequest("GET", os.Getenv("TRIBUTARY_URL")+"/api/v1/files", nil)
	req.Header.Set("Authorization", "Bearer "+os.Getenv("TRIBUTARY_KEY"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		panic(res.Status)
	}

	var listing struct{ Folders, Files []struct{ ID, Name string } }
	json.NewDecoder(res.Body).Decode(&listing)
	for _, item := range append(listing.Folders, listing.Files...) {
		fmt.Println(item.Name, item.ID)
	}
}
