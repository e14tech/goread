// Command goread fetches one web page and returns only the parts
// relevant to a question, stripped and capped, so a language model
// can read the page without overflowing its context window.
//
// Planned usage:
//
//	goread [-max 1500] URL question
//
// Nothing here fetches or parses yet. Until that work lands, goread
// prints an error object and exits 1.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	// Planned flag. URL and question will be the two positional
	// arguments. The value is not read yet.
	flag.Int("max", 1500, "maximum characters of page text to return")
	flag.Parse()

	fmt.Println(`{"error":"not implemented yet"}`)
	os.Exit(1)
}
