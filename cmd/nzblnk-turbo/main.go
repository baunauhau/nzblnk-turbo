// Command nzblnk-turbo turns an NZBLNK link into an NZB file: it searches the Usenet
// headers directly (and optionally NZB search engines) and saves the result to a folder
// or hands it to SABnzbd.
package main

import (
	"fmt"
	"os"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("nzblnk-turbo", version)
		return
	}
	fmt.Fprintln(os.Stderr, "nzblnk-turbo: under construction")
	os.Exit(2)
}
