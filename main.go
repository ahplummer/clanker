// Command clanker serves Allen Plummer's resume and public repos to AI agents
// over MCP and plain HTTP.
package main

import (
	"cmp"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	port := cmp.Or(os.Getenv("PORT"), "8080")
	baseURL := strings.TrimRight(cmp.Or(os.Getenv("BASE_URL"), "https://clanker.ahplummer.com"), "/")

	handler, err := newHandler(baseURL)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	log.Printf("listening on :%s, advertising %s", port, baseURL)
	log.Fatal(srv.ListenAndServe())
}
