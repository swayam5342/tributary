package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

type upload struct {
	ID       string
	Received int64
	Pieces   int64                `json:"piece_bytes"` // an exact length, if the server asks for one
	File     *struct{ ID string } // set once it's finished
}

func main() {
	file, err := os.Open("big.iso")
	if err != nil {
		panic(err)
	}
	defer file.Close()
	info, _ := file.Stat()

	// Set UPLOAD_ID to pick up an upload that stopped.
	var u upload
	id := os.Getenv("UPLOAD_ID")
	if id == "" {
		send("POST", "", strings.NewReader(fmt.Sprintf(`{"name": "big.iso", "size": %d}`, info.Size())), &u)
		id = u.ID
	}
	fmt.Println("Upload", id)

	// Ask where it really stands, because the account may have kept less than was sent.
	send("GET", "/"+id, nil, &u)
	for u.File == nil {
		size := int64(8 << 20) // 8 MiB, a multiple of 256 KiB, unless the server asks for an exact length
		if u.Pieces > 0 {
			size = u.Pieces
		}
		piece := make([]byte, size)
		n, err := file.ReadAt(piece, u.Received)
		if err != nil && err != io.EOF {
			panic(err)
		}
		send("PUT", fmt.Sprintf("/%s/chunk?offset=%d", id, u.Received), bytes.NewReader(piece[:n]), &u)
	}
	fmt.Println(u.File.ID)
}

func send(method, path string, body io.Reader, out *upload) {
	req, _ := http.NewRequest(method, os.Getenv("TRIBUTARY_URL")+"/api/v1/uploads"+path, body)
	req.Header.Set("Authorization", "Bearer "+os.Getenv("TRIBUTARY_KEY"))
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		panic(res.Status)
	}
	*out = upload{}
	json.NewDecoder(res.Body).Decode(out)
}
