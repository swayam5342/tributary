package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

func main() {
	req, _ := http.NewRequest("GET", os.Getenv("TRIBUTARY_URL")+"/api/v1/stats", nil)
	req.Header.Set("Authorization", "Bearer "+os.Getenv("TRIBUTARY_KEY"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		panic(res.Status)
	}

	var stats struct {
		Files    struct{ Count, Bytes int64 }
		Accounts []struct {
			Name  string
			Used  int64 `json:"used_bytes"`
			Limit int64 `json:"limit_bytes"`
		}
	}
	json.NewDecoder(res.Body).Decode(&stats)
	fmt.Println(stats.Files.Count, "files,", stats.Files.Bytes, "bytes")
	for _, a := range stats.Accounts {
		fmt.Println(a.Name, a.Used, "of", a.Limit)
	}
}
