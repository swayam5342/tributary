package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

func main() {
	file, err := os.Open("report.pdf")
	if err != nil {
		panic(err)
	}
	defer file.Close()
	info, _ := file.Stat()

	// The file streams from disk, so a large one doesn't fill your memory.
	req, _ := http.NewRequest("POST", os.Getenv("TRIBUTARY_URL")+"/api/v1/files?name=report.pdf", file)
	req.ContentLength = info.Size()
	req.Header.Set("Authorization", "Bearer "+os.Getenv("TRIBUTARY_KEY"))
	req.Header.Set("Content-Type", "application/pdf")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		panic(res.Status)
	}

	var stored struct{ ID string }
	json.NewDecoder(res.Body).Decode(&stored)
	fmt.Println(stored.ID)
}
